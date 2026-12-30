import { useEffect, useMemo, useState, type FormEvent } from "react";
import {
  fetchSettings,
  saveSettings,
  SettingsApiError,
  type SettingKey,
  type SettingValues,
} from "../lib/settings";

interface FieldSpec {
  key: SettingKey;
  label: string;
  help: string;
  kind: "duration" | "int";
}

interface SectionSpec {
  title: string;
  description: string;
  fields: FieldSpec[];
}

const SECTIONS: SectionSpec[] = [
  {
    title: "Ingest buffer",
    description: "How incoming telemetry is batched in memory before it is written to DuckLake.",
    fields: [
      {
        key: "flush_interval",
        label: "Flush interval",
        help: "How often buffered records are written to storage. Shorter means fresher data and more Parquet files.",
        kind: "duration",
      },
      {
        key: "flush_max_batch",
        label: "Flush batch size",
        help: "Flush early once this many records are buffered.",
        kind: "int",
      },
      {
        key: "buffer_max_records",
        label: "Buffer capacity",
        help: "Maximum buffered records; ingest requests beyond this are rejected (backpressure).",
        kind: "int",
      },
    ],
  },
  {
    title: "Storage",
    description: "Retention and small-file compaction for the DuckLake Parquet store.",
    fields: [
      {
        key: "retention",
        label: "Retention",
        help: "Data older than this is deleted during the daily maintenance run. 0 keeps data forever.",
        kind: "duration",
      },
      {
        key: "compaction_interval",
        label: "Compaction interval",
        help: "How often small Parquet files are merged. 0 disables scheduled compaction.",
        kind: "duration",
      },
      {
        key: "compaction_min_files",
        label: "Compaction min files",
        help: "Only compact a table once it has at least this many small files.",
        kind: "int",
      },
      {
        key: "compaction_max_file_size",
        label: "Small file threshold (bytes)",
        help: "Files smaller than this are merged (default 64 MiB). Must exceed one flush file, or nothing compacts.",
        kind: "int",
      },
      {
        key: "compaction_max_files",
        label: "Compaction max files",
        help: "Upper bound on files merged per table per run.",
        kind: "int",
      },
    ],
  },
  {
    title: "DuckDB resources",
    description:
      "Bound native memory, worker threads, and disk spilling for DuckDB queries and maintenance.",
    fields: [
      {
        key: "duckdb_memory_limit",
        label: "Memory limit (bytes)",
        help: "Global DuckDB buffer-manager limit. Provide at least 128 MiB for each configured thread.",
        kind: "int",
      },
      {
        key: "duckdb_threads",
        label: "Worker threads",
        help: "Maximum DuckDB worker threads shared by query and maintenance connections.",
        kind: "int",
      },
      {
        key: "duckdb_max_temp_directory_size",
        label: "Temporary storage limit (bytes)",
        help: "Maximum spill storage in the dedicated duckdb-tmp directory beside the catalog.",
        kind: "int",
      },
    ],
  },
  {
    title: "Web app",
    description: "Refresh cadence and session lifetime for the dashboard UI.",
    fields: [
      {
        key: "dashboard_refresh_interval",
        label: "Dashboard auto-refresh",
        help: "How often open dashboards reload their widgets. 0 turns auto-refresh off.",
        kind: "duration",
      },
      {
        key: "logs_follow_interval",
        label: "Log live-tail refresh",
        help: "Polling interval while following logs.",
        kind: "duration",
      },
      {
        key: "session_ttl",
        label: "Session lifetime",
        help: "How long a login stays valid. Applies to new sessions.",
        kind: "duration",
      },
    ],
  },
];

export function Settings() {
  const [saved, setSaved] = useState<SettingValues | null>(null);
  const [defaults, setDefaults] = useState<SettingValues | null>(null);
  const [draft, setDraft] = useState<SettingValues | null>(null);
  const [updatedAt, setUpdatedAt] = useState<string | undefined>();
  const [loadError, setLoadError] = useState("");
  const [saveError, setSaveError] = useState<{ message: string; key?: string } | null>(null);
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);

  function load() {
    setLoadError("");
    fetchSettings()
      .then((data) => {
        setSaved(data.settings);
        setDefaults(data.defaults);
        setDraft(data.settings);
        setUpdatedAt(data.updated_at);
      })
      .catch((err: Error) => setLoadError(err.message));
  }

  useEffect(load, []);

  const changed = useMemo(() => {
    if (!saved || !draft) return {} as Partial<SettingValues>;
    const diff: Partial<SettingValues> = {};
    for (const key of Object.keys(draft) as SettingKey[]) {
      if (draft[key].trim() !== saved[key]) diff[key] = draft[key].trim();
    }
    return diff;
  }, [saved, draft]);
  const dirty = Object.keys(changed).length > 0;

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!dirty) return;
    setBusy(true);
    setSaveError(null);
    setStatus("");
    try {
      const data = await saveSettings(changed);
      setSaved(data.settings);
      setDraft(data.settings);
      setUpdatedAt(data.updated_at);
      setStatus("Settings saved and applied.");
    } catch (err) {
      const e = err as SettingsApiError;
      setSaveError({ message: e.message, key: e.key });
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="dp-eyebrow">Config · Settings</p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">Settings</h1>
          <p className="mt-1 max-w-2xl text-xs text-dp-secondary">
            Runtime settings are stored in the metadata database and apply immediately, without a
            restart. Durations use units like <span className="font-mono">30s</span>,{" "}
            <span className="font-mono">5m</span>, <span className="font-mono">6h</span>.
          </p>
        </div>
        {updatedAt && (
          <p className="font-mono text-[11px] tabular-nums text-dp-muted">
            Last saved {new Date(updatedAt).toLocaleString()}
          </p>
        )}
      </div>

      {loadError ? (
        <p role="alert" className="dp-alert-err">
          {loadError}{" "}
          <button type="button" className="dp-btn-secondary ml-2 px-2 text-xs" onClick={load}>
            Retry
          </button>
        </p>
      ) : !draft || !defaults ? (
        <p role="status" className="text-sm text-dp-secondary">
          Loading settings…
        </p>
      ) : (
        <form onSubmit={submit} className="space-y-8">
          <fieldset disabled={busy} className="space-y-8">
            {SECTIONS.map((section) => (
              <div key={section.title} className="border-t border-dp-subtle pt-4">
                <h2 className="text-sm font-semibold text-dp-heading">{section.title}</h2>
                <p className="mt-0.5 text-xs text-dp-secondary">{section.description}</p>
                <div className="mt-3 divide-y divide-dp-subtle">
                  {section.fields.map((field) => {
                    const id = `setting-${field.key}`;
                    const isDefault = draft[field.key].trim() === defaults[field.key];
                    const invalid = saveError?.key === field.key;
                    return (
                      <div
                        key={field.key}
                        className="grid gap-2 py-3 sm:grid-cols-[minmax(0,1fr)_14rem] sm:items-center"
                      >
                        <div>
                          <label htmlFor={id} className="text-sm text-dp-primary">
                            {field.label}
                          </label>
                          <p id={`${id}-help`} className="mt-0.5 text-xs text-dp-secondary">
                            {field.help}
                          </p>
                        </div>
                        <div>
                          <input
                            id={id}
                            name={field.key}
                            value={draft[field.key]}
                            inputMode={field.kind === "int" ? "numeric" : "text"}
                            aria-describedby={`${id}-help`}
                            aria-invalid={invalid || undefined}
                            onChange={(event) => {
                              setDraft({ ...draft, [field.key]: event.target.value });
                              setStatus("");
                              if (invalid) setSaveError(null);
                            }}
                            className="dp-input w-full font-mono text-sm tabular-nums"
                          />
                          <p className="mt-1 flex items-center justify-between font-mono text-[11px] text-dp-muted">
                            <span>default {defaults[field.key]}</span>
                            {!isDefault && (
                              <button
                                type="button"
                                className="text-dp-accent-ink hover:underline"
                                onClick={() =>
                                  setDraft({ ...draft, [field.key]: defaults[field.key] })
                                }
                              >
                                Use default
                              </button>
                            )}
                          </p>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            ))}
          </fieldset>

          {saveError && (
            <p role="alert" className="dp-alert-err">
              {saveError.message}
            </p>
          )}
          <div className="flex items-center gap-3 border-t border-dp-subtle pt-4">
            <button type="submit" disabled={!dirty || busy} className="dp-btn-primary px-4 disabled:opacity-60">
              {busy ? "Saving…" : "Save settings"}
            </button>
            <button
              type="button"
              disabled={!dirty || busy}
              className="dp-btn-secondary px-3 disabled:opacity-60"
              onClick={() => {
                setDraft(saved);
                setSaveError(null);
              }}
            >
              Discard changes
            </button>
            {status && (
              <p role="status" className="text-xs text-dp-ok-ink">
                {status}
              </p>
            )}
          </div>
        </form>
      )}
    </section>
  );
}
