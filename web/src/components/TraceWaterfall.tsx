import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { ArrowLeft, Check, Copy, TriangleAlert } from "lucide-react";
import { buildTraceWaterfall, type WaterfallRow } from "../lib/traceWaterfall";
import {
  TraceRequestError,
  type TraceDetailResponse,
  type TraceSpan,
} from "../lib/traces";

const secondaryButton = "dp-btn-secondary";

interface Props {
  traceID: string;
  spanID: string;
  detail: TraceDetailResponse | null;
  error: Error | null;
  wasInResults: boolean;
  copiedKey: string;
  onCopy: (value: string, key: string) => void;
  onClose: () => void;
  onRetry: () => void;
  onOpenLogs: (spanID?: string) => void;
  focusRequest: number | null;
  onFocusComplete: () => void;
}

export function TraceWaterfall({
  traceID,
  spanID,
  detail,
  error,
  wasInResults,
  copiedKey,
  onCopy,
  onClose,
  onRetry,
  onOpenLogs,
  focusRequest,
  onFocusComplete,
}: Props) {
  const waterfall = useMemo(
    () => buildTraceWaterfall(detail?.spans ?? []),
    [detail],
  );
  const [selectedKey, setSelectedKey] = useState("");
  const rowRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const handledFocusRequest = useRef<number | null>(null);

  useEffect(() => {
    setSelectedKey(
      waterfall.rows.find((row) => row.span.span_id === spanID)?.key ??
        waterfall.rows[0]?.key ??
        "",
    );
  }, [detail, waterfall.rows, spanID]);

  useEffect(() => {
    if (focusRequest === null || handledFocusRequest.current === focusRequest) return;
    handledFocusRequest.current = focusRequest;
    const heading = headingRef.current;
    if (!heading) return;

    heading.focus({ preventScroll: true });
    const bounds = heading.getBoundingClientRect();
    if (bounds.top < 96 || bounds.bottom > window.innerHeight - 16) {
      heading.scrollIntoView?.({ behavior: "smooth", block: "start" });
    }
    onFocusComplete();
  }, [focusRequest, onFocusComplete, traceID]);

  const selected =
    waterfall.rows.find((row) => row.key === selectedKey) ?? waterfall.rows[0];

  function moveSelection(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    let next = index;
    if (event.key === "ArrowDown") next = Math.min(waterfall.rows.length - 1, index + 1);
    else if (event.key === "ArrowUp") next = Math.max(0, index - 1);
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = waterfall.rows.length - 1;
    else return;
    event.preventDefault();
    setSelectedKey(waterfall.rows[next].key);
    rowRefs.current[next]?.focus();
  }

  return (
    <section
      aria-labelledby="selected-trace-title"
      className="dp-inspector"
    >
      <div className="flex flex-wrap items-start justify-between gap-3 border-b border-dp-subtle bg-dp-inset/50 px-4 py-3">
        <div className="min-w-0">
          <p className="font-mono text-[10px] uppercase tracking-[0.08em] text-dp-mist-ink">
            Selected trace
          </p>
          <div className="mt-1 flex items-center gap-2">
            <h2
              ref={headingRef}
              id="selected-trace-title"
              tabIndex={-1}
              className="scroll-mt-28 break-all rounded font-mono text-sm font-medium text-dp-heading focus:ring-2 focus:ring-dp-focus-ring focus:outline-none"
            >
              {traceID}
            </h2>
            <CopyButton
              label={`Copy selected trace ID ${traceID}`}
              value={traceID}
              copyKey={`trace:${traceID}`}
              copiedKey={copiedKey}
              onCopy={onCopy}
            />
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" onClick={onClose} className={secondaryButton}>
            <ArrowLeft className="h-3.5 w-3.5" />
            Back to list
          </button>
          <button type="button" onClick={() => onOpenLogs()} className={secondaryButton}>
            View trace logs
          </button>
        </div>
      </div>

      {error ? (
        <DetailError
          error={error}
          wasInResults={wasInResults}
          onRetry={onRetry}
        />
      ) : !detail ? (
        <p role="status" className="px-4 py-12 text-center text-sm text-dp-secondary">
          Loading trace details…
        </p>
      ) : (
        <>
          <div className="grid gap-3 border-b border-dp-subtle bg-dp-inset/30 px-4 py-3 sm:grid-cols-4 sm:gap-0 sm:divide-x sm:divide-dp-subtle">
            <SelectionStat label="Started" value={detail.summary.start_time} mono />
            <SelectionStat
              label="Elapsed"
              value={formatElapsed(detail.summary.elapsed_ms)}
              mono
            />
            <SelectionStat
              label="Spans"
              value={`${detail.count} / ${detail.summary.span_count}`}
              mono
            />
            <SelectionStat
              label="Errors"
              value={String(detail.summary.error_count)}
              mono
            />
          </div>

          {(detail.truncated || detail.count < detail.summary.span_count) && (
            <p
              role="status"
              className="flex items-start gap-2 border-b border-dp-warn-border bg-dp-warn-bg px-4 py-2.5 text-xs leading-relaxed text-dp-warn-ink"
            >
              <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>
                Partial trace: showing {detail.count} of {detail.summary.span_count} retained
                spans. Missing descendants may create a missing-parent hierarchy.
              </span>
            </p>
          )}
          {waterfall.issues.length > 0 && (
            <p className="border-b border-dp-warn-border bg-dp-warn-bg px-4 py-2 text-xs text-dp-warn-ink">
              Hierarchy recovery: {waterfall.issues.join(" · ")}. All available spans remain
              visible.
            </p>
          )}

          {waterfall.rows.length === 0 ? (
            <p className="px-4 py-12 text-center text-sm text-dp-secondary">
              No retained spans are available for this trace.
            </p>
          ) : (
            <div className="grid lg:grid-cols-[minmax(0,1fr)_20rem]">
              <div className="min-w-0 border-b border-dp-subtle lg:border-b-0 lg:border-r">
                <div className="flex justify-between border-b border-dp-subtle bg-dp-inset/40 px-3 py-2 font-mono text-[10px] text-dp-muted">
                  <span>0 ms</span>
                  <span>{formatAxis(waterfall.spanMs / 2)}</span>
                  <span>{formatAxis(waterfall.spanMs)}</span>
                </div>
                <div
                  role="listbox"
                  aria-label="Trace spans. Use Up and Down arrows to select a span."
                  className="divide-y divide-dp-subtle"
                >
                  {waterfall.rows.map((row, index) => (
                    <SpanRow
                      key={row.key}
                      ref={(node) => {
                        rowRefs.current[index] = node;
                      }}
                      row={row}
                      selected={row.key === selected?.key}
                      root={row.depth === 0}
                      onSelect={() => setSelectedKey(row.key)}
                      onKeyDown={(event) => moveSelection(event, index)}
                    />
                  ))}
                </div>
              </div>
              {selected && (
                <SpanInspector
                  span={selected.span}
                  row={selected}
                  copiedKey={copiedKey}
                  onCopy={onCopy}
                  onOpenLogs={() => onOpenLogs(selected.span.span_id)}
                />
              )}
            </div>
          )}
        </>
      )}
    </section>
  );
}

function SpanRow({
  row,
  selected,
  root,
  onSelect,
  onKeyDown,
  ref,
}: {
  row: WaterfallRow;
  selected: boolean;
  root: boolean;
  onSelect: () => void;
  onKeyDown: (event: KeyboardEvent<HTMLButtonElement>) => void;
  ref: (node: HTMLButtonElement | null) => void;
}) {
  const error = row.span.status_code?.toUpperCase() === "ERROR";
  const indent = Math.min(row.depth, 6) * 12;
  return (
    <button
      ref={ref}
      type="button"
      role="option"
      aria-selected={selected}
      aria-label={`${row.span.name}, ${row.span.service_name || "unknown service"}, ${exactDuration(row.span.duration_ms)}${error ? ", ERROR" : ""}`}
      onClick={onSelect}
      onKeyDown={onKeyDown}
      className={`grid w-full grid-cols-1 gap-1.5 px-3 py-2 text-left transition focus:outline-none focus:ring-2 focus:ring-inset focus:ring-dp-focus-ring sm:grid-cols-[minmax(11rem,0.7fr)_minmax(0,1fr)] sm:items-center ${
        selected ? "bg-dp-mist-soft" : "hover:bg-dp-elevated/60"
      }`}
    >
      <div className="min-w-0" style={{ paddingLeft: `${indent}px` }}>
        <div className="flex min-w-0 items-center gap-1.5">
          {row.issues.length > 0 && (
            <TriangleAlert
              className="h-3 w-3 shrink-0 text-dp-warn-ink"
              aria-label={row.issues.join(", ")}
            />
          )}
          <span className="truncate text-xs font-medium text-dp-primary">{row.span.name || "unnamed span"}</span>
          {error && (
            <span className="shrink-0 rounded border border-dp-err-border bg-dp-err-bg px-1 font-mono text-[9px] text-dp-err-ink">
              ERROR
            </span>
          )}
        </div>
        <div className="mt-0.5 flex items-center gap-2 font-mono text-[10px] tabular-nums text-dp-muted">
          <span className="truncate">{row.span.service_name || "unknown"}</span>
          <span className="shrink-0">{exactDuration(row.span.duration_ms)}</span>
        </div>
      </div>
      <div
        className="relative h-5 overflow-hidden rounded-sm bg-dp-inset"
        aria-label={`Starts ${formatAxis(row.offsetMs)} after trace start; duration ${exactDuration(row.span.duration_ms)}`}
      >
        <div className="absolute inset-y-0 left-1/2 border-l border-dp-subtle" />
        <div
          className={`absolute inset-y-1 rounded-sm ${
            error ? "bg-dp-err" : root ? "bg-dp-accent" : "bg-dp-mist-ink"
          }`}
          style={{
            left: `${row.leftPercent}%`,
            width: `max(3px, ${row.widthPercent}%)`,
          }}
        />
      </div>
    </button>
  );
}

function SpanInspector({
  span,
  row,
  copiedKey,
  onCopy,
  onOpenLogs,
}: {
  span: TraceSpan;
  row: WaterfallRow;
  copiedKey: string;
  onCopy: (value: string, key: string) => void;
  onOpenLogs: () => void;
}) {
  const status = span.status_code || "UNSET";
  const error = status.toUpperCase() === "ERROR";
  return (
    <aside aria-label={`Span inspector: ${span.name}`} className="min-w-0 bg-dp-inset/25 p-4">
      <p className="font-mono text-[10px] uppercase tracking-wide text-dp-mist-ink">Span inspector</p>
      <h3 className="mt-1 break-words text-sm font-semibold text-dp-heading">{span.name || "unnamed span"}</h3>
      <button type="button" className={`${secondaryButton} mt-3`} onClick={onOpenLogs}>
        View span logs
      </button>
      <div className="mt-1 flex flex-wrap items-center gap-1.5">
        <span className="font-mono text-[10px] text-dp-secondary">{span.service_name || "unknown"}</span>
        <span
          className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${
            error
              ? "border-dp-err-border bg-dp-err-bg text-dp-err-ink"
              : "border-dp-subtle bg-dp-inset text-dp-muted"
          }`}
        >
          {status}
        </span>
      </div>

      <dl className="mt-4 space-y-3">
        <CopyField
          label="Span ID"
          value={span.span_id}
          copiedKey={copiedKey}
          copyKey={`span:${span.span_id}:${row.sourceIndex}`}
          onCopy={onCopy}
        />
        <CopyField
          label="Parent span ID"
          value={span.parent_span_id || "none"}
          copied={Boolean(span.parent_span_id)}
          copiedKey={copiedKey}
          copyKey={`parent:${span.parent_span_id}:${row.sourceIndex}`}
          onCopy={onCopy}
        />
        <ValueField label="Trace ID" value={span.trace_id} mono />
        <ValueField label="Start (exact)" value={span.start_time} mono />
        <ValueField label="End (exact)" value={span.end_time} mono />
        <ValueField label="Duration" value={exactDuration(span.duration_ms)} mono />
        <ValueField label="Start offset" value={formatAxis(row.offsetMs)} mono />
        <ValueField label="Status" value={status} mono />
        {span.status_message && <ValueField label="Status message" value={span.status_message} />}
        {span.kind && <ValueField label="Kind" value={span.kind} />}
        {span.trace_state && <ValueField label="Trace state" value={span.trace_state} mono />}
        {(span.scope_name || span.scope_version) && (
          <ValueField
            label="Instrumentation scope"
            value={`${span.scope_name || "unknown"}${span.scope_version ? ` @ ${span.scope_version}` : ""}`}
            mono
          />
        )}
      </dl>

      {row.issues.length > 0 && (
        <p className="mt-4 rounded border border-dp-warn-border bg-dp-warn-bg px-2.5 py-2 text-xs text-dp-warn-ink">
          {row.issues.join("; ")}.
        </p>
      )}
      <MapSection title="Attributes" values={span.attributes} />
      <EventSection events={span.events} />
      <LinkSection links={span.links} copiedKey={copiedKey} onCopy={onCopy} />
    </aside>
  );
}

function ValueField({ label, value, mono = false }: { label: string; value: string; mono?: boolean }) {
  return (
    <div>
      <dt className="font-mono text-[9px] uppercase tracking-wide text-dp-muted">{label}</dt>
      <dd className={`mt-1 break-words text-xs leading-relaxed text-dp-primary ${mono ? "font-mono tabular-nums" : ""}`}>
        {value}
      </dd>
    </div>
  );
}

function CopyField({
  label,
  value,
  copied = true,
  copiedKey,
  copyKey,
  onCopy,
}: {
  label: string;
  value: string;
  copied?: boolean;
  copiedKey: string;
  copyKey: string;
  onCopy: (value: string, key: string) => void;
}) {
  return (
    <div>
      <dt className="font-mono text-[9px] uppercase tracking-wide text-dp-muted">{label}</dt>
      <dd className="mt-1 flex items-start gap-1.5">
        <code className="min-w-0 flex-1 break-all font-mono text-[11px] text-dp-primary">{value}</code>
        {copied && (
          <CopyButton
            label={`Copy ${label.toLowerCase()} ${value}`}
            value={value}
            copyKey={copyKey}
            copiedKey={copiedKey}
            onCopy={onCopy}
          />
        )}
      </dd>
    </div>
  );
}

function CopyButton({
  label,
  value,
  copyKey,
  copiedKey,
  onCopy,
}: {
  label: string;
  value: string;
  copyKey: string;
  copiedKey: string;
  onCopy: (value: string, key: string) => void;
}) {
  const copied = copiedKey === copyKey;
  return (
    <button
      type="button"
      onClick={() => onCopy(value, copyKey)}
      aria-label={label}
      className="shrink-0 rounded p-1 text-dp-secondary hover:bg-dp-elevated hover:text-dp-primary"
    >
      {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
    </button>
  );
}

function MapSection({ title, values }: { title: string; values?: Record<string, string> }) {
  const entries = Object.entries(values ?? {}).sort(([a], [b]) => a.localeCompare(b));
  if (!entries.length) return null;
  return (
    <section className="mt-5 border-t border-dp-subtle pt-3">
      <h4 className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">{title}</h4>
      <dl className="mt-2 space-y-1.5">
        {entries.map(([key, value]) => (
          <div key={key} className="grid grid-cols-[minmax(0,0.8fr)_minmax(0,1fr)] gap-2 text-[11px]">
            <dt className="break-words font-mono text-dp-secondary">{key}</dt>
            <dd className="break-words font-mono text-dp-primary">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

function EventSection({ events }: { events?: TraceSpan["events"] }) {
  if (!events?.length) return null;
  return (
    <section className="mt-5 border-t border-dp-subtle pt-3">
      <h4 className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">Events</h4>
      <ol className="mt-2 space-y-3">
        {events.map((event, index) => (
          <li key={`${event.timestamp}:${event.name}:${index}`} className="border-l border-dp-strong pl-2.5">
            <p className="text-xs font-medium text-dp-primary">{event.name}</p>
            <time dateTime={event.timestamp} className="mt-1 block break-all font-mono text-[10px] tabular-nums text-dp-muted">
              {event.timestamp}
            </time>
            <MapSection title="Event attributes" values={event.attributes} />
          </li>
        ))}
      </ol>
    </section>
  );
}

function LinkSection({
  links,
  copiedKey,
  onCopy,
}: {
  links?: TraceSpan["links"];
  copiedKey: string;
  onCopy: (value: string, key: string) => void;
}) {
  if (!links?.length) return null;
  return (
    <section className="mt-5 border-t border-dp-subtle pt-3">
      <h4 className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">Links</h4>
      <ol className="mt-2 space-y-3">
        {links.map((link, index) => (
          <li key={`${link.trace_id}:${link.span_id}:${index}`} className="border-t border-dp-subtle pt-2.5 first:border-t-0 first:pt-0">
            <CopyField
              label="Linked trace ID"
              value={link.trace_id}
              copiedKey={copiedKey}
              copyKey={`link-trace:${index}`}
              onCopy={onCopy}
            />
            <div className="mt-2">
              <CopyField
                label="Linked span ID"
                value={link.span_id}
                copiedKey={copiedKey}
                copyKey={`link-span:${index}`}
                onCopy={onCopy}
              />
            </div>
            {link.trace_state && <p className="mt-2 break-all font-mono text-[10px] text-dp-secondary">{link.trace_state}</p>}
            <MapSection title="Link attributes" values={link.attributes} />
          </li>
        ))}
      </ol>
    </section>
  );
}

function SelectionStat({ label, value, mono = false }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="min-w-0 sm:px-4 sm:first:pl-0 sm:last:pr-0">
      <p className="font-mono text-[10px] uppercase tracking-wide text-dp-muted">{label}</p>
      <p className={`mt-1 break-all text-xs text-dp-primary ${mono ? "font-mono tabular-nums" : ""}`}>{value}</p>
    </div>
  );
}

function DetailError({
  error,
  wasInResults,
  onRetry,
}: {
  error: Error;
  wasInResults: boolean;
  onRetry: () => void;
}) {
  const notFound = error instanceof TraceRequestError && error.status === 404;
  const title = notFound
    ? wasInResults
      ? "Trace expired"
      : "Unknown trace"
    : "Trace details could not be loaded";
  const description = notFound
    ? wasInResults
      ? "This trace was listed, but it is no longer retained."
      : "No retained trace matches this exact ID."
    : error.message;
  return (
    <div role="alert" className="px-6 py-12 text-center">
      <h3 className="text-sm font-semibold text-dp-heading">{title}</h3>
      <p className="mx-auto mt-1 max-w-md text-xs leading-relaxed text-dp-secondary">{description}</p>
      <button
        type="button"
        onClick={onRetry}
        className="dp-btn-primary mt-4 px-3 py-1.5 text-xs"
      >
        Retry
      </button>
    </div>
  );
}

function exactDuration(value: number) {
  return `${Number.isFinite(value) ? value : "invalid"} ms`;
}

function formatElapsed(value: number) {
  if (value >= 1000) return `${(value / 1000).toFixed(value >= 10_000 ? 1 : 2)} s`;
  return `${Number.isInteger(value) ? value : value.toFixed(1)} ms`;
}

function formatAxis(value: number) {
  if (value >= 1000) return `${(value / 1000).toFixed(value >= 10_000 ? 1 : 2)} s`;
  return `${Number.isInteger(value) ? value : value.toFixed(2)} ms`;
}
