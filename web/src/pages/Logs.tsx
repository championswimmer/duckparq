import { useDurationSetting } from "../lib/settings";
import { useEffect, useId, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import {
  ArrowLeft,
  Check,
  ChevronDown,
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
  SEVERITY_LEVELS,
  fetchLogSearch,
  hasLogFilters,
  normalizeSeverities,
  summarizeSeverities,
  logLocationError,
  logTimeRange,
  withLogTimeRange,
  writeLogLocation,
  type LogLocation,
  type LogRecord,
  type LogSearchResponse,
} from "../lib/logs";
import { setAppRoute } from "../lib/navigation";
import type { TimeRangeValue } from "../lib/timeRange";
import { TimeRangePicker } from "../components/TimeRangePicker";

const fieldClass = "dp-input";
const secondaryButton = "dp-btn-secondary";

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
    // Keyed by value so an equal set from a new array does not refetch.
    location.severities.join(","),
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

  const followMs = useDurationSetting("logs_follow_interval", 5_000);
  useEffect(() => {
    if (!following || location.cursor) return;
    const timer = window.setInterval(() => {
      if (!busy.current) setRevision((value) => value + 1);
    }, Math.max(followMs, 1_000));
    return () => window.clearInterval(timer);
  }, [following, location.cursor, followMs]);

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

  function changeTimeRange(value: TimeRangeValue) {
    // Commit with the current filter drafts and start again from page one.
    const next = { ...withLogTimeRange(draft, value), cursor: "" };
    const message = logLocationError(next);
    if (message) {
      setFilterError(message);
      return;
    }
    setFilterError("");
    if (sameLocation(next, location)) {
      setRevision((current) => current + 1);
      return;
    }
    onLocationChange(next);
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
          <p className="dp-eyebrow">
            Investigate · Logs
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

      <div className="dp-toolbar">
        <div className="mb-3 border-b border-dp-subtle pb-3">
          <TimeRangePicker
            value={logTimeRange(location)}
            effectiveStart={result?.start || undefined}
            effectiveEnd={result?.end || undefined}
            onChange={changeTimeRange}
          />
        </div>
        <form onSubmit={submit} aria-label="Log filters">
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-12">
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-4">
              Message contains
              <input className={fieldClass} value={draft.q} onChange={(event) => setDraft((current) => ({ ...current, q: event.target.value }))} placeholder="payment failed" />
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
              Service
              <input className={fieldClass} value={draft.service} onChange={(event) => setDraft((current) => ({ ...current, service: event.target.value }))} placeholder="checkout" />
            </label>
            <SeverityPicker
              value={draft.severities}
              onChange={(severities) => setDraft((current) => ({ ...current, severities }))}
            />
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-3">
              Event name
              <input className={fieldClass} value={draft.eventName} onChange={(event) => setDraft((current) => ({ ...current, eventName: event.target.value }))} placeholder="exception" />
            </label>
            <button type="submit" className="dp-btn-primary self-end py-2 lg:col-span-1">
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
        </form>
        {filterError && <p role="alert" className="mt-2 text-xs text-dp-err-ink">{filterError}</p>}
      </div>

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

      <div className="min-w-0">
        <div className="dp-section-head">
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
          <div role="status" className="flex items-center justify-center gap-2 border-b border-dp-subtle px-6 py-16 text-sm text-dp-secondary">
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
          <div className="flex justify-end border-b border-dp-subtle py-3">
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

/**
 * Multi-select severity filter: a compact checkbox menu that stays open while
 * levels are toggled. An empty selection means Any (no restriction).
 */
function SeverityPicker({ value, onChange }: { value: string[]; onChange: (severities: string[]) => void }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const items = useRef<Array<HTMLButtonElement | null>>([]);
  const selected = normalizeSeverities(value);
  // Custom levels from a shared link stay listed (even once unchecked) so they
  // can be toggled back and focus does not jump while the menu is open.
  const customLevels = useRef(new Set<string>());
  for (const level of selected) customLevels.current.add(level);
  const levels = normalizeSeverities([...SEVERITY_LEVELS, ...customLevels.current]);
  const options = ["", ...levels];

  useEffect(() => {
    if (!open) return;
    function onPointerDown(event: PointerEvent) {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    }
    document.addEventListener("pointerdown", onPointerDown);
    return () => document.removeEventListener("pointerdown", onPointerDown);
  }, [open]);

  function focusItem(index: number) {
    items.current[(index + options.length) % options.length]?.focus();
  }

  function openMenu(index = 0) {
    setOpen(true);
    window.requestAnimationFrame(() => focusItem(index));
  }

  function close() {
    setOpen(false);
    trigger.current?.focus();
  }

  function toggle(level: string) {
    if (!level) {
      onChange([]);
      return;
    }
    onChange(selected.includes(level) ? selected.filter((item) => item !== level) : normalizeSeverities([...selected, level]));
  }

  function onTriggerKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      openMenu(event.key === "ArrowDown" ? 0 : options.length - 1);
    }
  }

  function onMenuKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    const index = items.current.findIndex((item) => item === document.activeElement);
    switch (event.key) {
      case "Escape":
        event.preventDefault();
        event.stopPropagation();
        close();
        break;
      case "Tab":
        setOpen(false);
        break;
      case "ArrowDown":
        event.preventDefault();
        focusItem(index + 1);
        break;
      case "ArrowUp":
        event.preventDefault();
        focusItem(index - 1);
        break;
      case "Home":
        event.preventDefault();
        focusItem(0);
        break;
      case "End":
        event.preventDefault();
        focusItem(options.length - 1);
        break;
    }
  }

  return (
    <div ref={root} className="relative grid gap-1 text-xs text-dp-secondary lg:col-span-2">
      <span id={`${id}-label`}>Severity</span>
      <button
        ref={trigger}
        type="button"
        id={`${id}-trigger`}
        className={`${fieldClass} flex items-center justify-between gap-2 text-left`}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={`${id}-menu`}
        aria-labelledby={`${id}-label ${id}-trigger`}
        onClick={() => (open ? setOpen(false) : openMenu())}
        onKeyDown={onTriggerKeyDown}
      >
        <span className="truncate">{summarizeSeverities(selected)}</span>
        <ChevronDown className={`h-3.5 w-3.5 shrink-0 text-dp-muted transition-transform ${open ? "rotate-180" : ""}`} aria-hidden="true" />
      </button>
      {open && (
        <div
          id={`${id}-menu`}
          role="menu"
          aria-label="Severity levels"
          onKeyDown={onMenuKeyDown}
          className="absolute left-0 top-full z-30 mt-1 w-full min-w-40 rounded border border-dp-default bg-dp-surface py-1 shadow-dp-card"
        >
          {options.map((level, index) => {
            const checked = level ? selected.includes(level) : selected.length === 0;
            return (
              <button
                key={level || "any"}
                ref={(element) => { items.current[index] = element; }}
                type="button"
                role="menuitemcheckbox"
                aria-checked={checked}
                tabIndex={-1}
                onClick={() => toggle(level)}
                className={`flex w-full items-center gap-2 px-3 py-1.5 text-left font-mono text-[11px] text-dp-primary hover:bg-dp-elevated focus:bg-dp-elevated focus:outline-none ${level ? "" : "border-b border-dp-subtle pb-2"}`}
              >
                <span
                  aria-hidden="true"
                  className={`flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-sm border ${checked ? "border-dp-focus-ring bg-dp-mist-soft text-dp-mist-ink" : "border-dp-default"}`}
                >
                  {checked && <Check className="h-3 w-3" />}
                </span>
                {level || "Any"}
              </button>
            );
          })}
        </div>
      )}
    </div>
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
    <div className="overflow-x-auto border-b border-dp-subtle">
      <table className="w-full min-w-[820px] text-left text-sm">
        <thead className="border-b border-dp-subtle bg-dp-inset/40 font-mono text-[10px] uppercase tracking-wide text-dp-muted">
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
    <section aria-label="Log inspector" className="dp-inspector">
      <div className="flex items-start justify-between gap-3 border-b border-dp-subtle bg-dp-inset/50 px-4 py-3">
        <div>
          <p className="font-mono text-[10px] uppercase tracking-wide text-dp-mist-ink">Selected log</p>
          <h2 className="mt-1 text-sm font-semibold text-dp-heading">{log.service_name} · {log.event_name || "log event"}</h2>
        </div>
        <button type="button" className={secondaryButton} onClick={onClose}><X className="h-3.5 w-3.5" />Close</button>
      </div>
      <div className="grid gap-5 p-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div>
          <h3 className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">Full body</h3>
          <pre className="mt-2 max-h-[32rem] overflow-auto whitespace-pre-wrap break-words rounded border border-dp-subtle bg-dp-inset p-3 font-mono text-xs leading-relaxed text-dp-primary">{prettyBody(log.body)}</pre>
        </div>
        <dl className="space-y-2.5 text-xs">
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
          <dl className="mt-2 grid gap-x-6 gap-y-2.5 sm:grid-cols-2">
            {Object.entries(log.attributes).map(([key, value]) => <Detail key={key} label={key} value={value} />)}
          </dl>
        ) : <p className="mt-2 text-xs text-dp-muted">No attributes collected.</p>}
      </div>
    </section>
  );
}

function Detail({ label, value, copy = false }: { label: string; value: string; copy?: boolean }) {
  return (
    <div className="min-w-0 border-b border-dp-subtle pb-2">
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
    <div role={tone === "error" ? "alert" : "status"} className="border-b border-dp-subtle px-6 py-14 text-center">
      <Search className={`mx-auto h-7 w-7 ${tone === "error" ? "text-dp-err-ink" : "text-dp-muted"}`} />
      <h3 className="mt-3 text-sm font-semibold text-dp-heading">{title}</h3>
      <p className="mx-auto mt-1 max-w-md text-xs leading-relaxed text-dp-secondary">{description}</p>
      <button type="button" className={`${secondaryButton} mt-4`} onClick={onAction}>{action}</button>
    </div>
  );
}

function sameLocation(a: LogLocation, b: LogLocation) {
  return (Object.keys(a) as Array<keyof LogLocation>).every((key) => a[key] === b[key]);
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
