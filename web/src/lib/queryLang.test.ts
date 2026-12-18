import { describe, expect, it } from "vitest";
import type { MetricMetadata } from "./metrics";
import {
  applyParsedQueryToForm,
  applyQueryCompletion,
  detectQueryContextForFetch,
  detectQuerySignal,
  formatWidgetQuery,
  getQueryCompletions,
  parseWidgetQuery,
  resolveStructuredMetric,
  tokenizeWidgetQuery,
} from "./queryLang";
import type { WidgetForm } from "./dashboards";

const sampleMetrics: MetricMetadata[] = [
  {
    kind: "cumulative_counter",
    type: "sum",
    name: "http.requests",
    unit: "request",
    temporality: "CUMULATIVE",
    monotonic: true,
    services: ["checkout", "api"],
    last_seen: "2026-12-18T00:00:00Z",
    dimension_keys: ["http.method", "http.route"],
    dimension_values: {
      "http.method": ["GET", "POST"],
      "http.route": ["/checkout", "/health"],
    },
    valid_operations: ["cumulative_increase", "throughput"],
  },
  {
    kind: "histogram",
    type: "histogram",
    name: "http.server.duration",
    unit: "ms",
    temporality: "DELTA",
    services: ["api"],
    last_seen: "2026-12-18T00:00:00Z",
    dimension_keys: ["http.route"],
    dimension_values: { "http.route": ["/orders"] },
    valid_operations: [
      "observation_count",
      "weighted_mean",
      "histogram_p50",
      "histogram_p95",
      "histogram_p99",
    ],
  },
];

describe("parseWidgetQuery & formatWidgetQuery", () => {
  it("parses tag filters and split by tag:axis", () => {
    const res = parseWidgetQuery(
      'http.requests{tag:env=prod, service=checkout, http.method="POST"} | rate by tag:region',
    );
    expect(res.ok).toBe(true);
    if (!res.ok) return;
    expect(res.value).toEqual({
      signal: "metrics",
      name: "http.requests",
      service: "checkout",
      tags: { env: "prod" },
      metricType: "",
      unit: null,
      temporality: "",
      monotonic: "",
      filters: [{ key: "http.method", eq: "POST" }],
      agg: "rate",
      operation: "",
      groupBy: "tag:region",
    });
    expect(formatWidgetQuery(res.value)).toBe(
      "http.requests{service=checkout, tag:env=prod, http.method=POST} | rate by tag:region",
    );
  });

  it("parses structured metric operations and qualifiers", () => {
    const res = parseWidgetQuery(
      'http.requests{type=cumulative_counter, unit="request", tag:env=prod} | throughput by service',
    );
    expect(res.ok).toBe(true);
    if (!res.ok) return;
    expect(res.value.operation).toBe("throughput");
    expect(res.value.metricType).toBe("cumulative_counter");
    expect(res.value.unit).toBe("request");
    expect(res.value.groupBy).toBe("service_name");
    expect(formatWidgetQuery(res.value)).toBe(
      "http.requests{tag:env=prod, type=cumulative_counter, unit=request} | throughput by service",
    );
  });

  it("supports metric p95 shorthand as histogram_p95", () => {
    const res = parseWidgetQuery(
      'http.server.duration{type=histogram, temporality=DELTA, unit=""} | p95 by http.route',
    );
    expect(res.ok).toBe(true);
    if (!res.ok) return;
    expect(res.value.operation).toBe("histogram_p95");
    expect(res.value.unit).toBe("");
    expect(formatWidgetQuery(res.value)).toBe(
      'http.server.duration{type=histogram, temporality=DELTA, unit=""} | histogram_p95 by http.route',
    );
  });

  it("parses spans and logs with defaults and quoted names", () => {
    const spanRes = parseWidgetQuery('spans "POST /checkout"{tag:env=prod} | p99 by service');
    expect(spanRes.ok).toBe(true);
    if (spanRes.ok) {
      expect(spanRes.value.signal).toBe("spans");
      expect(spanRes.value.name).toBe("POST /checkout");
      expect(spanRes.value.agg).toBe("p99");
    }

    const logRes = parseWidgetQuery("logs timeout{tag:env=prod}");
    expect(logRes.ok).toBe(true);
    if (logRes.ok) {
      expect(logRes.value.signal).toBe("logs");
      expect(logRes.value.agg).toBe("count");
      expect(formatWidgetQuery(logRes.value)).toBe("logs timeout{tag:env=prod} | count");
    }
  });

  it("returns structured error offsets for invalid syntax", () => {
    const bad1 = parseWidgetQuery("http.requests{tag:env=prod");
    expect(bad1.ok).toBe(false);
    const bad2 = parseWidgetQuery("http.requests | median");
    expect(bad2.ok).toBe(false);
    if (!bad2.ok) {
      expect(bad2.error.start).toBe(16);
      expect(bad2.error.end).toBe(22);
    }
  });

  it("round-trips form state cleanly", () => {
    const form: WidgetForm = {
      title: "Latency",
      kind: "line",
      width: "half",
      signal: "metrics",
      name: "http.server.duration",
      agg: "avg",
      groupBy: "",
      filters: [{ key: "", eq: "" }],
      tags: {},
    };
    const parsed = parseWidgetQuery(
      "http.server.duration{tag:env=prod, type=histogram, temporality=DELTA, unit=ms} | histogram_p95 by tag:region",
    );
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) return;
    const next = applyParsedQueryToForm(form, parsed.value);
    expect(next.title).toBe("Latency");
    expect(next.operation).toBe("histogram_p95");
    expect(next.groupBy).toBe("tag:region");
    expect(formatWidgetQuery(next)).toBe(
      "http.server.duration{tag:env=prod, type=histogram, temporality=DELTA, unit=ms} | histogram_p95 by tag:region",
    );
  });
});

describe("resolveStructuredMetric", () => {
  it("resolves unique discovered metric when qualifiers are omitted", () => {
    const parsed = parseWidgetQuery("http.requests | throughput by tag:env");
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) return;
    const res = resolveStructuredMetric(parsed.value, sampleMetrics);
    expect(res.status).toBe("resolved");
    if (res.status === "resolved") {
      expect(res.metric.kind).toBe("cumulative_counter");
      expect(res.metric.unit).toBe("request");
    }
  });

  it("reports ambiguous when multiple shapes match", () => {
    const dup: MetricMetadata = {
      ...sampleMetrics[0],
      kind: "delta_counter",
      temporality: "DELTA",
      valid_operations: ["delta_total", "throughput"],
    };
    const parsed = parseWidgetQuery("http.requests | throughput");
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) return;
    const res = resolveStructuredMetric(parsed.value, [sampleMetrics[0], dup]);
    expect(res.status).toBe("ambiguous");
  });
});

describe("tokenizeWidgetQuery & getQueryCompletions", () => {
  it("tokenizes tag axes, qualifiers, verbs, and errors", () => {
    const tokens = tokenizeWidgetQuery("http.requests{tag:env=prod, unit=request} | throughput by tag:region");
    expect(tokens.some((t) => t.kind === "metric")).toBe(true);
    expect(tokens.some((t) => t.kind === "tagAxis")).toBe(true);
    expect(tokens.some((t) => t.kind === "qualifier")).toBe(true);
    expect(tokens.some((t) => t.kind === "verb")).toBe(true);
    expect(tokens.some((t) => t.kind === "keyword")).toBe(true);
  });

  it("suggests tag keys, tag values, structured verbs, and by-groups", () => {
    const ctx = {
      discoveredMetrics: sampleMetrics,
      names: ["http.requests", "http.server.duration"],
      attributes: ["http.route"],
      axes: { env: ["prod", "staging"], region: ["us-east"] },
      widgetKind: "line" as const,
    };

    const keyComp = getQueryCompletions("http.requests{tag:", 18, ctx);
    expect(keyComp.items.map((i) => i.label)).toContain("tag:env");

    const valComp = getQueryCompletions("http.requests{tag:env=", 22, ctx);
    expect(valComp.items.map((i) => i.label)).toEqual(["prod", "staging"]);

    const opComp = getQueryCompletions("http.requests | thr", 19, ctx);
    expect(opComp.items[0].label).toBe("throughput");
    const applied = applyQueryCompletion(
      "http.requests | thr",
      opComp.replaceStart,
      opComp.replaceEnd,
      opComp.items[0],
      opComp.matchedMetric,
    );
    expect(applied.text).toBe(
      "http.requests{type=cumulative_counter, temporality=CUMULATIVE, unit=request} | throughput",
    );

    const grpComp = getQueryCompletions("http.requests | throughput by tag:", 34, ctx);
    expect(grpComp.items.map((i) => i.label)).toEqual(["tag:env", "tag:region"]);
  });

  it("autocompletes after metric prefix, multi-word fuzzy search, and exact metric space", () => {
    const ctx = {
      discoveredMetrics: sampleMetrics,
      names: ["http.requests", "http.server.duration", "system.cpu.utilization"],
      attributes: ["http.route"],
      axes: { env: ["prod"], region: ["us-east"] },
      widgetKind: "line" as const,
    };

    const afterMetricSpace = getQueryCompletions("metric ", 7, ctx);
    expect(afterMetricSpace.items.map((i) => i.label)).toEqual([
      "http.requests",
      "http.server.duration",
      "system.cpu.utilization",
    ]);

    const partial = getQueryCompletions("metric req", 10, ctx);
    expect(partial.items.map((i) => i.label)).toEqual(["http.requests"]);
    const appliedPartial = applyQueryCompletion(
      "metric req",
      partial.replaceStart,
      partial.replaceEnd,
      partial.items[0],
    );
    expect(appliedPartial.text).toBe("metric http.requests");

    const multiWord = getQueryCompletions("metric http dur", 15, ctx);
    expect(multiWord.items.map((i) => i.label)).toEqual(["http.server.duration"]);
    const appliedMulti = applyQueryCompletion(
      "metric http dur",
      multiWord.replaceStart,
      multiWord.replaceEnd,
      multiWord.items[0],
    );
    expect(appliedMulti.text).toBe("metric http.server.duration");

    const afterExactMetric = getQueryCompletions("metric http.requests ", 21, ctx);
    expect(afterExactMetric.items.map((i) => i.label)).toEqual(["{", "|"]);

    const spansComp = getQueryCompletions("spans ", 6, {
      ...ctx,
      names: ["POST /checkout", "GET /health"],
    });
    expect(spansComp.items.map((i) => i.label)).toEqual([
      "GET /health",
      "POST /checkout",
    ]);
  });

  it("detects signal and fetch context while typing", () => {
    expect(detectQuerySignal("metric ")).toBe("metrics");
    expect(detectQuerySignal("spans ")).toBe("spans");
    expect(detectQuerySignal("logs error")).toBe("logs");
    expect(detectQuerySignal("http.requests")).toBe("metrics");

    expect(detectQueryContextForFetch("metric http req", 15)).toEqual({
      signal: "metrics",
      nameSearch: "http req",
      activeName: "",
    });
    expect(detectQueryContextForFetch("metric http.requests{tag:", 25)).toEqual({
      signal: "metrics",
      nameSearch: "",
      activeName: "http.requests",
    });
  });
});
