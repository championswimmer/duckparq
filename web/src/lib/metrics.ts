export type MetricKind =
  | "gauge"
  | "rate"
  | "delta_counter"
  | "cumulative_counter"
  | "sum"
  | "histogram"
  | "exponential_histogram"
  | "summary";

export type MetricOperation =
  | "gauge_level"
  | "delta_total"
  | "cumulative_increase"
  | "throughput"
  | "observation_count"
  | "weighted_mean"
  | "histogram_p50"
  | "histogram_p95"
  | "histogram_p99";

export type MetricRange = "15m" | "1h" | "6h" | "24h" | "7d";

export interface MetricDimensionFilter {
  key: string;
  value: string;
}

export interface MetricMetadata {
  kind: MetricKind;
  type: string;
  name: string;
  unit: string;
  temporality?: string;
  monotonic?: boolean;
  services: string[];
  last_seen: string;
  dimension_keys: string[];
  dimension_values: Record<string, string[]>;
  valid_operations: MetricOperation[];
  truncated?: boolean;
  services_truncated?: boolean;
  dimensions_truncated?: boolean;
}

export interface MetricDiscoveryResponse {
  metrics: MetricMetadata[];
  next_cursor?: string;
}

export interface MetricTimeseriesResponse {
  timestamps: number[];
  series: Array<{ name: string; values: Array<number | null> }>;
  truncated: boolean;
  notices?: string[];
}

export interface MetricLocation {
  search: string;
  metric: string;
  kind: MetricKind | "";
  type: string;
  unit: string;
  temporality: string;
  monotonic: "" | "true" | "false";
  service: string;
  operation: MetricOperation | "";
  filters: MetricDimensionFilter[];
  groupBy: string;
  range: MetricRange;
  start: string;
  end: string;
}

export const RANGE_MS: Record<MetricRange, number> = {
  "15m": 15 * 60_000,
  "1h": 60 * 60_000,
  "6h": 6 * 60 * 60_000,
  "24h": 24 * 60 * 60_000,
  "7d": 7 * 24 * 60 * 60_000,
};

export const DEFAULT_METRIC_LOCATION: MetricLocation = {
  search: "",
  metric: "",
  kind: "",
  type: "",
  unit: "",
  temporality: "",
  monotonic: "",
  service: "",
  operation: "",
  filters: [],
  groupBy: "",
  range: "1h",
  start: "",
  end: "",
};

export const METRIC_URL_KEYS = [
  "metric_prefix",
  "metric",
  "metric_kind",
  "metric_type",
  "unit",
  "temporality",
  "monotonic",
  "service",
  "operation",
  "filter",
  "group_by",
  "range",
  "start",
  "end",
] as const;

export function metricWindow(range: MetricRange, now = Date.now()) {
  const end = new Date(now).toISOString();
  return { start: new Date(now - RANGE_MS[range]).toISOString(), end };
}

export function readMetricLocation(
  search: string = window.location.search,
  now = Date.now(),
): MetricLocation {
  const params = new URLSearchParams(search);
  const rawRange = params.get("range") as MetricRange;
  const range = Object.hasOwn(RANGE_MS, rawRange) ? rawRange : DEFAULT_METRIC_LOCATION.range;
  const defaults = metricWindow(range, now);
  const rawStart = params.get("start");
  const rawEnd = params.get("end");
  const validWindow =
    validTimestamp(rawStart) &&
    validTimestamp(rawEnd) &&
    Date.parse(rawEnd!) > Date.parse(rawStart!);
  const start = validWindow ? rawStart! : defaults.start;
  const end = validWindow ? rawEnd! : defaults.end;
  const monotonic = params.get("monotonic");
  const filters = params
    .getAll("filter")
    .map(decodeMetricFilter)
    .filter((filter): filter is MetricDimensionFilter => filter !== null)
    .slice(0, 3);
  return {
    search: params.get("metric_prefix")?.trim() ?? "",
    metric: params.get("metric")?.trim() ?? "",
    kind: (params.get("metric_kind") as MetricKind) || "",
    type: params.get("metric_type") ?? "",
    unit: params.get("unit") ?? "",
    temporality: params.get("temporality")?.toUpperCase() ?? "",
    monotonic: monotonic === "true" || monotonic === "false" ? monotonic : "",
    service: params.get("service")?.trim() ?? "",
    operation: (params.get("operation") as MetricOperation) || "",
    filters,
    groupBy: params.get("group_by")?.trim() ?? "",
    range,
    start,
    end,
  };
}

export function writeMetricLocation(params: URLSearchParams, location: MetricLocation) {
  for (const key of METRIC_URL_KEYS) params.delete(key);
  if (location.search.trim()) params.set("metric_prefix", location.search.trim());
  if (location.metric) {
    params.set("metric", location.metric);
    params.set("metric_kind", location.kind);
    params.set("metric_type", location.type);
    params.set("unit", location.unit);
    if (location.temporality) params.set("temporality", location.temporality);
    if (location.monotonic) params.set("monotonic", location.monotonic);
    if (location.operation) params.set("operation", location.operation);
    if (location.groupBy) params.set("group_by", location.groupBy);
    for (const filter of location.filters) {
      if (filter.key && filter.value) params.append("filter", `${filter.key}=${filter.value}`);
    }
  }
  if (location.service) params.set("service", location.service);
  params.set("range", location.range);
  params.set("start", location.start);
  params.set("end", location.end);
  return params;
}

export function frozenMetricShareURL(base: string, location: MetricLocation) {
  const url = new URL(base);
  url.searchParams.set("view", "metrics");
  url.searchParams.delete("dashboard");
  writeMetricLocation(url.searchParams, location);
  return url.toString();
}

export function metricIdentity(metric: MetricMetadata) {
  return [
    metric.name,
    metric.kind,
    metric.type,
    metric.unit,
    metric.temporality ?? "",
    metric.monotonic == null ? "" : String(metric.monotonic),
  ].join("\u0000");
}

export function locationMatchesMetric(location: MetricLocation, metric: MetricMetadata) {
  return (
    location.metric === metric.name &&
    location.kind === metric.kind &&
    location.type === metric.type &&
    location.unit === metric.unit &&
    location.temporality === (metric.temporality ?? "") &&
    location.monotonic ===
      (metric.monotonic == null ? "" : metric.monotonic ? "true" : "false")
  );
}

export function metricLocation(metric: MetricMetadata, current: MetricLocation): MetricLocation {
  const operation = defaultMetricOperation(metric);
  const service =
    current.service && metric.services.includes(current.service) ? current.service : "";
  return {
    ...current,
    metric: metric.name,
    kind: metric.kind,
    type: metric.type,
    unit: metric.unit,
    temporality: metric.temporality ?? "",
    monotonic:
      metric.monotonic == null ? "" : metric.monotonic ? "true" : "false",
    service,
    operation,
    filters: [],
    groupBy: "",
  };
}

export function defaultMetricOperation(metric: MetricMetadata): MetricOperation | "" {
  const available = new Set(metric.valid_operations);
  if (metric.kind === "gauge") return available.has("gauge_level") ? "gauge_level" : "";
  if (available.has("throughput")) return "throughput";
  if (available.has("histogram_p95")) return "histogram_p95";
  if (available.has("weighted_mean")) return "weighted_mean";
  return metric.valid_operations[0] ?? "";
}

export function buildMetricDiscoveryURL(
  location: MetricLocation,
  tagQuery: string,
  cursor = "",
) {
  const params = new URLSearchParams(tagQuery);
  params.set("start", location.start);
  params.set("end", location.end);
  if (location.search.trim()) params.set("prefix", location.search.trim());
  if (location.service) params.set("service", location.service);
  params.set("limit", "100");
  if (cursor) params.set("cursor", cursor);
  return `/api/v1/metrics/discover?${params}`;
}

export async function fetchMetricDiscovery(
  location: MetricLocation,
  tagQuery: string,
  signal?: AbortSignal,
): Promise<MetricMetadata[]> {
  const metrics: MetricMetadata[] = [];
  let cursor = "";
  do {
    const response = await fetch(buildMetricDiscoveryURL(location, tagQuery, cursor), {
      credentials: "same-origin",
      signal,
    });
    if (!response.ok) throw await metricRequestError(response, "Unable to discover metrics.");
    const page = (await response.json()) as MetricDiscoveryResponse;
    metrics.push(...page.metrics);
    cursor = page.next_cursor ?? "";
  } while (cursor);
  return metrics;
}

export function buildMetricQuery(
  location: MetricLocation,
  tagQuery: string,
): Record<string, unknown> {
  const tags = tagsFromMetricQuery(tagQuery);
  return {
    signal: "metrics",
    name: location.metric,
    operation: location.operation,
    metric_type: location.kind,
    unit: location.unit,
    ...(location.temporality ? { aggregation_temporality: location.temporality } : {}),
    ...(location.monotonic
      ? { monotonic: location.monotonic === "true" }
      : {}),
    ...(location.filters.length ? {
      filters: location.filters.map((filter) => ({ key: filter.key, eq: filter.value })),
    } : {}),
    // The query API groups series; an exact service selector is represented in
    // the discovery metadata and reduced client-side to its named series.
    ...(location.groupBy || location.service
      ? { group_by: location.groupBy || "service_name" }
      : {}),
    ...(Object.keys(tags).length ? { tags } : {}),
    range: { start: location.start, end: location.end },
    shape: "timeseries",
  };
}

export async function fetchMetricQuery(
  location: MetricLocation,
  tagQuery: string,
  signal?: AbortSignal,
): Promise<MetricTimeseriesResponse> {
  const response = await fetch("/api/v1/query", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(buildMetricQuery(location, tagQuery)),
    signal,
  });
  if (!response.ok) throw await metricRequestError(response, "Unable to load metric series.");
  const result = (await response.json()) as MetricTimeseriesResponse;
  if (location.service && !location.groupBy && result.series.length) {
    result.series = result.series.filter((series) => series.name === location.service);
  }
  return result;
}

export function tagsFromMetricQuery(query: string) {
  const tags: Record<string, string> = {};
  for (const tag of new URLSearchParams(query).getAll("tag")) {
    const [axis, ...rest] = tag.split(":");
    const value = rest.join(":");
    if (axis.trim() && value.trim()) tags[axis.trim().toLowerCase()] = value.trim().toLowerCase();
  }
  return tags;
}

export function operationLabel(operation: MetricOperation) {
  return {
    gauge_level: "Gauge level",
    delta_total: "Delta total",
    cumulative_increase: "Cumulative increase",
    throughput: "Throughput",
    observation_count: "Observation count",
    weighted_mean: "Weighted mean",
    histogram_p50: "Histogram p50",
    histogram_p95: "Histogram p95",
    histogram_p99: "Histogram p99",
  }[operation];
}

export function displayMetricUnit(metric: MetricMetadata, operation: MetricOperation | "") {
  if (!metric.unit) return "unitless";
  if (operation === "throughput" && metric.kind !== "rate") return `${metric.unit}/s`;
  return metric.unit;
}

export class MetricRequestError extends Error {
  constructor(message: string, readonly status: number) {
    super(message);
    this.name = "MetricRequestError";
  }
}

async function metricRequestError(response: Response, fallback: string) {
  const body = (await response.json().catch(() => null)) as { error?: string } | null;
  return new MetricRequestError(body?.error || fallback, response.status);
}

function decodeMetricFilter(raw: string): MetricDimensionFilter | null {
  const index = raw.indexOf("=");
  if (index <= 0 || index === raw.length - 1) return null;
  return { key: raw.slice(0, index), value: raw.slice(index + 1) };
}

function validTimestamp(value: string | null) {
  return Boolean(value && Number.isFinite(Date.parse(value)));
}
