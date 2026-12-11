export type TraceRootCondition = "single" | "missing" | "multiple";
export type TraceRange = "15m" | "1h" | "6h" | "24h" | "7d";
export type TraceErrorFilter = "" | "true" | "false";

export interface TraceSummary {
  trace_id: string;
  root_span_id: string;
  root_service: string;
  root_operation: string;
  root_condition: TraceRootCondition;
  start_time: string;
  end_time: string;
  elapsed_ms: number;
  span_count: number;
  service_count: number;
  error_count: number;
}

export interface TraceSearchResponse {
  traces: TraceSummary[];
  next_cursor?: string;
}

export interface TraceDetailResponse {
  trace_id: string;
  summary: TraceSummary;
  spans: unknown[];
  count: number;
  truncated: boolean;
}

export interface TraceLocation {
  range: TraceRange;
  service: string;
  operation: string;
  error: TraceErrorFilter;
  minElapsedMs: string;
  maxElapsedMs: string;
  cursor: string;
  traceID: string;
}

export const DEFAULT_TRACE_LOCATION: TraceLocation = {
  range: "24h",
  service: "",
  operation: "",
  error: "",
  minElapsedMs: "",
  maxElapsedMs: "",
  cursor: "",
  traceID: "",
};

const RANGE_MS: Record<TraceRange, number> = {
  "15m": 15 * 60_000,
  "1h": 60 * 60_000,
  "6h": 6 * 60 * 60_000,
  "24h": 24 * 60 * 60_000,
  "7d": 7 * 24 * 60 * 60_000,
};

export const TRACE_URL_KEYS = [
  "range",
  "service",
  "operation",
  "error",
  "min_elapsed_ms",
  "max_elapsed_ms",
  "cursor",
  "trace_id",
] as const;

export function readTraceLocation(search: string = window.location.search): TraceLocation {
  const params = new URLSearchParams(search);
  const range = params.get("range") as TraceRange;
  const error = params.get("error") as TraceErrorFilter;
  return {
    range: Object.hasOwn(RANGE_MS, range) ? range : "24h",
    service: params.get("service")?.trim() ?? "",
    operation: params.get("operation")?.trim() ?? "",
    error: error === "true" || error === "false" ? error : "",
    minElapsedMs: params.get("min_elapsed_ms") ?? "",
    maxElapsedMs: params.get("max_elapsed_ms") ?? "",
    cursor: params.get("cursor") ?? "",
    traceID: params.get("trace_id")?.trim().toLowerCase() ?? "",
  };
}

export function writeTraceLocation(params: URLSearchParams, location: TraceLocation) {
  for (const key of TRACE_URL_KEYS) params.delete(key);
  if (location.range !== DEFAULT_TRACE_LOCATION.range) params.set("range", location.range);
  if (location.service.trim()) params.set("service", location.service.trim());
  if (location.operation.trim()) params.set("operation", location.operation.trim());
  if (location.error) params.set("error", location.error);
  if (location.minElapsedMs.trim()) params.set("min_elapsed_ms", location.minElapsedMs.trim());
  if (location.maxElapsedMs.trim()) params.set("max_elapsed_ms", location.maxElapsedMs.trim());
  if (location.cursor) params.set("cursor", location.cursor);
  if (location.traceID) params.set("trace_id", location.traceID);
  return params;
}

export function normalizeTraceID(raw: string): string | null {
  const value = raw.trim().toLowerCase();
  if (!/^[0-9a-f]{32}$/.test(value) || /^0{32}$/.test(value)) return null;
  return value;
}

export function buildTraceSearchURL(
  location: TraceLocation,
  tagQuery: string,
  now = Date.now(),
): string {
  const params = new URLSearchParams(tagQuery);
  const end = new Date(now);
  params.set("start", new Date(now - RANGE_MS[location.range]).toISOString());
  params.set("end", end.toISOString());
  if (location.service) params.set("service", location.service);
  if (location.operation) params.set("operation", location.operation);
  if (location.error) params.set("error", location.error);
  if (location.minElapsedMs) params.set("min_elapsed_ms", location.minElapsedMs);
  if (location.maxElapsedMs) params.set("max_elapsed_ms", location.maxElapsedMs);
  if (location.cursor) params.set("cursor", location.cursor);
  params.set("limit", "100");
  return `/api/v1/traces/search?${params}`;
}

export function hasTraceFilters(location: TraceLocation, tagQuery: string): boolean {
  return Boolean(
    location.service ||
      location.operation ||
      location.error ||
      location.minElapsedMs ||
      location.maxElapsedMs ||
      location.range !== DEFAULT_TRACE_LOCATION.range ||
      new URLSearchParams(tagQuery).getAll("tag").length,
  );
}

export async function fetchTraceSearch(
  location: TraceLocation,
  tagQuery: string,
  signal?: AbortSignal,
): Promise<TraceSearchResponse> {
  return fetchTraceJSON<TraceSearchResponse>(buildTraceSearchURL(location, tagQuery), signal);
}

export async function fetchTraceDetail(
  traceID: string,
  signal?: AbortSignal,
): Promise<TraceDetailResponse> {
  return fetchTraceJSON<TraceDetailResponse>(
    `/api/v1/traces/${encodeURIComponent(traceID)}?limit=100`,
    signal,
  );
}

async function fetchTraceJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const response = await fetch(url, { credentials: "same-origin", signal });
  if (!response.ok) {
    const body = (await response.json().catch(() => null)) as { error?: string } | null;
    throw new Error(body?.error || "Unable to load traces.");
  }
  return (await response.json()) as T;
}
