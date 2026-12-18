import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { BookOpen, CheckCircle2, Sparkles } from "lucide-react";
import type { WidgetKind } from "../lib/dashboards";
import type { MetricMetadata } from "../lib/metrics";
import {
  applyQueryCompletion,
  applyResolvedMetricToParsed,
  formatWidgetQuery,
  getQueryCompletions,
  needsMetricQualifiers,
  parseWidgetQuery,
  resolveStructuredMetric,
  tokenizeWidgetQuery,
  type CompletionItem,
  type QueryTokenKind,
} from "../lib/queryLang";

interface Props {
  value: string;
  onChange: (value: string) => void;
  onSubmit?: () => void;
  onCursorChange?: (cursor: number) => void;
  discoveredMetrics: MetricMetadata[];
  names: string[];
  attributes: string[];
  axes: Record<string, string[]>;
  widgetKind: WidgetKind;
  loading?: boolean;
  autoFocus?: boolean;
  disabled?: boolean;
}

const TOKEN_CLASSES: Record<QueryTokenKind, string> = {
  signal: "font-medium text-dp-mist-ink",
  metric: "text-dp-heading",
  brace: "text-dp-muted",
  pipe: "text-dp-muted",
  operator: "text-dp-muted",
  tagAxis: "text-dp-mist-ink",
  qualifier: "text-dp-accent-ink",
  attribute: "text-dp-primary",
  value: "text-dp-ok-ink",
  verb: "font-semibold text-dp-accent-ink",
  keyword: "font-medium text-dp-mist-ink",
  error: "text-dp-err-ink underline decoration-wavy",
};

const EXAMPLES = [
  "http.requests{tag:env=prod} | rate by tag:region",
  'http.requests{type=cumulative_counter, unit="request", tag:env=prod} | throughput by service',
  'http.server.duration{type=histogram, temporality=DELTA, unit="ms"} | histogram_p95 by http.route',
  'spans "POST /checkout"{tag:env=prod} | p95 by service',
  "logs timeout{tag:env=prod} | count by service",
];

export function QueryCodeEditor({
  value,
  onChange,
  onSubmit,
  onCursorChange,
  discoveredMetrics,
  names,
  attributes,
  axes,
  widgetKind,
  loading = false,
  autoFocus = false,
  disabled = false,
}: Props) {
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const listboxRef = useRef<HTMLUListElement | null>(null);
  const [cursor, setCursor] = useState(value.length);
  const [focused, setFocused] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [showExamples, setShowExamples] = useState(false);

  function updateCursor(nextCursor: number) {
    setCursor(nextCursor);
    onCursorChange?.(nextCursor);
  }

  useEffect(() => {
    if (!autoFocus || disabled) return;
    const el = textareaRef.current;
    if (!el) return;
    el.focus();
    const pos = el.value.length;
    el.setSelectionRange(pos, pos);
    updateCursor(pos);
  }, [autoFocus, disabled]);

  const parsed = useMemo(() => parseWidgetQuery(value), [value]);
  const resolution = useMemo(
    () => (parsed.ok ? resolveStructuredMetric(parsed.value, discoveredMetrics) : null),
    [parsed, discoveredMetrics],
  );

  const completion = useMemo(
    () =>
      getQueryCompletions(value, cursor, {
        discoveredMetrics,
        names,
        attributes,
        axes,
        widgetKind,
      }),
    [value, cursor, discoveredMetrics, names, attributes, axes, widgetKind],
  );

  const showPopover =
    focused && menuOpen && !disabled && (completion.items.length > 0 || loading);
  const clampedIndex = Math.min(activeIndex, Math.max(0, completion.items.length - 1));

  useEffect(() => {
    if (!showPopover) return;
    const selected = listboxRef.current?.querySelector('[aria-selected="true"]');
    if (selected && typeof selected.scrollIntoView === "function") {
      selected.scrollIntoView({ block: "nearest" });
    }
  }, [showPopover, clampedIndex]);

  const highlighted = useMemo(() => {
    const tokens = tokenizeWidgetQuery(value);
    const nodes: ReactNode[] = [];
    let pos = 0;
    tokens.forEach((tok, idx) => {
      if (tok.start > pos) {
        nodes.push(
          <span key={`g-${idx}`} className="text-dp-primary">
            {value.slice(pos, tok.start)}
          </span>,
        );
      }
      nodes.push(
        <span key={`t-${idx}`} className={TOKEN_CLASSES[tok.kind]}>
          {value.slice(tok.start, tok.end)}
        </span>,
      );
      pos = tok.end;
    });
    if (pos < value.length) {
      nodes.push(
        <span key="tail" className="text-dp-primary">
          {value.slice(pos)}
        </span>,
      );
    }
    if (value.endsWith("\n") || value.length === 0) {
      nodes.push("\n");
    }
    return nodes;
  }, [value]);

  function selectCompletion(item: CompletionItem) {
    const applied = applyQueryCompletion(
      value,
      completion.replaceStart,
      completion.replaceEnd,
      item,
      completion.matchedMetric,
    );
    onChange(applied.text);
    updateCursor(applied.cursor);
    setActiveIndex(0);
    setMenuOpen(
      item.insertText.endsWith("=") ||
        item.insertText.endsWith(" ") ||
        item.insertText.endsWith("{"),
    );
    requestAnimationFrame(() => {
      const el = textareaRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(applied.cursor, applied.cursor);
      }
    });
  }

  function handleKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
      event.preventDefault();
      setMenuOpen(false);
      onSubmit?.();
      return;
    }
    if ((event.ctrlKey || event.metaKey) && event.key === " ") {
      event.preventDefault();
      setMenuOpen(true);
      setActiveIndex(0);
      return;
    }
    if (!showPopover || completion.items.length === 0) return;
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((i) => (i + 1) % completion.items.length);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex((i) => (i - 1 + completion.items.length) % completion.items.length);
    } else if (event.key === "Tab" || event.key === "Enter") {
      event.preventDefault();
      selectCompletion(completion.items[clampedIndex]);
    } else if (event.key === "Escape") {
      event.preventDefault();
      setMenuOpen(false);
    }
  }

  function applyMetricQualifiers(metric: MetricMetadata) {
    if (!parsed.ok) return;
    const enriched = applyResolvedMetricToParsed(parsed.value, metric);
    const formatted = formatWidgetQuery(enriched);
    onChange(formatted);
    updateCursor(formatted.length);
    setMenuOpen(false);
  }

  return (
    <div className="space-y-2">
      <div className="relative">
        <div className="dp-inspector bg-dp-inset">
          <div className="relative min-h-24">
            <pre
              aria-hidden="true"
              className="pointer-events-none absolute inset-0 m-0 overflow-hidden px-3 py-2.5 font-mono text-sm leading-6 whitespace-pre-wrap break-words"
            >
              {highlighted}
            </pre>
            <textarea
              ref={textareaRef}
              aria-label="Widget query"
              value={value}
              disabled={disabled}
              spellCheck={false}
              rows={3}
              placeholder='http.requests{tag:env=prod} | throughput by tag:region'
              className="relative z-10 min-h-24 w-full resize-none bg-transparent px-3 py-2.5 font-mono text-sm leading-6 text-transparent caret-dp-primary placeholder:text-dp-muted focus:outline-none"
              onFocus={(event) => {
                setFocused(true);
                setMenuOpen(true);
                updateCursor(event.currentTarget.selectionStart ?? value.length);
              }}
              onBlur={() => {
                setFocused(false);
                setMenuOpen(false);
              }}
              onClick={(event) => updateCursor(event.currentTarget.selectionStart ?? value.length)}
              onSelect={(event) => updateCursor(event.currentTarget.selectionStart ?? value.length)}
              onKeyUp={(event) => {
                if (
                  event.key !== "ArrowDown" &&
                  event.key !== "ArrowUp" &&
                  event.key !== "Escape"
                ) {
                  updateCursor(event.currentTarget.selectionStart ?? value.length);
                }
              }}
              onChange={(event) => {
                onChange(event.target.value);
                updateCursor(event.target.selectionStart ?? event.target.value.length);
                setMenuOpen(true);
                setActiveIndex(0);
              }}
              onKeyDown={handleKeyDown}
            />
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-dp-subtle bg-dp-surface px-3 py-1.5 text-xs">
            <div className="min-w-0 flex-1">
              {!value.trim() ? (
                <span className="text-dp-muted">
                  Type a metric name, filter inside {"{...}"}, or pipe to an aggregation.
                </span>
              ) : !parsed.ok ? (
                <span role="status" className="text-dp-err-ink">
                  {parsed.error.message}
                </span>
              ) : resolution?.status === "resolved" ? (
                <span className="inline-flex flex-wrap items-center gap-2 text-dp-secondary">
                  <Sparkles className="h-3.5 w-3.5 shrink-0 text-dp-accent-ink" />
                  <span>
                    Auto-resolved:{" "}
                    <span className="font-mono text-dp-primary">
                      {resolution.metric.kind}
                      {resolution.metric.unit ? ` · ${resolution.metric.unit}` : " · unitless"}
                    </span>
                  </span>
                  <button
                    type="button"
                    onClick={() => applyMetricQualifiers(resolution.metric)}
                    className="font-mono text-[11px] font-medium text-dp-accent-ink underline"
                  >
                    Insert qualifiers
                  </button>
                </span>
              ) : resolution?.status === "ambiguous" ? (
                <div className="flex flex-wrap items-center gap-1.5 text-dp-warn-ink">
                  <span>Multiple shapes match — choose one:</span>
                  {resolution.candidates.map((candidate, index) => (
                    <button
                      key={`${candidate.kind}-${candidate.unit}-${candidate.temporality ?? ""}-${index}`}
                      type="button"
                      onClick={() => applyMetricQualifiers(candidate)}
                      className="rounded border border-dp-warn-border bg-dp-warn-bg px-1.5 py-0.5 font-mono text-[11px] text-dp-warn-ink hover:border-dp-strong"
                    >
                      {candidate.kind}
                      {candidate.temporality ? ` (${candidate.temporality})` : ""} ·{" "}
                      {candidate.unit || "unitless"}
                    </button>
                  ))}
                </div>
              ) : resolution?.status === "unresolved" && needsMetricQualifiers(parsed.value) ? (
                <span className="text-dp-warn-ink">
                  Structured operation needs <code className="font-mono">type=...</code> and{" "}
                  <code className="font-mono">unit=...</code> in {"{...}"}.
                </span>
              ) : (
                <span className="inline-flex items-center gap-1.5 text-dp-ok-ink">
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                  <span>
                    Valid {parsed.value.signal} query
                    {resolution?.status === "complete" && resolution.metric
                      ? ` · ${resolution.metric.kind}${resolution.metric.unit ? ` (${resolution.metric.unit})` : ""}`
                      : ""}
                  </span>
                </span>
              )}
            </div>
            <button
              type="button"
              onClick={() => setShowExamples((open) => !open)}
              className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px] text-dp-secondary hover:text-dp-primary"
            >
              <BookOpen className="h-3 w-3" />
              {showExamples ? "Hide examples" : "Examples"}
            </button>
          </div>
        </div>

        {showPopover && (
          <ul
            ref={listboxRef}
            role="listbox"
            aria-label="Query suggestions"
            className="dp-modal-card absolute left-0 right-0 z-50 mt-1 max-h-56 overflow-y-auto py-1"
          >
            {completion.items.length === 0 ? (
              <li className="px-3 py-1.5 font-mono text-xs text-dp-muted">
                Loading suggestions…
              </li>
            ) : (
              <>
                {loading && (
                  <li className="border-b border-dp-subtle px-3 py-1 font-mono text-[10px] text-dp-muted">
                    Refreshing…
                  </li>
                )}
                {completion.items.map((item, idx) => {
                  const active = idx === clampedIndex;
                  return (
                    <li
                      key={`${item.kind}-${item.label}-${idx}`}
                      role="option"
                      aria-selected={active}
                      onMouseDown={(event) => {
                        event.preventDefault();
                        selectCompletion(item);
                      }}
                      onMouseEnter={() => setActiveIndex(idx)}
                      className={`flex cursor-pointer items-center justify-between gap-3 px-3 py-1.5 text-xs ${
                        active ? "bg-dp-elevated text-dp-heading" : "text-dp-primary hover:bg-dp-elevated/60"
                      }`}
                    >
                      <span className="truncate font-mono font-medium">{item.label}</span>
                      {item.detail && (
                        <span className="shrink-0 font-mono text-[11px] text-dp-muted">
                          {item.detail}
                        </span>
                      )}
                    </li>
                  );
                })}
              </>
            )}
          </ul>
        )}
      </div>

      {showExamples && (
        <div className="dp-card space-y-1.5 p-3 text-xs">
          <p className="dp-label">Click an example to insert</p>
          <div className="flex flex-col gap-1">
            {EXAMPLES.map((example) => (
              <button
                key={example}
                type="button"
                onClick={() => {
                  onChange(example);
                  updateCursor(example.length);
                  setShowExamples(false);
                }}
                className="rounded border border-dp-subtle bg-dp-inset px-2.5 py-1.5 text-left font-mono text-[11px] text-dp-primary hover:border-dp-default hover:bg-dp-elevated"
              >
                {example}
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
