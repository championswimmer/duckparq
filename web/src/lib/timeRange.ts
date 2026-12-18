const MINUTE_MS = 60_000;
const HOUR_MS = 60 * MINUTE_MS;
const DAY_MS = 24 * HOUR_MS;

/**
 * Relative presets in display order. `key` is the stable URL value; `label`
 * is the short pill text; `title` is the accessible description and tooltip.
 */
export const TIME_RANGE_PRESETS = [
  { key: "15m", label: "15m", title: "Last 15 minutes", durationMs: 15 * MINUTE_MS },
  { key: "30m", label: "30m", title: "Last 30 minutes", durationMs: 30 * MINUTE_MS },
  { key: "1h", label: "1h", title: "Last hour", durationMs: HOUR_MS },
  { key: "6h", label: "6h", title: "Last 6 hours", durationMs: 6 * HOUR_MS },
  { key: "12h", label: "12h", title: "Last 12 hours", durationMs: 12 * HOUR_MS },
  { key: "24h", label: "1d", title: "Last 24 hours", durationMs: DAY_MS },
  { key: "48h", label: "2d", title: "Last 48 hours", durationMs: 2 * DAY_MS },
  { key: "7d", label: "1w", title: "Last 7 days", durationMs: 7 * DAY_MS },
  // A rolling 30 days rather than a calendar month: the logs API caps explicit
  // windows at 30 days, so a 31-day month would fail.
  { key: "30d", label: "1mo", title: "Last 30 days", durationMs: 30 * DAY_MS },
] as const;

export type TimeRangePreset = (typeof TIME_RANGE_PRESETS)[number]["key"];

export const DEFAULT_TIME_RANGE_PRESET: TimeRangePreset = "24h";

/** Longest explicit window the logs API accepts (inclusive). */
export const MAX_CUSTOM_RANGE_MS = 30 * DAY_MS;

export type TimeRangeValue =
  | { kind: "relative"; preset: TimeRangePreset }
  | { kind: "fixed"; start: string; end: string };

const DURATIONS = new Map<string, number>(TIME_RANGE_PRESETS.map((preset) => [preset.key, preset.durationMs]));

export function isTimeRangePreset(value: unknown): value is TimeRangePreset {
  return typeof value === "string" && DURATIONS.has(value);
}

export function presetDurationMs(preset: TimeRangePreset): number {
  return DURATIONS.get(preset)!;
}

/** Resolves a relative preset against a single `now` so both bounds agree. */
export function resolvePresetWindow(preset: TimeRangePreset, now = Date.now()): { start: string; end: string } {
  return {
    start: new Date(now - presetDurationMs(preset)).toISOString(),
    end: new Date(now).toISOString(),
  };
}

/** `YYYY-MM-DDTHH:mm:ss` in UTC, the value format of a `datetime-local` input with seconds. */
export function toUTCInputValue(iso: string): string {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return "";
  return new Date(ms).toISOString().slice(0, 19);
}

const INPUT_PATTERN = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?$/;

/** Parses a `datetime-local` value as UTC. Returns epoch ms, or null when invalid. */
export function parseUTCInputValue(value: string): number | null {
  const match = INPUT_PATTERN.exec(value.trim());
  if (!match) return null;
  const [, y, mo, d, h, mi, s = "0", frac = "0"] = match;
  const ms = Date.UTC(+y, +mo - 1, +d, +h, +mi, +s, +frac.padEnd(3, "0"));
  const date = new Date(ms);
  // Reject roll-over dates such as 2026-02-31.
  if (date.getUTCFullYear() !== +y || date.getUTCMonth() !== +mo - 1 || date.getUTCDate() !== +d) return null;
  if (+h > 23 || +mi > 59 || +s > 59) return null;
  return ms;
}

/** Human-readable UTC timestamp; keeps milliseconds only when present. */
export function formatUTCTimestamp(iso: string): string {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return iso;
  const text = new Date(ms).toISOString().replace("T", " ").replace("Z", "");
  return text.endsWith(".000") ? text.slice(0, -4) : text;
}

/** Human-readable relative elapsed time (e.g. `1min ago`, `4hrs ago`). */
export function formatRelativeTime(iso: string, now = Date.now()): string {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return iso;
  const diffMs = now - ms;
  if (diffMs <= -MINUTE_MS) {
    return new Date(ms).toISOString().replace(".000Z", "Z");
  }
  if (diffMs < 5_000) return "just now";
  if (diffMs < MINUTE_MS) return `${Math.floor(diffMs / 1000)}s ago`;
  if (diffMs < HOUR_MS) return `${Math.floor(diffMs / MINUTE_MS)}min ago`;
  if (diffMs < DAY_MS) {
    const hours = Math.floor(diffMs / HOUR_MS);
    return `${hours === 1 ? "1hr" : `${hours}hrs`} ago`;
  }
  const days = Math.floor(diffMs / DAY_MS);
  if (days < 30) {
    return `${days === 1 ? "1 day" : `${days} days`} ago`;
  }
  const months = Math.floor(days / 30);
  if (months < 12) {
    return `${months === 1 ? "1mo" : `${months}mos`} ago`;
  }
  const years = Math.max(1, Math.floor(days / 365));
  return `${years === 1 ? "1yr" : `${years}yrs`} ago`;
}

export interface CustomRangeErrors {
  from?: string;
  to?: string;
}

export interface CustomRangeResult {
  errors: CustomRangeErrors;
  start?: string;
  end?: string;
}

/**
 * Validates `datetime-local` (UTC) inputs. An input equal to its original
 * value at second precision keeps the original string, so shared-URL bounds
 * with sub-second precision survive an edit of the other endpoint.
 */
export function validateCustomRange(
  fromInput: string,
  toInput: string,
  original: { start?: string; end?: string } = {},
  maxDurationMs = MAX_CUSTOM_RANGE_MS,
): CustomRangeResult {
  const errors: CustomRangeErrors = {};
  const from = fromInput.trim() ? parseUTCInputValue(fromInput) : null;
  const to = toInput.trim() ? parseUTCInputValue(toInput) : null;
  if (!fromInput.trim()) errors.from = "Enter a start date and time.";
  else if (from === null) errors.from = "Enter a valid start date and time.";
  if (!toInput.trim()) errors.to = "Enter an end date and time.";
  else if (to === null) errors.to = "Enter a valid end date and time.";
  if (from === null || to === null) return { errors };

  const start = keepOriginal(from, original.start) ?? new Date(from).toISOString();
  const end = keepOriginal(to, original.end) ?? new Date(to).toISOString();
  const startMs = Date.parse(start);
  const endMs = Date.parse(end);
  if (endMs <= startMs) {
    errors.to = "End must be after start.";
  } else if (endMs - startMs > maxDurationMs) {
    errors.to = `Range cannot exceed ${formatDuration(maxDurationMs)}.`;
  }
  if (errors.from || errors.to) return { errors };
  return { errors, start, end };
}

function keepOriginal(inputMs: number, original?: string): string | undefined {
  if (!original) return undefined;
  const originalMs = Date.parse(original);
  if (Number.isNaN(originalMs)) return undefined;
  return Math.floor(originalMs / 1000) * 1000 === inputMs ? original : undefined;
}

function formatDuration(ms: number): string {
  if (ms % DAY_MS === 0) return `${ms / DAY_MS} days`;
  if (ms % HOUR_MS === 0) return `${ms / HOUR_MS} hours`;
  return `${Math.round(ms / MINUTE_MS)} minutes`;
}
