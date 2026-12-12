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
  /** Selected severity levels; an empty list means Any (unrestricted). */
  severities: string[];
  q: string;
  eventName: string;
  attributeKey: string;
  attributeValue: string;
  traceID: string;
  spanID: string;
  cursor: string;
}

export const SEVERITY_LEVELS = ["TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL"] as const;

/** INFO and above: the selection a fresh Logs Explorer visit starts with. */
export const DEFAULT_LOG_SEVERITIES: readonly string[] = ["INFO", "WARN", "ERROR", "FATAL"];

const SEVERITY_RANK = new Map<string, number>(SEVERITY_LEVELS.map((level, index) => [level, index]));

/** Trims, upper-cases, deduplicates and orders severities (standard levels first, then custom ones). */
export function normalizeSeverities(values: Iterable<string>): string[] {
  const unique = new Set<string>();
  for (const value of values) {
    const normalized = value.trim().toUpperCase();
    if (normalized) unique.add(normalized);
  }
  return [...unique].sort((a, b) => {
    const left = SEVERITY_RANK.get(a);
    const right = SEVERITY_RANK.get(b);
    if (left !== undefined && right !== undefined) return left - right;
    if (left !== undefined) return -1;
    if (right !== undefined) return 1;
    return a < b ? -1 : a > b ? 1 : 0;
  });
}

export function sameSeverities(left: readonly string[], right: readonly string[]): boolean {
  const a = normalizeSeverities(left);
  const b = normalizeSeverities(right);
  return a.length === b.length && a.every((value, index) => value === b[index]);
}

/** Human-readable summary of a severity selection, e.g. "INFO and above". */
export function summarizeSeverities(values: readonly string[]): string {
  const selected = normalizeSeverities(values);
  if (selected.length === 0) return "Any";
  const lowest = SEVERITY_RANK.get(selected[0]);
  if (lowest !== undefined && sameSeverities(selected, SEVERITY_LEVELS.slice(lowest))) {
    if (lowest === 0) return "All levels";
    return selected.length === 1 ? selected[0] : `${selected[0]} and above`;
  }
  if (selected.length <= 3) return selected.join(", ");
  return `${selected.slice(0, 2).join(", ")} +${selected.length - 2}`;
}

export const DEFAULT_LOG_LOCATION: LogLocation = {
  range: DEFAULT_TIME_RANGE_PRESET,
  start: "",
  end: "",
  service: "",
  severities: [...DEFAULT_LOG_SEVERITIES],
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
    // A missing parameter means the page default; an explicit (even empty)
    // `severity=` is a deliberate selection, where only empty values mean Any.
    severities: params.has("severity")
      ? normalizeSeverities(params.getAll("severity"))
      : [...DEFAULT_LOG_SEVERITIES],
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
  if (!sameSeverities(location.severities, DEFAULT_LOG_SEVERITIES)) {
    const severities = normalizeSeverities(location.severities);
    if (severities.length === 0) params.set("severity", "");
    for (const severity of severities) params.append("severity", severity);
  }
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
  params.delete("severity");
  for (const severity of normalizeSeverities(location.severities)) params.append("severity", severity);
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
      !sameSeverities(location.severities, DEFAULT_LOG_SEVERITIES) ||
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
