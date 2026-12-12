import { describe, expect, it } from "vitest";
import { highlightRanges, rankMetrics, searchTokens } from "./metricSearch";
import type { MetricMetadata } from "./metrics";

function metric(name: string): MetricMetadata {
  return {
    kind: "gauge",
    type: "gauge",
    name,
    unit: "",
    services: [],
    last_seen: "2026-12-11T11:59:00.000Z",
    dimension_keys: [],
    dimension_values: {},
    valid_operations: ["gauge_level"],
  };
}

const names = (metrics: MetricMetadata[]) => metrics.map((item) => item.name);

describe("searchTokens", () => {
  it.each([
    ["", []],
    ["   \t\n ", []],
    ["http", ["http"]],
    ["HTTP Req", ["http", "req"]],
    ["  http \t request count ", ["http", "request", "count"]],
    ["b a B a c", ["b", "a", "c"]],
    ["server.req a_b c-d e/f g:h", ["server.req", "a_b", "c-d", "e/f", "g:h"]],
  ])("tokenizes %j", (raw, want) => {
    expect(searchTokens(raw)).toEqual(want);
  });
});

describe("rankMetrics", () => {
  it("returns the input order when there are no tokens", () => {
    const input = [metric("b"), metric("a")];
    expect(rankMetrics(input, [])).toBe(input);
  });

  it("ranks start, then segment boundary, then inner matches", () => {
    const input = [metric("xrequestx"), metric("http.server.request"), metric("request.count")];
    expect(names(rankMetrics(input, ["request"]))).toEqual([
      "request.count",
      "http.server.request",
      "xrequestx",
    ]);
  });

  it("rewards tokens that occur in query order", () => {
    const input = [metric("request.http"), metric("http.request")];
    expect(names(rankMetrics(input, ["http", "request"]))).toEqual(["http.request", "request.http"]);
    expect(names(rankMetrics(input, ["request", "http"]))).toEqual(["request.http", "http.request"]);
  });

  it("takes the best occurrence of each token", () => {
    // "abc.http" has http at a boundary (2) beyond the earlier inner match (1).
    const input = [metric("xhttp.a"), metric("httpx.http")];
    expect(names(rankMetrics(input, ["http"]))).toEqual(["httpx.http", "xhttp.a"]);
  });

  it("breaks ties by shorter name, then name, and is stable", () => {
    const input = [metric("a.long.request"), metric("b.request"), metric("a.request")];
    expect(names(rankMetrics(input, ["request"]))).toEqual([
      "a.request",
      "b.request",
      "a.long.request",
    ]);
    const duplicates = [
      { ...metric("a.request"), unit: "first" },
      { ...metric("a.request"), unit: "second" },
    ];
    expect(rankMetrics(duplicates, ["request"]).map((item) => item.unit)).toEqual(["first", "second"]);
  });

  it("does not mutate its input", () => {
    const input = [metric("xrequestx"), metric("request")];
    rankMetrics(input, ["request"]);
    expect(names(input)).toEqual(["xrequestx", "request"]);
  });

  it("is case-insensitive on names", () => {
    expect(names(rankMetrics([metric("x.Request"), metric("REQUEST")], ["request"]))).toEqual([
      "REQUEST",
      "x.Request",
    ]);
  });
});

describe("highlightRanges", () => {
  it("returns case-insensitive ranges in order", () => {
    expect(highlightRanges("HTTP.server.request", ["http", "request"])).toEqual([
      [0, 4],
      [12, 19],
    ]);
  });

  it("merges overlapping and touching ranges", () => {
    expect(highlightRanges("abcdef", ["abc", "bcd"])).toEqual([[0, 4]]);
    expect(highlightRanges("abcdef", ["abc", "def"])).toEqual([[0, 6]]);
    expect(highlightRanges("abcdef", ["bc", "bc", "c"])).toEqual([[1, 3]]);
  });

  it("covers every occurrence and ignores absent tokens", () => {
    expect(highlightRanges("a.b.a", ["a"])).toEqual([[0, 1], [4, 5]]);
    expect(highlightRanges("a.b", ["zzz"])).toEqual([]);
    expect(highlightRanges("a.b", [])).toEqual([]);
  });
});
