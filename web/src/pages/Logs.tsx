import { useEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import {
  ArrowLeft,
  Check,
  Clock3,
  Copy,
  ExternalLink,
  Pause,
  Play,
  RefreshCw,
  Search,
  Share2,
  X,
} from "lucide-react";
import {
  fetchLogSearch,
  hasLogFilters,
  logLocationError,
  writeLogLocation,
  type LogLocation,
  type LogRecord,
  type LogSearchResponse,
} from "../lib/logs";
import { setAppRoute } from "../lib/navigation";
import type { TraceRange } from "../lib/traces";

const fieldClass =
  "w-full rounded-md border border-dp-default bg-dp-inset px-2.5 py-2 text-sm text-dp-primary placeholder:text-dp-muted focus:border-dp-focus focus:outline-none focus:ring-2 focus:ring-dp-focus-ring";
const secondaryButton =
  "inline-flex items-center justify-center gap-1.5 rounded-md border border-dp-default bg-dp-surface px-2.5 py-2 text-xs font-medium text-dp-secondary transition hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary disabled:cursor-not-allowed disabled:opacity-50";

interface Props {
  location: LogLocation;
  tagQuery: string;
  onLocationChange: (location: LogLocation) => void;
  onClearFilters: () => void;
  onOpenTrace: (traceID: string, spanID?: string) => void;
  onConnect: () => void;
}

export function Logs({
  location,
  tagQuery,
  onLocationChange,
  onClearFilters,
  onOpenTrace,
  onConnect,
}: Props) {
  const [result, setResult] = useState<LogSearchResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const [draft, setDraft] = useState(location);
  const [filterError, setFilterError] = useState("");
  const [following, setFollowing] = useState(false);
  const [lastRefreshed, setLastRefreshed] = useState<Date | null>(null);
  const [selectedID, setSelectedID] = useState("");
  const [copied, setCopied] = useState(false);
  const sequence = useRef(0);
  const busy = useRef(false);

  useEffect(() => {
    setDraft(location);
    setFilterError("");
  }, [location]);

  useEffect(() => {
    const controller = new AbortController();
    const current = ++sequence.current;
    busy.current = true;
    setLoading(true);
    setError("");
    void fetchLogSearch(location, tagQuery, controller.signal)
      .then((response) => {
        if (controller.signal.aborted || sequence.current !== current) return;
        setResult(response);
        setLastRefreshed(new Date());
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted && sequence.current === current) {
          setError(err.message || "Unable to load logs.");
        }
      })
      .finally(() => {
        if (sequence.current === current) {
          busy.current = false;
          setLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    location.range,
    location.start,
    location.end,
    location.service,
    location.severity,
    location.q,
    location.eventName,
    location.attributeKey,
    location.attributeValue,
    location.traceID,
    location.spanID,
    location.cursor,
    tagQuery,
    revision,
  ]);

  useEffect(() => {
    if (!following || location.cursor) return;
    const timer = window.setInterval(() => {
      if (!busy.current) setRevision((value) => value + 1);
    }, 5_000);
    return () => window.clearInterval(timer);
  }, [following, location.cursor]);

  useEffect(() => {
    if (location.cursor && following) setFollowing(false);
  }, [location.cursor, following]);

  const selected = useMemo(
    () => result?.logs.find((log) => log.id === selectedID) ?? null,
    [result, selectedID],
  );

  function submit(event: FormEvent) {
    event.preventDefault();
    const message = logLocationError(draft);
    if (message) {
      setFilterError(message);
      return;
    }
    setFilterError("");
    onLocationChange({ ...draft, cursor: "" });
  }

  async function share() {
    if (!result) return;
    const url = new URL(window.location.href);
    setAppRoute(url, { view: "logs", dashboardID: null });
    const fixed: LogLocation = {
      ...location,
      start: result.start,
      end: result.end,
      cursor: "",
    };
    writeLogLocation(url.searchParams, fixed);
    await copyText(url.toString());
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1_600);
  }

  const filtered = hasLogFilters(location, tagQuery);
  const firstPage = !location.cursor;

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-mist-ink">
            04 // Structured Logs
          </p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">Logs Explorer</h1>
          <p className="mt-1 flex items-center gap-1.5 font-mono text-[10px] tabular-nums text-dp-muted">
            <Clock3 className="h-3 w-3" />
            {lastRefreshed ? `Refreshed ${lastRefreshed.toLocaleTimeString("en-GB", { timeZone: "UTC", hour12: false })} UTC` : "Not refreshed yet"}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            className={secondaryButton}
            onClick={() => setRevision((value) => value + 1)}
            disabled={loading}
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
            Refresh
          </button>
          <button
            type="button"
            className={secondaryButton}
            onClick={() => setFollowing((value) => !value)}
            disabled={Boolean(location.cursor)}
            aria-pressed={following}
          >
            {following ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
            {following ? "Pause follow" : "Follow"}
          </button>
          <button type="button" className={secondaryButton} onClick={() => void share()} disabled={!result}>
            {copied ? <Check className="h-3.5 w-3.5" /> : <Share2 className="h-3.5 w-3.5" />}
            {copied ? "Link copied" : "Share fixed window"}
          </button>
        </div>
      </div>

      <form onSubmit={submit} aria-label="Log filters" className="rounded-xl border border-dp-subtle bg-dp-surface p-3">
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-12">
          <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
            Time range
            <select
              className={fieldClass}
              value={draft.range}
              onChange={(event) => setDraft((current) => ({ ...current, range: event.target.value as TraceRange, start: "", end: "" }))}
            >
              <option value="15m">Last 15 min</option>
              <option value="1h">Last hour</option>
              <option value="6h">Last 6 hours</option>
              <option value="24h">Last 24 hours</option>
              <option value="7d">Last 7 days</option>
              <option value="30d">Last 30 days</option>
            </select>
          </label>
          <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-3">
            Message contains
            <input className={fieldClass} value={draft.q} onChange={(event) => setDraft((current) => ({ ...current, q: event.target.value }))} placeholder="payment failed" />
          </label>
          <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
            Service
            <input className={fieldClass} value={draft.service} onChange={(event) => setDraft((current) => ({ ...current, service: event.target.value }))} placeholder="checkout" />
          </label>
          <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
            Severity
            <select className={fieldClass} value={draft.severity} onChange={(event) => setDraft((current) => ({ ...current, severity: event.target.value }))}>
              <option value="">Any</option>
              <option value="TRACE">Trace</option>
              <option value="DEBUG">Debug</option>
              <option value="INFO">Info</option>
              <option value="WARN">Warn</option>
              <option value="ERROR">Error</option>
              <option value="FATAL">Fatal</option>
            </select>
          </label>
          <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
            Event name
            <input className={fieldClass} value={draft.eventName} onChange={(event) => setDraft((current) => ({ ...current, eventName: event.target.value }))} placeholder="exception" />
          </label>
          <button type="submit" className="inline-flex items-center justify-center gap-2 self-end rounded-md bg-dp-cta px-3 py-2.5 text-sm font-semibold text-dp-cta-ink hover:bg-dp-cta-hover lg:col-span-1">
            <Search className="h-4 w-4" />
            <span className="sr-only">Apply filters</span>
          </button>
        </div>
        <div className="mt-3 grid gap-3 border-t border-dp-subtle pt-3 sm:grid-cols-2 lg:grid-cols-4">
          <FilterInput label="Attribute key" value={draft.attributeKey} onChange={(attributeKey) => setDraft((current) => ({ ...current, attributeKey }))} placeholder="http.route" mono />
          <FilterInput label="Attribute value" value={draft.attributeValue} onChange={(attributeValue) => setDraft((current) => ({ ...current, attributeValue }))} placeholder="/checkout" />
          <FilterInput label="Trace ID" value={draft.traceID} onChange={(traceID) => setDraft((current) => ({ ...current, traceID }))} placeholder="32 hex characters" mono />
          <FilterInput label="Span ID" value={draft.spanID} onChange={(spanID) => setDraft((current) => ({ ...current, spanID }))} placeholder="16 hex characters" mono />
        </div>
        {filterError && <p role="alert" className="mt-2 text-xs text-dp-err-ink">{filterError}</p>}
      </form>

      {location.start && location.end && (
        <p className="font-mono text-[10px] tabular-nums text-dp-muted">
          Fixed window: {location.start} → {location.end} (UTC)
        </p>
      )}
      <p className="text-[11px] text-dp-muted">
        Follow checks every 5 seconds. Newly ingested records appear after the configured buffer flush (default 1 minute).
      </p>

      {selected && (
        <LogInspector
          log={selected}
          onClose={() => setSelectedID("")}
          onOpenTrace={() => onOpenTrace(selected.trace_id!, selected.span_id)}
        />
      )}

      <div className="overflow-hidden rounded-xl border border-dp-subtle bg-dp-surface">
        <div className="flex items-center justify-between border-b border-dp-subtle px-4 py-3">
          <div>
            <h2 className="text-sm font-semibold text-dp-heading">Log results</h2>
            <p className="font-mono text-[10px] text-dp-muted">
              {firstPage ? "" : "Continuation page · "}
              {result ? `${result.logs.length} events` : "Loading"}
              {following ? " · following" : ""}
            </p>
          </div>
          {!firstPage && (
            <button type="button" className={secondaryButton} onClick={() => onLocationChange({ ...location, cursor: "" })}>
              <ArrowLeft className="h-3.5 w-3.5" />
              First page
            </button>
          )}
        </div>

        {error ? (
          <StatePanel title="Logs could not be loaded" description={error} tone="error" action="Retry" onAction={() => setRevision((value) => value + 1)} />
        ) : !result ? (
          <div role="status" className="flex items-center justify-center gap-2 px-6 py-16 text-sm text-dp-secondary">
            <RefreshCw className="h-4 w-4 animate-spin" />
            Loading logs…
          </div>
        ) : result.logs.length === 0 ? (
          filtered ? (
            <StatePanel title="No logs match these filters" description="Try a wider time range or remove message, service, severity, tag, correlation, and attribute filters." action="Clear filters" onAction={onClearFilters} />
          ) : (
            <StatePanel title="No logs yet" description="Connect an OpenTelemetry or Datadog source, then emit a log to start investigating." action="Connect a source" onAction={onConnect} />
          )
        ) : (
          <LogTable
            logs={result.logs}
            selectedID={selectedID}
            onOpen={(log) => setSelectedID(log.id)}
          />
        )}
        {result?.next_cursor && (
          <div className="flex justify-end border-t border-dp-subtle px-4 py-3">
            <button
              type="button"
              className={secondaryButton}
              onClick={() => {
                setFollowing(false);
                onLocationChange({
                  ...location,
                  start: result.start,
                  end: result.end,
                  cursor: result.next_cursor!,
                });
              }}
            >
              Older events
            </button>
          </div>
        )}
      </div>
    </section>
  );
}

function FilterInput({ label, value, onChange, placeholder, mono = false }: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
  mono?: boolean;
}) {
  return (
    <label className="grid gap-1 text-xs text-dp-secondary">
      {label}
      <input className={`${fieldClass} ${mono ? "font-mono tabular-nums" : ""}`} value={value} onChange={(event) => onChange(event.target.value)} placeholder={placeholder} autoComplete="off" spellCheck={!mono} />
    </label>
  );
}

function LogTable({ logs, selectedID, onOpen }: { logs: LogRecord[]; selectedID: string; onOpen: (log: LogRecord) => void }) {
  function onKeyDown(event: KeyboardEvent<HTMLTableRowElement>, log: LogRecord) {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      onOpen(log);
    }
  }
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[820px] text-left text-sm">
        <thead className="border-b border-dp-subtle bg-dp-inset/50 font-mono text-[10px] uppercase tracking-wide text-dp-muted">
          <tr>
            <th className="px-4 py-2.5 font-medium">Time UTC</th>
            <th className="px-4 py-2.5 font-medium">Severity</th>
            <th className="px-4 py-2.5 font-medium">Service</th>
            <th className="px-4 py-2.5 font-medium">Message</th>
            <th className="px-4 py-2.5 font-medium">Event</th>
          </tr>
        </thead>
        <tbody>
          {logs.map((log) => (
            <tr
              key={log.id}
              tabIndex={0}
              aria-label={`Open log ${log.id} from ${log.service_name}`}
              aria-selected={selectedID === log.id}
              onClick={() => onOpen(log)}
              onKeyDown={(event) => onKeyDown(event, log)}
              className={`cursor-pointer border-b border-dp-subtle last:border-0 focus:outline-none focus:ring-2 focus:ring-inset focus:ring-dp-focus-ring hover:bg-dp-elevated/60 ${selectedID === log.id ? "bg-dp-mist-soft" : ""}`}
            >
              <td className="whitespace-nowrap px-4 py-3 font-mono text-[11px] tabular-nums text-dp-secondary">
                {formatLogTime(log.timestamp)}
              </td>
              <td className="px-4 py-3"><Severity value={log.severity} /></td>
              <td className="px-4 py-3 font-mono text-xs">{log.service_name || "unknown"}</td>
              <td className="max-w-xl px-4 py-3">
                <p className="truncate font-mono text-xs text-dp-primary">{singleLine(log.body)}</p>
              </td>
              <td className="max-w-48 truncate px-4 py-3 font-mono text-[11px] text-dp-muted">{log.event_name || "—"}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function LogInspector({ log, onClose, onOpenTrace }: { log: LogRecord; onClose: () => void; onOpenTrace: () => void }) {
  return (
    <section aria-label="Log inspector" className="overflow-hidden rounded-xl border border-dp-strong bg-dp-surface">
      <div className="flex items-start justify-between gap-3 border-b border-dp-subtle px-4 py-3">
        <div>
          <p className="font-mono text-[10px] uppercase tracking-wide text-dp-mist-ink">Selected log</p>
          <h2 className="mt-1 text-sm font-semibold text-dp-heading">{log.service_name} · {log.event_name || "log event"}</h2>
        </div>
        <button type="button" className={secondaryButton} onClick={onClose}><X className="h-3.5 w-3.5" />Close</button>
      </div>
      <div className="grid gap-5 p-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div>
          <h3 className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">Full body</h3>
          <pre className="mt-2 max-h-[32rem] overflow-auto whitespace-pre-wrap break-words rounded-md border border-dp-subtle bg-dp-inset p-3 font-mono text-xs leading-relaxed text-dp-primary">{prettyBody(log.body)}</pre>
        </div>
        <dl className="space-y-3 text-xs">
          <Detail label="Event time" value={`${log.timestamp} UTC`} />
          <Detail label="Observed time" value={log.observed_timestamp ? `${log.observed_timestamp} UTC` : "not recorded"} />
          <Detail label="Severity" value={`${log.severity}${log.severity_number ? ` (${log.severity_number})` : ""}`} />
          <Detail label="Scope" value={[log.scope_name, log.scope_version].filter(Boolean).join(" @ ") || "not recorded"} />
          <Detail label="Trace ID" value={log.trace_id || "not correlated"} copy />
          <Detail label="Span ID" value={log.span_id || "not correlated"} copy />
          {log.trace_id && (
            <button type="button" className={secondaryButton} onClick={onOpenTrace}>
              <ExternalLink className="h-3.5 w-3.5" />Open matching trace
            </button>
          )}
        </dl>
      </div>
      <div className="border-t border-dp-subtle px-4 py-3">
        <h3 className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">Attributes</h3>
        {log.attributes && Object.keys(log.attributes).length > 0 ? (
          <dl className="mt-2 grid gap-2 sm:grid-cols-2">
            {Object.entries(log.attributes).map(([key, value]) => <Detail key={key} label={key} value={value} />)}
          </dl>
        ) : <p className="mt-2 text-xs text-dp-muted">No attributes collected.</p>}
      </div>
    </section>
  );
}

function Detail({ label, value, copy = false }: { label: string; value: string; copy?: boolean }) {
  return (
    <div className="min-w-0 rounded border border-dp-subtle bg-dp-inset/40 px-2.5 py-2">
      <dt className="font-mono text-[9px] uppercase tracking-wide text-dp-muted">{label}</dt>
      <dd className="mt-1 flex items-start gap-1.5 break-all font-mono text-[11px] text-dp-secondary">
        <span className="min-w-0">{value || "not recorded"}</span>
        {copy && value && <Copy className="mt-0.5 h-3 w-3 shrink-0" aria-hidden="true" />}
      </dd>
    </div>
  );
}

function Severity({ value }: { value: string }) {
  const error = ["ERROR", "FATAL"].includes(value.toUpperCase());
  const warn = value.toUpperCase() === "WARN";
  return <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${error ? "border-dp-err-border bg-dp-err-bg text-dp-err-ink" : warn ? "border-dp-warn-border bg-dp-warn-bg text-dp-warn-ink" : "border-dp-subtle bg-dp-inset text-dp-muted"}`}>{value || "UNSPECIFIED"}</span>;
}

function StatePanel({ title, description, action, onAction, tone = "default" }: { title: string; description: string; action: string; onAction: () => void; tone?: "default" | "error" }) {
  return (
    <div role={tone === "error" ? "alert" : "status"} className="px-6 py-14 text-center">
      <Search className={`mx-auto h-7 w-7 ${tone === "error" ? "text-dp-err-ink" : "text-dp-muted"}`} />
      <h3 className="mt-3 text-sm font-semibold text-dp-heading">{title}</h3>
      <p className="mx-auto mt-1 max-w-md text-xs leading-relaxed text-dp-secondary">{description}</p>
      <button type="button" className={`${secondaryButton} mt-4`} onClick={onAction}>{action}</button>
    </div>
  );
}

function singleLine(value: string) {
  return value.replace(/\s+/g, " ");
}

function prettyBody(value: string) {
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch {
    return value;
  }
}

function formatLogTime(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return value;
  return `${date.toLocaleTimeString("en-GB", { timeZone: "UTC", hour12: false })}.${String(date.getUTCMilliseconds()).padStart(3, "0")}Z`;
}

async function copyText(value: string) {
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(value);
    return;
  }
  const input = document.createElement("textarea");
  input.value = value;
  input.style.position = "fixed";
  input.style.opacity = "0";
  document.body.appendChild(input);
  input.select();
  document.execCommand("copy");
  input.remove();
}
