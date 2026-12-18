import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Code2, Plus, Save, SlidersHorizontal, Trash2, X } from "lucide-react";
import {
  type Aggregation,
  type DashboardRange,
  type QueryFilter,
  type Signal,
  type Widget,
  type WidgetForm,
  type WidgetInput,
  buildWidgetInput,
  mergeTags,
  queryAttributes,
  queryNames,
  queryTags,
  validateWidgetForm,
  widgetFormFrom,
} from "../lib/dashboards";
import {
  metricIdentity,
  metricWindow,
  operationLabel,
  type MetricKind,
  type MetricMetadata,
  type MetricOperation,
  type MetricRange,
} from "../lib/metrics";
import {
  STRUCTURED_OPERATIONS,
  applyParsedQueryToForm,
  applyResolvedMetricToParsed,
  detectQueryContextForFetch,
  formatWidgetQuery,
  parseWidgetQuery,
  resolveStructuredMetric,
} from "../lib/queryLang";
import type { TagAxes } from "../lib/tags";
import { QueryCodeEditor } from "./QueryCodeEditor";
import { WidgetRenderer } from "./WidgetRenderer";

interface Props {
  widget?: Widget;
  axes: TagAxes;
  dashboardTags: Record<string, string>;
  headerTags: Record<string, string>;
  range: DashboardRange;
  onSave: (input: WidgetInput) => Promise<void>;
  onCancel: () => void;
  onServices: () => void;
}

const control = "dp-input";
const aggregations: Aggregation[] = [
  "count",
  "sum",
  "avg",
  "min",
  "max",
  "p50",
  "p95",
  "p99",
  "rate",
];
const metricTypes: MetricKind[] = [
  "gauge",
  "cumulative_counter",
  "delta_counter",
  "rate",
  "histogram",
  "exponential_histogram",
  "summary",
  "sum",
];

function resolveQueryTextToForm(
  text: string,
  baseForm: WidgetForm,
  discoveredMetrics: MetricMetadata[],
): { form: WidgetForm | null; errors: string[] } {
  const parsed = parseWidgetQuery(text);
  if (!parsed.ok) {
    return { form: null, errors: [parsed.error.message] };
  }
  let resolvedParsed = parsed.value;
  const resolution = resolveStructuredMetric(resolvedParsed, discoveredMetrics);
  if (resolution.status === "resolved") {
    resolvedParsed = applyResolvedMetricToParsed(resolvedParsed, resolution.metric);
  } else if (resolution.status === "ambiguous") {
    return {
      form: null,
      errors: [
        `Multiple metric shapes match "${resolvedParsed.name}". Select a candidate or add type= and unit=.`,
      ],
    };
  }
  const nextForm = applyParsedQueryToForm(baseForm, resolvedParsed);
  const nextErrors = validateWidgetForm(nextForm);
  if (nextErrors.length > 0) {
    return { form: null, errors: nextErrors };
  }
  return { form: nextForm, errors: [] };
}

function discoveryWindows(range: DashboardRange): MetricRange[] {
  const order: MetricRange[] = ["7d", "24h", "6h", "1h", "15m"];
  const start = order.indexOf(range);
  return (start >= 0 ? order.slice(start) : ["24h", "6h", "1h", "15m"]) as MetricRange[];
}

async function fetchDiscoverWithFallback(
  range: DashboardRange,
  formTags: Record<string, string>,
  searchQuery: string,
  signal: AbortSignal,
): Promise<MetricMetadata[]> {
  const windows = discoveryWindows(range);
  const runWindow = async (win: MetricRange) => {
    const { start, end } = metricWindow(win);
    const params = queryTags(formTags);
    params.set("start", start);
    params.set("end", end);
    params.set("limit", "100");
    if (searchQuery) params.set("q", searchQuery);
    const response = await fetch(`/api/v1/metrics/discover?${params}`, {
      credentials: "same-origin",
      signal,
    });
    if (response.status === 422) {
      return { retry: true, metrics: [] as MetricMetadata[] };
    }
    if (!response.ok) {
      return { retry: false, metrics: [] as MetricMetadata[] };
    }
    const page = (await response.json()) as { metrics?: MetricMetadata[] } | null;
    return {
      retry: false,
      metrics: Array.isArray(page?.metrics) ? page.metrics : [],
    };
  };

  let collected: MetricMetadata[] = [];
  for (const win of windows) {
    const res = await runWindow(win);
    if (res.retry) continue;
    collected = res.metrics;
    break;
  }
  if (range === "1h" && collected.length === 0 && !searchQuery) {
    const broader = await runWindow("24h");
    if (!broader.retry) collected = broader.metrics;
  }
  return collected;
}

export function WidgetEditor({
  widget,
  axes,
  dashboardTags,
  headerTags,
  range,
  onSave,
  onCancel,
  onServices,
}: Props) {
  const [form, setForm] = useState(() => widgetFormFrom(widget));
  const [mode, setMode] = useState<"builder" | "query">("builder");
  const [queryText, setQueryText] = useState(() => formatWidgetQuery(widgetFormFrom(widget)));
  const [queryCursor, setQueryCursor] = useState(queryText.length);
  const [focusQueryEditor, setFocusQueryEditor] = useState(false);
  const [debouncedQueryText, setDebouncedQueryText] = useState(queryText);
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [errors, setErrors] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [names, setNames] = useState<string[]>([]);
  const [attributes, setAttributes] = useState<string[]>([]);
  const [discoveredMetrics, setDiscoveredMetrics] = useState<MetricMetadata[]>([]);
  const [suggestionsLoading, setSuggestionsLoading] = useState(false);
  const lastDiscoverTagsRef = useRef("");

  const formTags = useMemo(() => mergeTags(dashboardTags, headerTags, form.tags), [
    dashboardTags,
    headerTags,
    form.tags,
  ]);
  const formTagsKey = JSON.stringify(formTags);
  const axesWithSaved = Array.from(new Set([...Object.keys(axes), ...Object.keys(form.tags)])).sort();

  const queryFetchCtx = useMemo(
    () => detectQueryContextForFetch(queryText, queryCursor),
    [queryText, queryCursor],
  );
  const activeSignal: Signal = mode === "query" ? queryFetchCtx.signal : form.signal;
  const activeName = mode === "query" ? queryFetchCtx.activeName || form.name : form.name;

  useEffect(() => {
    if (mode !== "query" || activeSignal !== "metrics") {
      setDebouncedSearch("");
      return;
    }
    const timer = window.setTimeout(() => setDebouncedSearch(queryFetchCtx.nameSearch), 150);
    return () => window.clearTimeout(timer);
  }, [mode, activeSignal, queryFetchCtx.nameSearch]);

  useEffect(() => {
    const controller = new AbortController();
    setNames([]);
    setSuggestionsLoading(true);
    queryNames(activeSignal, formTags, controller.signal)
      .then((items) => {
        if (!controller.signal.aborted) setNames(items);
      })
      .catch(() => {
        if (!controller.signal.aborted) setNames([]);
      })
      .finally(() => {
        if (!controller.signal.aborted && activeSignal !== "metrics") {
          setSuggestionsLoading(false);
        }
      });
    return () => controller.abort();
  }, [activeSignal, formTagsKey]);

  useEffect(() => {
    if (activeSignal !== "metrics") {
      setDiscoveredMetrics([]);
      return;
    }
    const controller = new AbortController();
    const tagsChanged = lastDiscoverTagsRef.current !== formTagsKey;
    lastDiscoverTagsRef.current = formTagsKey;
    if (tagsChanged) {
      setDiscoveredMetrics([]);
    }
    setSuggestionsLoading(true);
    fetchDiscoverWithFallback(range, formTags, debouncedSearch, controller.signal)
      .then((items) => {
        if (controller.signal.aborted) return;
        setDiscoveredMetrics((previous) => {
          if (tagsChanged || !debouncedSearch) return items;
          const byId = new Map<string, MetricMetadata>();
          for (const item of previous) byId.set(metricIdentity(item), item);
          for (const item of items) byId.set(metricIdentity(item), item);
          return Array.from(byId.values());
        });
      })
      .catch(() => {
        if (!controller.signal.aborted && tagsChanged) setDiscoveredMetrics([]);
      })
      .finally(() => {
        if (!controller.signal.aborted) setSuggestionsLoading(false);
      });
    return () => controller.abort();
  }, [activeSignal, range, formTagsKey, debouncedSearch]);

  useEffect(() => {
    if (!activeName) {
      setAttributes([]);
      return;
    }
    const controller = new AbortController();
    queryAttributes(activeSignal, activeName, formTags, controller.signal)
      .then((items) => {
        if (!controller.signal.aborted) setAttributes(items);
      })
      .catch(() => {
        if (!controller.signal.aborted) setAttributes([]);
      });
    return () => controller.abort();
  }, [activeSignal, activeName, formTagsKey]);

  useEffect(() => {
    if (mode !== "query") return;
    const timer = window.setTimeout(() => setDebouncedQueryText(queryText), 250);
    return () => window.clearTimeout(timer);
  }, [mode, queryText]);

  const matchingDiscovered = useMemo(
    () => discoveredMetrics.filter((metric) => metric.name === form.name),
    [discoveredMetrics, form.name],
  );
  const availableStructuredOps = useMemo(() => {
    if (matchingDiscovered.length === 0) return STRUCTURED_OPERATIONS;
    const valid = new Set(matchingDiscovered.flatMap((m) => m.valid_operations));
    return STRUCTURED_OPERATIONS.filter((op) => valid.has(op));
  }, [matchingDiscovered]);

  function switchToQuery() {
    const formatted = formatWidgetQuery(form);
    setQueryText(formatted);
    setQueryCursor(formatted.length);
    setDebouncedQueryText(formatted);
    setFocusQueryEditor(true);
    setErrors([]);
    setMode("query");
  }

  function switchToBuilder() {
    setFocusQueryEditor(false);
    if (!queryText.trim()) {
      setErrors([]);
      setMode("builder");
      return;
    }
    const parsed = parseWidgetQuery(queryText);
    if (!parsed.ok) {
      setErrors([parsed.error.message]);
      return;
    }
    let resolved = parsed.value;
    const resolution = resolveStructuredMetric(resolved, discoveredMetrics);
    if (resolution.status === "resolved") {
      resolved = applyResolvedMetricToParsed(resolved, resolution.metric);
    }
    setForm((current) => applyParsedQueryToForm(current, resolved));
    setErrors([]);
    setMode("builder");
  }

  function handleQueryTextChange(nextText: string) {
    setQueryText(nextText);
    const parsed = parseWidgetQuery(nextText);
    if (parsed.ok) {
      let resolved = parsed.value;
      const resolution = resolveStructuredMetric(resolved, discoveredMetrics);
      if (resolution.status === "resolved") {
        resolved = applyResolvedMetricToParsed(resolved, resolution.metric);
      }
      setForm((current) => applyParsedQueryToForm(current, resolved));
    }
  }

  function setSignal(signal: Signal) {
    setForm((current) => ({
      ...current,
      signal,
      name: "",
      service: "",
      operation: "",
      metricType: "",
      unit: null,
      temporality: "",
      monotonic: "",
      agg:
        signal === "logs"
          ? "count"
          : current.agg.match(/^p\d+$/) && signal === "metrics"
            ? "avg"
            : current.agg,
    }));
  }

  function setAggregationChoice(value: string) {
    if (value.startsWith("op:")) {
      const op = value.slice(3) as MetricOperation;
      const match =
        matchingDiscovered.find((m) => m.valid_operations.includes(op)) ??
        matchingDiscovered[0];
      setForm((current) => ({
        ...current,
        operation: op,
        metricType: current.metricType || match?.kind || "",
        unit: current.unit !== undefined && current.unit !== null ? current.unit : (match ? match.unit : null),
        temporality:
          current.temporality ||
          (match?.temporality === "DELTA" || match?.temporality === "CUMULATIVE"
            ? match.temporality
            : ""),
      }));
      return;
    }
    setForm((current) => ({
      ...current,
      operation: "",
      agg: value as Aggregation,
    }));
  }

  function setFilter(index: number, next: Partial<QueryFilter>) {
    setForm((current) => ({
      ...current,
      filters: current.filters.map((filter, i) => (i === index ? { ...filter, ...next } : filter)),
    }));
  }

  function setPinnedTag(axis: string, value: string) {
    setForm((current) => {
      const tags = { ...current.tags };
      if (value) tags[axis] = value;
      else delete tags[axis];
      return { ...current, tags };
    });
  }

  async function submitForm() {
    let targetForm = form;
    let nextErrors: string[];
    if (mode === "query") {
      const resolved = resolveQueryTextToForm(queryText, form, discoveredMetrics);
      if (!resolved.form) {
        setErrors(resolved.errors);
        return;
      }
      targetForm = resolved.form;
      nextErrors = resolved.errors;
    } else {
      nextErrors = validateWidgetForm(form);
    }
    setErrors(nextErrors);
    setSaveError("");
    if (nextErrors.length) return;
    setBusy(true);
    try {
      await onSave(buildWidgetInput(targetForm, range));
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : "Unable to save widget.");
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    void submitForm();
  }

  const previewInput = useMemo(() => {
    if (mode === "query") {
      const resolved = resolveQueryTextToForm(debouncedQueryText, form, discoveredMetrics);
      return resolved.form ? buildWidgetInput(resolved.form, range) : null;
    }
    return validateWidgetForm(form).length ? null : buildWidgetInput(form, range);
  }, [mode, debouncedQueryText, form, discoveredMetrics, range]);

  const queryPreview = useMemo(() => formatWidgetQuery(form), [form]);

  return (
    <div className="fixed inset-0 z-50 overflow-y-auto bg-dp-canvas/95 p-3 sm:p-6">
      <form onSubmit={submit} className="dp-modal-card mx-auto grid max-w-6xl overflow-visible lg:grid-cols-[minmax(0,1fr)_minmax(340px,0.85fr)]">
        <section className="min-w-0 p-4 sm:p-6">
          <div className="flex items-start justify-between gap-4 border-b border-dp-subtle pb-4">
            <div>
              <p className="dp-eyebrow">
                Widget editor
              </p>
              <h1 className="mt-1 text-lg font-semibold text-dp-heading">
                {widget ? "Edit widget" : "Add widget"}
              </h1>
            </div>
            <button type="button" onClick={onCancel} aria-label="Close widget editor" className="rounded p-1.5 text-dp-secondary hover:bg-dp-elevated">
              <X className="h-4 w-4" />
            </button>
          </div>

          <fieldset disabled={busy} className="mt-5 grid gap-4 sm:grid-cols-2">
            <label className="grid gap-1 text-xs sm:col-span-2">
              Title
              <input className={control} value={form.title} onChange={(event) => setForm({ ...form, title: event.target.value })} autoFocus />
            </label>

            <label className="grid gap-1 text-xs">
              Kind
              <select
                className={control}
                value={form.kind}
                onChange={(event) => {
                  const kind = event.target.value as typeof form.kind;
                  setForm({ ...form, kind, groupBy: kind === "stat" ? "" : form.groupBy });
                }}
              >
                <option value="line">Line</option>
                <option value="stat">Stat</option>
                <option value="table">Table</option>
              </select>
            </label>

            <label className="grid gap-1 text-xs">
              Width
              <select className={control} value={form.width} onChange={(event) => setForm({ ...form, width: event.target.value as typeof form.width })}>
                <option value="third">One third</option>
                <option value="half">One half</option>
                <option value="full">Full width</option>
              </select>
            </label>

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-dp-subtle pt-4 sm:col-span-2">
              <p className="text-xs font-medium text-dp-secondary">Query definition</p>
              <div role="tablist" aria-label="Query input mode" className="inline-flex rounded border border-dp-default bg-dp-inset p-0.5">
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === "builder"}
                  onClick={switchToBuilder}
                  className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium transition ${
                    mode === "builder"
                      ? "bg-dp-surface text-dp-heading shadow-dp-card"
                      : "text-dp-secondary hover:text-dp-primary"
                  }`}
                >
                  <SlidersHorizontal className="h-3.5 w-3.5" /> Builder
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === "query"}
                  onClick={switchToQuery}
                  className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium transition ${
                    mode === "query"
                      ? "bg-dp-surface text-dp-heading shadow-dp-card"
                      : "text-dp-secondary hover:text-dp-primary"
                  }`}
                >
                  <Code2 className="h-3.5 w-3.5" /> Query
                </button>
              </div>
            </div>

            {mode === "query" ? (
              <div className="sm:col-span-2">
                <QueryCodeEditor
                  value={queryText}
                  onChange={handleQueryTextChange}
                  onCursorChange={setQueryCursor}
                  onSubmit={() => void submitForm()}
                  discoveredMetrics={discoveredMetrics}
                  names={names}
                  attributes={attributes}
                  axes={axes}
                  widgetKind={form.kind}
                  loading={suggestionsLoading}
                  autoFocus={focusQueryEditor}
                  disabled={busy}
                />
              </div>
            ) : (
              <>
                <div className="sm:col-span-2">
                  <p className="mb-2 text-xs font-medium text-dp-secondary">Tag filters</p>
                  <div className="grid gap-2 sm:grid-cols-2">
                    {axesWithSaved.map((axis) => (
                      <label key={axis} className="grid gap-1 text-xs">
                        {axis}
                        <select className={control} value={form.tags[axis] ?? ""} onChange={(event) => setPinnedTag(axis, event.target.value)}>
                          <option value="">Use dashboard filter</option>
                          {(axes[axis] ?? []).map((value) => <option key={value}>{value}</option>)}
                          {form.tags[axis] && !(axes[axis] ?? []).includes(form.tags[axis]) && <option>{form.tags[axis]}</option>}
                        </select>
                      </label>
                    ))}
                    {!axesWithSaved.length && <p className="text-xs text-dp-muted">No tag axes yet. Add tags on the Services page.</p>}
                  </div>
                </div>

                <label className="grid gap-1 text-xs">
                  Signal
                  <select className={control} value={form.signal} onChange={(event) => setSignal(event.target.value as Signal)}>
                    <option value="metrics">Metric</option>
                    <option value="spans">Span</option>
                    <option value="logs">Log count</option>
                  </select>
                </label>

                <label className="grid gap-1 text-xs">
                  Name
                  <select className={control} value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })}>
                    <option value="">Choose telemetry</option>
                    {names.map((name) => <option key={name}>{name}</option>)}
                    {form.name && !names.includes(form.name) && <option>{form.name}</option>}
                  </select>
                </label>

                <label className="grid gap-1 text-xs">
                  Aggregation
                  <select
                    className={control}
                    value={form.signal === "metrics" && form.operation ? `op:${form.operation}` : form.agg}
                    onChange={(event) => setAggregationChoice(event.target.value)}
                  >
                    {form.signal === "metrics" ? (
                      <>
                        <optgroup label="Standard">
                          {aggregations
                            .filter((agg) => !/^p\d+$/.test(agg))
                            .map((agg) => <option key={agg} value={agg}>{agg}</option>)}
                        </optgroup>
                        <optgroup label="Structured metric operations">
                          {availableStructuredOps.map((op) => (
                            <option key={op} value={`op:${op}`}>
                              {op} ({operationLabel(op)})
                            </option>
                          ))}
                          {form.operation && !availableStructuredOps.includes(form.operation) && (
                            <option value={`op:${form.operation}`}>
                              {form.operation} ({operationLabel(form.operation)})
                            </option>
                          )}
                        </optgroup>
                      </>
                    ) : (
                      aggregations
                        .filter((agg) => (form.signal !== "logs" || ["count", "rate"].includes(agg))
                          && (form.signal === "spans" || !/^p\d+$/.test(agg)))
                        .map((agg) => <option key={agg}>{agg}</option>)
                    )}
                  </select>
                </label>

                <label className="grid gap-1 text-xs">
                  Group by
                  <select
                    className={control}
                    value={form.groupBy}
                    disabled={form.kind === "stat"}
                    onChange={(event) => setForm({ ...form, groupBy: event.target.value })}
                  >
                    <option value="">No grouping</option>
                    <option value="service_name">service_name</option>
                    {Object.keys(axes).map((axis) => <option key={axis} value={`tag:${axis}`}>tag:{axis}</option>)}
                    {attributes.map((attribute) => <option key={attribute}>{attribute}</option>)}
                    {form.groupBy && !["service_name", ...Object.keys(axes).map((axis) => `tag:${axis}`), ...attributes].includes(form.groupBy) && <option>{form.groupBy}</option>}
                  </select>
                </label>

                {form.signal === "metrics" && form.operation && (
                  <div className="grid gap-2 border-t border-dp-subtle pt-4 sm:col-span-2 sm:grid-cols-3">
                    <label className="grid gap-1 text-xs">
                      Metric type
                      <select
                        className={control}
                        value={form.metricType ?? ""}
                        onChange={(event) => setForm({ ...form, metricType: event.target.value as MetricKind | "" })}
                      >
                        <option value="">Select type</option>
                        {metricTypes.map((t) => <option key={t} value={t}>{t}</option>)}
                      </select>
                    </label>
                    <label className="grid gap-1 text-xs">
                      Unit
                      <input
                        className={control}
                        placeholder='e.g. ms, request, or ""'
                        value={form.unit ?? ""}
                        onChange={(event) => setForm({ ...form, unit: event.target.value })}
                      />
                    </label>
                    <label className="grid gap-1 text-xs">
                      Temporality
                      <select
                        className={control}
                        value={form.temporality ?? ""}
                        onChange={(event) => setForm({ ...form, temporality: event.target.value as "" | "DELTA" | "CUMULATIVE" })}
                      >
                        <option value="">Any / none</option>
                        <option value="DELTA">DELTA</option>
                        <option value="CUMULATIVE">CUMULATIVE</option>
                      </select>
                    </label>
                  </div>
                )}

                <div className="border-t border-dp-subtle pt-4 sm:col-span-2">
                  <div className="mb-2 flex items-center justify-between">
                    <p className="text-xs font-medium text-dp-secondary">Attribute filters</p>
                    {form.filters.length < 3 && (
                      <button
                        type="button"
                        className="inline-flex items-center gap-1 text-xs text-dp-accent-ink"
                        onClick={() => setForm({ ...form, filters: [...form.filters, { key: "", eq: "" }] })}
                      >
                        <Plus className="h-3.5 w-3.5" /> Add filter
                      </button>
                    )}
                  </div>
                  <datalist id="widget-attributes">{attributes.map((attribute) => <option key={attribute} value={attribute} />)}</datalist>
                  <div className="space-y-2">
                    {form.filters.map((filter, index) => (
                      <div key={index} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] gap-2">
                        <input aria-label={`Filter ${index + 1} key`} list="widget-attributes" className={control} placeholder="attribute key" value={filter.key} onChange={(event) => setFilter(index, { key: event.target.value })} />
                        <input aria-label={`Filter ${index + 1} value`} className={control} placeholder="equals" value={filter.eq} onChange={(event) => setFilter(index, { eq: event.target.value })} />
                        <button
                          type="button"
                          aria-label={`Remove filter ${index + 1}`}
                          className="rounded-md border border-dp-default px-2 text-dp-secondary hover:bg-dp-elevated"
                          disabled={form.filters.length === 1}
                          onClick={() => setForm({ ...form, filters: form.filters.filter((_, i) => i !== index) })}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                </div>

                {queryPreview && (
                  <div className="flex flex-wrap items-center justify-between gap-2 border-t border-dp-subtle pt-3 sm:col-span-2">
                    <code className="dp-code-chip max-w-full truncate">{queryPreview}</code>
                    <button
                      type="button"
                      onClick={switchToQuery}
                      className="text-xs font-medium text-dp-accent-ink hover:underline"
                    >
                      Edit in Query mode
                    </button>
                  </div>
                )}
              </>
            )}
          </fieldset>

          {errors.length > 0 && (
            <div role="alert" className="dp-alert-err mt-4">
              {errors.map((error) => <p key={error}>{error}</p>)}
            </div>
          )}
          {saveError && <p role="alert" className="mt-4 text-sm text-dp-err-ink">{saveError}</p>}

          <div className="mt-5 flex justify-end gap-2 border-t border-dp-subtle pt-4">
            <button type="button" onClick={onCancel} className="dp-btn-secondary px-3 text-sm">Cancel</button>
            <button disabled={busy} className="dp-btn-primary gap-2 px-3 disabled:opacity-60">
              <Save className="h-4 w-4" /> {busy ? "Saving…" : "Save widget"}
            </button>
          </div>
        </section>

        <aside className="min-w-0 rounded-b-lg border-t border-dp-subtle bg-dp-canvas/60 p-4 sm:p-6 lg:rounded-b-none lg:rounded-r-lg lg:border-t-0 lg:border-l">
          <p className="dp-label mb-3">Live preview</p>
          {previewInput ? (
            <WidgetRenderer input={previewInput} range={range} tags={formTags} onServices={onServices} />
          ) : (
            <div className="flex min-h-64 items-center justify-center border-y border-dp-subtle px-6 text-center text-sm text-dp-secondary">
              Complete the widget form to see a live preview.
            </div>
          )}
        </aside>
      </form>
    </div>
  );
}
