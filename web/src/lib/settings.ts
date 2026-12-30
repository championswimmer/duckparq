import { useEffect, useState } from "react";

export type SettingKey =
  | "flush_interval"
  | "flush_max_batch"
  | "buffer_max_records"
  | "retention"
  | "compaction_interval"
  | "compaction_min_files"
  | "compaction_max_file_size"
  | "compaction_max_files"
  | "session_ttl"
  | "duckdb_memory_limit"
  | "duckdb_threads"
  | "duckdb_max_temp_directory_size"
  | "dashboard_refresh_interval"
  | "logs_follow_interval";

export type SettingValues = Record<SettingKey, string>;

export interface SettingsResponse {
  settings: SettingValues;
  defaults: SettingValues;
  updated_at?: string;
}

export class SettingsApiError extends Error {
  readonly key?: string;

  constructor(message: string, key?: string) {
    super(message);
    this.name = "SettingsApiError";
    this.key = key;
  }
}

async function request(init?: RequestInit): Promise<SettingsResponse> {
  const res = await fetch("/api/v1/settings", {
    credentials: "same-origin",
    ...init,
    headers: init?.body ? { "Content-Type": "application/json" } : undefined,
  });
  const body = (await res.json().catch(() => ({}))) as Partial<SettingsResponse> & {
    error?: string;
    key?: string;
  };
  if (!res.ok) {
    throw new SettingsApiError(body.error || `Settings request failed (${res.status})`, body.key);
  }
  const data = body as SettingsResponse;
  publish(data.settings);
  return data;
}

export function fetchSettings(): Promise<SettingsResponse> {
  return request();
}

export function saveSettings(values: Partial<SettingValues>): Promise<SettingsResponse> {
  return request({ method: "PUT", body: JSON.stringify({ settings: values }) });
}

/** Parses a Go-style duration ("90s", "5m", "6h", "1h30m", "0") into milliseconds. */
export function parseDurationMs(value: string | undefined): number | null {
  if (!value) return null;
  const trimmed = value.trim();
  if (trimmed === "0") return 0;
  const units: Record<string, number> = { ms: 1, s: 1_000, m: 60_000, h: 3_600_000 };
  const pattern = /(\d+(?:\.\d+)?)(ms|s|m|h)/g;
  let total = 0;
  let consumed = 0;
  for (const match of trimmed.matchAll(pattern)) {
    total += Number(match[1]) * units[match[2]];
    consumed += match[0].length;
  }
  return consumed === trimmed.length && consumed > 0 ? total : null;
}

// --- Shared cache so pages pick up refresh intervals after a save. ---

let cached: SettingValues | null = null;
const listeners = new Set<(values: SettingValues) => void>();

function publish(values: SettingValues) {
  cached = values;
  listeners.forEach((listener) => listener(values));
}

/** Loads settings into the shared cache; failures keep the built-in fallbacks. */
export function preloadSettings(): void {
  void fetchSettings().catch(() => undefined);
}

/**
 * Returns a setting's duration in ms from the shared cache (filled by
 * preloadSettings or a save), or fallbackMs until settings are loaded.
 */
export function useDurationSetting(key: SettingKey, fallbackMs: number): number {
  const [values, setValues] = useState<SettingValues | null>(cached);
  useEffect(() => {
    listeners.add(setValues);
    if (cached) setValues(cached);
    return () => {
      listeners.delete(setValues);
    };
  }, []);
  const parsed = parseDurationMs(values?.[key]);
  return parsed ?? fallbackMs;
}
