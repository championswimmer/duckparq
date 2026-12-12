import { normalizeTraceID } from "./traces";
import {
  DEFAULT_TIME_RANGE_PRESET,
  MAX_CUSTOM_RANGE_MS,
  isTimeRangePreset,
  resolvePresetWindow,
  type TimeRangePreset,
  type TimeRangeValue,
} from "./timeRange";

export interface LogRecord {
  id: string;
  timestamp: string;
  observed_timestamp?: string;
  service_name: string;
  severity: string;
  severity_number?: number;
  body: string;
  trace_id?: string;
  span_id?: string;
  event_name?: string;
  scope_name?: string;
  scope_version?: string;
  attributes?: Record<string, string>;
}

export interface LogSearchResponse {
  logs: LogRecord[];
  count: number;
  start: string;
  end: string;
  next_cursor?: string;
}

export interface LogLocation {
  range: TimeRangePreset;
  start: string;
  end: string;
  service: string;
  severity: string;
  q: string;
  eventName: string;
  attributeKey: string;
  attributeValue: string;
  traceID: string;
  spanID: string;
  cursor: string;
}

export const DEFAULT_LOG_LOCATION: LogLocation = {
  range: DEFAULT_TIME_RANGE_PRESET,
  start: "",
  end: "",
  service: "",
  severity: "",
  q: "",
  eventName: "",
  attributeKey: "",
  attributeValue: "",
  traceID: "",
  spanID: "",
  cursor: "",
};

const LOG_URL_KEYS = [
  "range",
  "start",
  "end",
  "service",
  "severity",
  "q",
  "event_name",
  "attribute_key",
  "attribute_value",
  "trace_id",
  "span_id",
  "cursor",
] as const;

export function readLogLocation(search: string = window.location.search): LogLocation {
  const params = new URLSearchParams(search);
  const range = params.get("range");
  return {
    range: isTimeRangePreset(range) ? range : DEFAULT_TIME_RANGE_PRESET,
    start: params.get("start") ?? "",
    end: params.get("end") ?? "",
    service: params.get("service")?.trim() ?? "",
    severity: params.get("severity")?.trim().toUpperCase() ?? "",
    q: params.get("q") ?? "",
    eventName: params.get("event_name")?.trim() ?? "",
    attributeKey: params.get("attribute_key")?.trim() ?? "",
    attributeValue: params.get("attribute_value") ?? "",
    traceID: params.get("trace_id")?.trim().toLowerCase() ?? "",
    spanID: params.get("span_id")?.trim().toLowerCase() ?? "",
    cursor: params.get("cursor") ?? "",
  };
}

export function writeLogLocation(params: URLSearchParams, location: LogLocation) {
  for (const key of LOG_URL_KEYS) params.delete(key);
  if (location.range !== DEFAULT_LOG_LOCATION.range) params.set("range", location.range);
  if (location.start) params.set("start", location.start);
  if (location.end) params.set("end", location.end);
  if (location.service.trim()) params.set("service", location.service.trim());
  if (location.severity) params.set("severity", location.severity);
  if (location.q) params.set("q", location.q);
  if (location.eventName.trim()) params.set("event_name", location.eventName.trim());
  if (location.attributeKey.trim()) params.set("attribute_key", location.attributeKey.trim());
  if (location.attributeValue || location.attributeKey) {
    params.set("attribute_value", location.attributeValue);
  }
  if (location.traceID) params.set("trace_id", location.traceID);
  if (location.spanID) params.set("span_id", location.spanID);
  if (location.cursor) params.set("cursor", location.cursor);
  return params;
}

export function normalizeSpanID(raw: string): string | null {
  const value = raw.trim().toLowerCase();
  return /^[0-9a-f]{16}$/.test(value) && !/^0{16}$/.test(value) ? value : null;
}

export function logLocationError(location: LogLocation): string {
  if (location.traceID && !normalizeTraceID(location.traceID)) {
    return "Trace ID must be 32 hexadecimal characters and not all zeroes.";
  }
  if (location.spanID && !normalizeSpanID(location.spanID)) {
    return "Span ID must be 16 hexadecimal characters and not all zeroes.";
  }
  if (!location.attributeKey.trim() && location.attributeValue) return "Provide an attribute key for the value filter.";
  if (location.start && Number.isNaN(Date.parse(location.start))) {
    return "Start time must be a valid RFC3339 timestamp.";
  }
  if (location.end && Number.isNaN(Date.parse(location.end))) {
    return "End time must be a valid RFC3339 timestamp.";
  }
  if (location.start && location.end && Date.parse(location.end) < Date.parse(location.start)) {
    return "End time cannot be before start time.";
  }
  if (location.start && location.end && Date.parse(location.end) - Date.parse(location.start) > MAX_CUSTOM_RANGE_MS) {
    return "Time range cannot exceed 30 days.";
  }
  return "";
}

export function buildLogSearchURL(
  location: LogLocation,
  tagQuery: string,
  now = Date.now(),
): string {
  const params = new URLSearchParams(tagQuery);
  // A complete start/end pair wins over `range`; otherwise resolve the preset
  // from a single `now` so both bounds come from the same instant.
  const relative = resolvePresetWindow(location.range, now);
  const start = location.start || relative.start;
  const end = location.end || relative.end;
  params.set("start", start);
  params.set("end", end);
  const values: Array<[string, string]> = [
    ["service", location.service],
    ["severity", location.severity],
    ["q", location.q],
    ["event_name", location.eventName],
    ["attribute_key", location.attributeKey],
    ["attribute_value", location.attributeValue],
    ["trace_id", location.traceID],
    ["span_id", location.spanID],
    ["cursor", location.cursor],
  ];
  for (const [key, value] of values) {
    if (value || (location.attributeKey && key === "attribute_value")) params.set(key, value);
  }
  params.set("limit", "100");
  return `/api/v1/logs/search?${params}`;
}

/** The picker value for a location: fixed when both bounds are present. */
export function logTimeRange(location: LogLocation): TimeRangeValue {
  return location.start && location.end
    ? { kind: "fixed", start: location.start, end: location.end }
    : { kind: "relative", preset: location.range };
}

/** Applies a picker selection, clearing fixed bounds for presets. */
export function withLogTimeRange(location: LogLocation, value: TimeRangeValue): LogLocation {
  return value.kind === "fixed"
    ? { ...location, range: DEFAULT_TIME_RANGE_PRESET, start: value.start, end: value.end }
    : { ...location, range: value.preset, start: "", end: "" };
}

export function hasLogFilters(location: LogLocation, tagQuery: string): boolean {
  return Boolean(
    location.service ||
      location.severity ||
      location.q ||
      location.eventName ||
      location.attributeKey ||
      location.attributeValue ||
      location.traceID ||
      location.spanID ||
      location.range !== DEFAULT_LOG_LOCATION.range ||
      location.start ||
      location.end ||
      new URLSearchParams(tagQuery).getAll("tag").length,
  );
}

export async function fetchLogSearch(
  location: LogLocation,
  tagQuery: string,
  signal?: AbortSignal,
): Promise<LogSearchResponse> {
  const response = await fetch(buildLogSearchURL(location, tagQuery), {
    credentials: "same-origin",
    signal,
  });
  if (!response.ok) {
    const body = (await response.json().catch(() => null)) as { error?: string } | null;
    throw new Error(body?.error || "Unable to load logs.");
  }
  return (await response.json()) as LogSearchResponse;
}
