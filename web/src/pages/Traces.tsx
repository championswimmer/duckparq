import { useEffect, useRef, useState, type FormEvent } from "react";
import {
  ArrowLeft,
  Check,
  Copy,
  ExternalLink,
  GitBranch,
  RefreshCw,
  Search,
  Share2,
} from "lucide-react";
import {
  type TraceDetailResponse,
  type TraceLocation,
  type TraceRange,
  type TraceSearchResponse,
  type TraceSummary,
  fetchTraceDetail,
  fetchTraceSearch,
  hasTraceFilters,
  normalizeTraceID,
} from "../lib/traces";
import { TraceWaterfall } from "../components/TraceWaterfall";

const fieldClass = "dp-input";
const secondaryButton = "dp-btn-secondary";

interface Props {
  location: TraceLocation;
  tagQuery: string;
  onLocationChange: (location: TraceLocation) => void;
  onClearFilters: () => void;
  onConnect: () => void;
  onOpenLogs: (traceID: string, spanID?: string) => void;
}

export function Traces({
  location,
  tagQuery,
  onLocationChange,
  onClearFilters,
  onConnect,
  onOpenLogs,
}: Props) {
  const [result, setResult] = useState<TraceSearchResponse | null>(null);
  const [error, setError] = useState("");
  const [detail, setDetail] = useState<TraceDetailResponse | null>(null);
  const [detailError, setDetailError] = useState<Error | null>(null);
  const [revision, setRevision] = useState(0);
  const [draft, setDraft] = useState(location);
  const [traceInput, setTraceInput] = useState(location.traceID);
  const [filterError, setFilterError] = useState("");
  const [idError, setIdError] = useState("");
  const [copied, setCopied] = useState("");
  const [openRequest, setOpenRequest] = useState<number | null>(null);
  const searchSeq = useRef(0);
  const detailSeq = useRef(0);
  const nextOpenRequest = useRef(0);
  // Read (not depended on) by the detail effect: a search reload must not
  // refetch the open trace, but its start_time narrows the detail lookup.
  const resultRef = useRef<TraceSearchResponse | null>(null);
  resultRef.current = result;

  useEffect(() => {
    setDraft(location);
    setTraceInput(location.traceID);
    setFilterError("");
    setIdError("");
  }, [
    location.range,
    location.service,
    location.operation,
    location.error,
    location.minElapsedMs,
    location.maxElapsedMs,
    location.cursor,
    location.traceID,
    location.spanID,
  ]);

  useEffect(() => {
    const controller = new AbortController();
    const sequence = ++searchSeq.current;
    setResult(null);
    setError("");
    void fetchTraceSearch(location, tagQuery, controller.signal)
      .then((response) => {
        if (!controller.signal.aborted && searchSeq.current === sequence) setResult(response);
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted && searchSeq.current === sequence) {
          setError(err.message || "Unable to load traces.");
        }
      });
    return () => controller.abort();
  }, [
    location.range,
    location.service,
    location.operation,
    location.error,
    location.minElapsedMs,
    location.maxElapsedMs,
    location.cursor,
    tagQuery,
    revision,
  ]);

  useEffect(() => {
    const traceID = normalizeTraceID(location.traceID);
    if (!traceID) {
      setDetail(null);
      setDetailError(null);
      return;
    }
    const controller = new AbortController();
    const sequence = ++detailSeq.current;
    setDetail(null);
    setDetailError(null);
    const startTime = resultRef.current?.traces.find((trace) => trace.trace_id === traceID)?.start_time;
    void fetchTraceDetail(traceID, controller.signal, startTime)
      .then((response) => {
        if (!controller.signal.aborted && detailSeq.current === sequence) setDetail(response);
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted && detailSeq.current === sequence) {
          setDetailError(err);
        }
      });
    return () => controller.abort();
  }, [location.traceID, revision]);

  function submitFilters(event: FormEvent) {
    event.preventDefault();
    const min = draft.minElapsedMs.trim();
    const max = draft.maxElapsedMs.trim();
    if (
      (min && (!Number.isFinite(Number(min)) || Number(min) < 0)) ||
      (max && (!Number.isFinite(Number(max)) || Number(max) < 0))
    ) {
      setFilterError("Duration filters must be non-negative numbers.");
      return;
    }
    if (min && max && Number(min) > Number(max)) {
      setFilterError("Minimum duration cannot exceed maximum duration.");
      return;
    }
    setFilterError("");
    onLocationChange({ ...draft, cursor: "", traceID: "" });
  }

  function openID(event: FormEvent) {
    event.preventDefault();
    const traceID = normalizeTraceID(traceInput);
    if (!traceID) {
      setIdError("Enter a 32-character hexadecimal trace ID (not all zeroes).");
      return;
    }
    setIdError("");
    setOpenRequest(++nextOpenRequest.current);
    onLocationChange({ ...location, traceID, spanID: "" });
  }

  function openTrace(trace: TraceSummary) {
    setOpenRequest(++nextOpenRequest.current);
    onLocationChange({ ...location, traceID: trace.trace_id, spanID: "" });
  }

  async function copy(value: string, key: string) {
    await copyText(value);
    setCopied(key);
    window.setTimeout(() => setCopied(""), 1600);
  }

  const filtered = hasTraceFilters(location, tagQuery);
  const selectedID = normalizeTraceID(location.traceID);

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="dp-eyebrow">
            Investigate · Traces
          </p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">
            Traces Explorer
          </h1>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            className={secondaryButton}
            onClick={() => setRevision((value) => value + 1)}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            Refresh
          </button>
          <button
            type="button"
            className={secondaryButton}
            onClick={() => void copy(window.location.href, "share")}
          >
            {copied === "share" ? <Check className="h-3.5 w-3.5" /> : <Share2 className="h-3.5 w-3.5" />}
            {copied === "share" ? "Link copied" : "Share"}
          </button>
        </div>
      </div>

      <div className="dp-toolbar">
        <form onSubmit={submitFilters} aria-label="Trace filters">
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-12">
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
              Time range
              <select
                className={fieldClass}
                value={draft.range}
                onChange={(event) =>
                  setDraft((current) => ({
                    ...current,
                    range: event.target.value as TraceRange,
                  }))
                }
              >
                <option value="15m">Last 15 min</option>
                <option value="1h">Last hour</option>
                <option value="6h">Last 6 hours</option>
                <option value="24h">Last 24 hours</option>
                <option value="7d">Last 7 days</option>
                <option value="30d">Last 30 days</option>
              </select>
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
              Service
              <input
                className={fieldClass}
                value={draft.service}
                onChange={(event) =>
                  setDraft((current) => ({ ...current, service: event.target.value }))
                }
                placeholder="payments"
              />
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-3">
              Operation
              <input
                className={fieldClass}
                value={draft.operation}
                onChange={(event) =>
                  setDraft((current) => ({ ...current, operation: event.target.value }))
                }
                placeholder="POST /checkout"
              />
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
              Errors
              <select
                className={fieldClass}
                value={draft.error}
                onChange={(event) =>
                  setDraft((current) => ({
                    ...current,
                    error: event.target.value as TraceLocation["error"],
                  }))
                }
              >
                <option value="">Any</option>
                <option value="true">Has errors</option>
                <option value="false">No errors</option>
              </select>
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-1">
              Min ms
              <input
                className={fieldClass}
                inputMode="decimal"
                value={draft.minElapsedMs}
                onChange={(event) =>
                  setDraft((current) => ({ ...current, minElapsedMs: event.target.value }))
                }
                placeholder="0"
              />
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-1">
              Max ms
              <input
                className={fieldClass}
                inputMode="decimal"
                value={draft.maxElapsedMs}
                onChange={(event) =>
                  setDraft((current) => ({ ...current, maxElapsedMs: event.target.value }))
                }
                placeholder="∞"
              />
            </label>
            <button
              type="submit"
              className="dp-btn-primary self-end py-2 lg:col-span-1"
            >
              <Search className="h-4 w-4" />
              <span className="sr-only">Apply filters</span>
            </button>
          </div>
          {filterError && <p role="alert" className="mt-2 text-xs text-dp-err-ink">{filterError}</p>}
        </form>

        <div className="mt-3 border-t border-dp-subtle pt-3">
          <form onSubmit={openID} className="flex flex-col gap-2 sm:flex-row sm:items-end">
            <label className="grid flex-1 gap-1 text-xs text-dp-secondary">
              Open an exact trace ID
              <input
                className={`${fieldClass} font-mono tabular-nums`}
                value={traceInput}
                onChange={(event) => setTraceInput(event.target.value)}
                placeholder="32 hexadecimal characters"
                autoCapitalize="none"
                autoComplete="off"
                spellCheck={false}
              />
            </label>
            <button type="submit" className={secondaryButton}>
              <ExternalLink className="h-3.5 w-3.5" />
              Open trace
            </button>
          </form>
          {idError && <p role="alert" className="mt-2 text-xs text-dp-err-ink">{idError}</p>}
        </div>
      </div>

      {selectedID && (
        <TraceWaterfall
          traceID={selectedID}
          spanID={location.spanID}
          detail={detail}
          error={detailError}
          wasInResults={Boolean(result?.traces.some((trace) => trace.trace_id === selectedID))}
          copiedKey={copied}
          onCopy={(value, key) => void copy(value, key)}
          onClose={() => onLocationChange({ ...location, traceID: "", spanID: "" })}
          onRetry={() => setRevision((value) => value + 1)}
          onOpenLogs={(spanID) => onOpenLogs(selectedID, spanID)}
          focusRequest={openRequest}
          onFocusComplete={() => setOpenRequest(null)}
        />
      )}

      <div className="min-w-0">
        <div className="dp-section-head">
          <div>
            <h2 className="text-sm font-semibold text-dp-heading">Trace results</h2>
            <p className="font-mono text-[10px] text-dp-muted">
              {location.cursor ? "Continuation page · " : ""}
              {result ? `${result.traces.length} traces` : "Loading"}
            </p>
          </div>
          {location.cursor && (
            <button
              type="button"
              className={secondaryButton}
              onClick={() => onLocationChange({ ...location, cursor: "" })}
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              First page
            </button>
          )}
        </div>

        {error ? (
          <StatePanel
            title="Traces could not be loaded"
            description={error}
            tone="error"
            action="Retry"
            onAction={() => setRevision((value) => value + 1)}
          />
        ) : !result ? (
          <div role="status" className="flex items-center justify-center gap-2 border-b border-dp-subtle px-6 py-16 text-sm text-dp-secondary">
            <RefreshCw className="h-4 w-4 animate-spin" />
            Loading traces…
          </div>
        ) : result.traces.length === 0 ? (
          filtered ? (
            <StatePanel
              title="No traces match these filters"
              description="Try a wider time range or remove service, operation, tag, error, and duration filters."
              action="Clear filters"
              onAction={onClearFilters}
            />
          ) : (
            <StatePanel
              title="No traces yet"
              description="Connect an OpenTelemetry or Datadog source, then send traffic to start exploring traces."
              action="Connect a source"
              onAction={onConnect}
            />
          )
        ) : (
          <TraceTable traces={result.traces} selectedID={selectedID ?? ""} copied={copied}
            onOpen={openTrace} onCopy={copy} />
        )}

        {result?.next_cursor && (
          <div className="flex justify-end border-b border-dp-subtle py-3">
            <button
              type="button"
              className={secondaryButton}
              onClick={() =>
                onLocationChange({ ...location, cursor: result.next_cursor ?? "", traceID: "" })
              }
            >
              Next page
            </button>
          </div>
        )}
      </div>
    </section>
  );
}

function TraceTable({
  traces,
  selectedID,
  copied,
  onOpen,
  onCopy,
}: {
  traces: TraceSummary[];
  selectedID: string;
  copied: string;
  onOpen: (trace: TraceSummary) => void;
  onCopy: (value: string, key: string) => void;
}) {
  return (
    <div className="overflow-x-auto border-b border-dp-subtle">
      <table className="w-full min-w-[980px] text-left text-sm">
        <thead className="border-b border-dp-subtle bg-dp-inset/40 font-mono text-[10px] uppercase tracking-wide text-dp-muted">
          <tr>
            <th className="px-4 py-2.5 font-medium">Trace</th>
            <th className="px-4 py-2.5 font-medium">Root / representative</th>
            <th className="px-4 py-2.5 font-medium">Service</th>
            <th className="px-4 py-2.5 font-medium">Operation</th>
            <th className="px-4 py-2.5 font-medium">Start</th>
            <th className="px-4 py-2.5 text-right font-medium">Elapsed</th>
            <th className="px-4 py-2.5 text-right font-medium">Spans</th>
            <th className="px-4 py-2.5 text-right font-medium">Errors</th>
          </tr>
        </thead>
        <tbody>
          {traces.map((trace) => {
            const rootLabel = rootConditionLabel(trace);
            const isSelected = selectedID === trace.trace_id;
            return (
              <tr
                key={trace.trace_id}
                aria-selected={isSelected}
                className={`border-b border-dp-subtle last:border-0 hover:bg-dp-elevated/60 ${
                  isSelected ? "bg-dp-mist-soft" : ""
                }`}
              >
                <td className="px-4 py-3">
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => onOpen(trace)}
                      aria-label={`Open trace ${trace.trace_id}`}
                      className="min-h-9 rounded px-1.5 font-mono text-[11px] tabular-nums text-dp-mist-ink underline decoration-dp-subtle underline-offset-4 transition hover:bg-dp-elevated hover:text-dp-primary hover:decoration-dp-strong focus-visible:bg-dp-elevated focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none"
                    >
                      {trace.trace_id}
                    </button>
                    <button
                      type="button"
                      onClick={() => onCopy(trace.trace_id, trace.trace_id)}
                      aria-label={`Copy trace ID ${trace.trace_id}`}
                      className="flex min-h-9 min-w-9 shrink-0 items-center justify-center rounded text-dp-muted transition hover:bg-dp-elevated hover:text-dp-primary focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none"
                    >
                      {copied === trace.trace_id ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                    </button>
                  </div>
                </td>
                <td className="px-4 py-3">
                  <button
                    type="button"
                    onClick={() => onOpen(trace)}
                    className="group flex items-center gap-2 rounded text-left focus:outline-none focus:ring-2 focus:ring-dp-focus-ring"
                    aria-label={`Open ${rootLabel} trace ${trace.trace_id}`}
                  >
                    <GitBranch className="h-3.5 w-3.5 text-dp-accent-ink" />
                    <span className="text-xs text-dp-secondary group-hover:text-dp-primary">
                      {rootLabel}
                    </span>
                  </button>
                </td>
                <td className="px-4 py-3 font-mono text-xs">{trace.root_service || "unknown"}</td>
                <td className="max-w-64 truncate px-4 py-3 font-mono text-xs text-dp-secondary">
                  {trace.root_operation || "unknown"}
                </td>
                <td className="whitespace-nowrap px-4 py-3 font-mono text-[11px] tabular-nums text-dp-secondary">
                  <time dateTime={trace.start_time}>{formatStart(trace.start_time)}</time>
                </td>
                <td className="px-4 py-3 text-right font-mono text-xs tabular-nums">
                  {formatElapsed(trace.elapsed_ms)}
                </td>
                <td className="px-4 py-3 text-right font-mono text-xs tabular-nums text-dp-secondary">
                  {trace.span_count}
                </td>
                <td className="px-4 py-3 text-right">
                  <span
                    className={`inline-flex min-w-7 justify-center rounded px-2 py-0.5 font-mono text-[10px] tabular-nums ${
                      trace.error_count
                        ? "border border-dp-err-border bg-dp-err-bg text-dp-err-ink"
                        : "border border-dp-subtle bg-dp-inset text-dp-muted"
                    }`}
                  >
                    {trace.error_count}
                  </span>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function StatePanel({
  title,
  description,
  action,
  onAction,
  tone = "default",
}: {
  title: string;
  description: string;
  action: string;
  onAction: () => void;
  tone?: "default" | "error";
}) {
  return (
    <div role={tone === "error" ? "alert" : "status"} className="border-b border-dp-subtle px-6 py-14 text-center">
      <Search className={`mx-auto h-7 w-7 ${tone === "error" ? "text-dp-err-ink" : "text-dp-muted"}`} />
      <h3 className="mt-3 text-sm font-semibold text-dp-heading">{title}</h3>
      <p className="mx-auto mt-1 max-w-md text-xs leading-relaxed text-dp-secondary">{description}</p>
      <button type="button" className="dp-btn-primary mt-4 px-3 py-1.5 text-xs" onClick={onAction}>
        {action}
      </button>
    </div>
  );
}

export function rootConditionLabel(trace: TraceSummary): string {
  if (trace.root_condition === "single") return "Root";
  if (trace.root_condition === "missing") return "Representative · no root";
  return "Representative · multiple roots";
}

function formatStart(value: string) {
  return new Date(value).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function formatElapsed(value: number) {
  if (value >= 1000) return `${(value / 1000).toFixed(value >= 10_000 ? 1 : 2)} s`;
  return `${Number.isInteger(value) ? value : value.toFixed(1)} ms`;
}

async function copyText(value: string) {
  if (navigator.clipboard) {
    await navigator.clipboard.writeText(value);
    return;
  }
  const input = document.createElement("textarea");
  input.value = value;
  input.setAttribute("readonly", "");
  input.className = "fixed -left-[9999px]";
  document.body.appendChild(input);
  input.select();
  const copied = document.execCommand("copy");
  input.remove();
  if (!copied) throw new Error("Clipboard access is unavailable.");
}
