import { describe, expect, it } from "vitest";
import { DEFAULT_LOG_LOCATION, buildLogSearchURL, logLocationError, readLogLocation, writeLogLocation } from "./logs";
import {
  TIME_RANGE_PRESETS,
  formatRelativeTime,
  formatUTCTimestamp,
  parseUTCInputValue,
  validateCustomRange,
} from "./timeRange";

const now = Date.parse("2026-12-11T12:00:00.000Z");
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

describe("time range presets", () => {
  it("lists the nine pills in order", () => {
    expect(TIME_RANGE_PRESETS.map((preset) => preset.label)).toEqual([
      "15m", "30m", "1h", "6h", "12h", "1d", "2d", "1w", "1mo",
    ]);
    expect(TIME_RANGE_PRESETS.map((preset) => preset.key)).toEqual([
      "15m", "30m", "1h", "6h", "12h", "24h", "48h", "7d", "30d",
    ]);
    expect(TIME_RANGE_PRESETS.at(-1)?.title).toBe("Last 30 days");
  });

  it.each([
    ["15m", 15 * MIN],
    ["30m", 30 * MIN],
    ["1h", HOUR],
    ["6h", 6 * HOUR],
    ["12h", 12 * HOUR],
    ["24h", DAY],
    ["48h", 48 * HOUR],
    ["7d", 7 * DAY],
    ["30d", 30 * DAY],
  ] as const)("sends exactly %s with a frozen clock", (range, duration) => {
    const url = new URL(buildLogSearchURL({ ...DEFAULT_LOG_LOCATION, range }, "", now), "http://duckparq.test");
    expect(url.searchParams.get("end")).toBe("2026-12-11T12:00:00.000Z");
    expect(Date.parse(url.searchParams.get("end")!) - Date.parse(url.searchParams.get("start")!)).toBe(duration);
  });

  it("keeps legacy links and the default, and prefers a complete start/end pair", () => {
    expect(readLogLocation("").range).toBe("24h");
    expect(readLogLocation("?range=7d").range).toBe("7d");
    expect(readLogLocation("?range=bogus").range).toBe("24h");
    const fixed = readLogLocation("?range=1h&start=2026-12-01T00:00:00Z&end=2026-12-02T00:00:00Z");
    const url = new URL(buildLogSearchURL(fixed, "", now), "http://duckparq.test");
    expect(url.searchParams.get("start")).toBe("2026-12-01T00:00:00Z");
    expect(url.searchParams.get("end")).toBe("2026-12-02T00:00:00Z");
  });

  it("round-trips new presets through the URL", () => {
    for (const range of ["30m", "12h", "48h"] as const) {
      const params = writeLogLocation(new URLSearchParams(), { ...DEFAULT_LOG_LOCATION, range });
      expect(params.get("range")).toBe(range);
      expect(readLogLocation(params.toString()).range).toBe(range);
    }
  });

  it("rejects fixed URL windows longer than 30 days", () => {
    const start = "2026-11-01T00:00:00Z";
    expect(logLocationError({ ...DEFAULT_LOG_LOCATION, start, end: "2026-12-01T00:00:00Z" })).toBe("");
    expect(logLocationError({ ...DEFAULT_LOG_LOCATION, start, end: "2026-12-01T00:00:01Z" })).toMatch(/30 days/);
  });
});

describe("custom range validation", () => {
  it("parses datetime-local values as UTC with or without seconds", () => {
    expect(parseUTCInputValue("2026-12-11T23:30")).toBe(Date.parse("2026-12-11T23:30:00Z"));
    expect(parseUTCInputValue("2026-12-11T23:30:05")).toBe(Date.parse("2026-12-11T23:30:05Z"));
    expect(parseUTCInputValue("2026-02-31T00:00:00")).toBeNull();
    expect(parseUTCInputValue("nope")).toBeNull();
  });

  it("requires both endpoints", () => {
    expect(validateCustomRange("", "").errors).toEqual({
      from: "Enter a start date and time.",
      to: "Enter an end date and time.",
    });
  });

  it("rejects reversed and equal bounds", () => {
    expect(validateCustomRange("2026-12-11T12:00:00", "2026-12-11T11:00:00").errors.to).toBe("End must be after start.");
    expect(validateCustomRange("2026-12-11T12:00:00", "2026-12-11T12:00:00").errors.to).toBe("End must be after start.");
  });

  it("allows exactly 30 days and rejects one second more", () => {
    expect(validateCustomRange("2026-11-11T12:00:00", "2026-12-11T12:00:00")).toEqual({
      errors: {},
      start: "2026-11-11T12:00:00.000Z",
      end: "2026-12-11T12:00:00.000Z",
    });
    expect(validateCustomRange("2026-11-11T12:00:00", "2026-12-11T12:00:01").errors.to).toBe(
      "Range cannot exceed 30 days.",
    );
  });

  it("keeps the original precision of unchanged endpoints", () => {
    const original = { start: "2026-12-11T10:00:00.123456789Z", end: "2026-12-11T12:00:00.5Z" };
    expect(validateCustomRange("2026-12-11T10:00:00", "2026-12-11T13:00:00", original)).toEqual({
      errors: {},
      start: original.start,
      end: "2026-12-11T13:00:00.000Z",
    });
  });

  it("formats UTC timestamps for display", () => {
    expect(formatUTCTimestamp("2026-12-11T23:30:00Z")).toBe("2026-12-11 23:30:00");
    expect(formatUTCTimestamp("2026-12-11T23:30:00.250Z")).toBe("2026-12-11 23:30:00.250");
  });
});

describe("formatRelativeTime", () => {
  const ref = Date.parse("2026-12-11T12:00:00.000Z");
  const isoAgo = (ms: number) => new Date(ref - ms).toISOString();

  it("formats seconds, minutes, hours, days, months, and years", () => {
    expect(formatRelativeTime(isoAgo(0), ref)).toBe("just now");
    expect(formatRelativeTime(isoAgo(4_000), ref)).toBe("just now");
    expect(formatRelativeTime(isoAgo(-30_000), ref)).toBe("just now");
    expect(formatRelativeTime(isoAgo(5_000), ref)).toBe("5s ago");
    expect(formatRelativeTime(isoAgo(45_000), ref)).toBe("45s ago");
    expect(formatRelativeTime(isoAgo(MIN), ref)).toBe("1min ago");
    expect(formatRelativeTime(isoAgo(5 * MIN), ref)).toBe("5min ago");
    expect(formatRelativeTime(isoAgo(59 * MIN), ref)).toBe("59min ago");
    expect(formatRelativeTime(isoAgo(HOUR), ref)).toBe("1hr ago");
    expect(formatRelativeTime(isoAgo(4 * HOUR), ref)).toBe("4hrs ago");
    expect(formatRelativeTime(isoAgo(23 * HOUR), ref)).toBe("23hrs ago");
    expect(formatRelativeTime(isoAgo(DAY), ref)).toBe("1 day ago");
    expect(formatRelativeTime(isoAgo(7 * DAY), ref)).toBe("7 days ago");
    expect(formatRelativeTime(isoAgo(29 * DAY), ref)).toBe("29 days ago");
    expect(formatRelativeTime(isoAgo(30 * DAY), ref)).toBe("1mo ago");
    expect(formatRelativeTime(isoAgo(180 * DAY), ref)).toBe("6mos ago");
    expect(formatRelativeTime(isoAgo(330 * DAY), ref)).toBe("11mos ago");
    expect(formatRelativeTime(isoAgo(360 * DAY), ref)).toBe("1yr ago");
    expect(formatRelativeTime(isoAgo(365 * DAY), ref)).toBe("1yr ago");
    expect(formatRelativeTime(isoAgo(730 * DAY), ref)).toBe("2yrs ago");
  });

  it("falls back to UTC ISO for timestamps more than a minute in the future and passes invalid values through", () => {
    expect(formatRelativeTime("2026-12-11T12:05:00.000Z", ref)).toBe("2026-12-11T12:05:00Z");
    expect(formatRelativeTime("not-a-timestamp", ref)).toBe("not-a-timestamp");
  });
});
