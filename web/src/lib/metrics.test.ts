import { describe, expect, it } from "vitest";
import {
  DEFAULT_METRIC_LOCATION,
  METRIC_URL_KEYS,
  buildMetricDiscoveryURL,
  displayMetricUnit,
  readMetricLocation,
  writeMetricLocation,
  type MetricMetadata,
} from "./metrics";

const window = { start: "2026-12-11T11:00:00.000Z", end: "2026-12-11T12:00:00.000Z" };
const base = `range=1h&start=${encodeURIComponent(window.start)}&end=${encodeURIComponent(window.end)}`;

describe("metric search URL state", () => {
  it("round-trips the search through metric_q", () => {
    const location = { ...DEFAULT_METRIC_LOCATION, ...window, search: "http request" };
    const params = writeMetricLocation(new URLSearchParams(), location);
    expect(params.get("metric_q")).toBe("http request");
    expect(params.has("metric_prefix")).toBe(false);
    expect(readMetricLocation(params.toString()).search).toBe("http request");
  });

  it("reads the legacy metric_prefix key from old share links", () => {
    expect(readMetricLocation(`metric_prefix=http.&${base}`).search).toBe("http.");
  });

  it("prefers metric_q over metric_prefix", () => {
    expect(readMetricLocation(`metric_q=request&metric_prefix=http.&${base}`).search).toBe("request");
    expect(readMetricLocation(`metric_q=&metric_prefix=http.&${base}`).search).toBe("http.");
  });

  it("clears the legacy key and rewrites it as metric_q", () => {
    expect(METRIC_URL_KEYS).toContain("metric_q");
    expect(METRIC_URL_KEYS).toContain("metric_prefix");
    const params = new URLSearchParams("metric_prefix=http.&tag=environment:prod");
    writeMetricLocation(params, { ...DEFAULT_METRIC_LOCATION, ...window, search: "http." });
    expect(params.has("metric_prefix")).toBe(false);
    expect(params.get("metric_q")).toBe("http.");
    expect(params.get("tag")).toBe("environment:prod");
  });

  it("omits the search keys when the search is blank", () => {
    const params = writeMetricLocation(new URLSearchParams("metric_q=x"), {
      ...DEFAULT_METRIC_LOCATION,
      ...window,
      search: "   ",
    });
    expect(params.has("metric_q")).toBe(false);
  });
});

describe("buildMetricDiscoveryURL", () => {
  it("sends the search as q, not prefix", () => {
    const url = new URL(
      buildMetricDiscoveryURL(
        { ...DEFAULT_METRIC_LOCATION, ...window, search: "  http request ", service: "api" },
        "tag=environment:prod",
      ),
      "http://test",
    );
    expect(url.pathname).toBe("/api/v1/metrics/discover");
    expect(url.searchParams.get("q")).toBe("http request");
    expect(url.searchParams.has("prefix")).toBe(false);
    expect(url.searchParams.get("service")).toBe("api");
    expect(url.searchParams.getAll("tag")).toEqual(["environment:prod"]);
    expect(url.search).toContain("q=http+request");
  });

  it("omits q for a blank search", () => {
    const url = new URL(
      buildMetricDiscoveryURL({ ...DEFAULT_METRIC_LOCATION, ...window, search: " " }, ""),
      "http://test",
    );
    expect(url.searchParams.has("q")).toBe(false);
  });
});

describe("displayMetricUnit", () => {
  const baseMetric: MetricMetadata = {
    kind: "cumulative_counter",
    type: "sum",
    name: "dctycoon.player.register.total",
    unit: "",
    services: ["api"],
    last_seen: "2026-12-18T01:50:56.811Z",
    dimension_keys: [],
    dimension_values: {},
    valid_operations: ["cumulative_increase", "throughput"],
  };

  it("formats throughput of unitless counters as /s and other unitless ops as unitless", () => {
    expect(displayMetricUnit(baseMetric, "throughput")).toBe("/s");
    expect(displayMetricUnit(baseMetric, "cumulative_increase")).toBe("unitless");
    expect(displayMetricUnit({ ...baseMetric, kind: "rate" }, "throughput")).toBe("unitless");
  });

  it("preserves explicit units and appends /s for non-rate throughput", () => {
    expect(displayMetricUnit({ ...baseMetric, unit: "request" }, "throughput")).toBe("request/s");
    expect(displayMetricUnit({ ...baseMetric, kind: "gauge", unit: "ms" }, "gauge_level")).toBe("ms");
  });
});
