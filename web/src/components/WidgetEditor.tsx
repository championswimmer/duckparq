import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Plus, Save, Trash2, X } from "lucide-react";
import {
  type Aggregation,
  type DashboardRange,
  type QueryFilter,
  type Signal,
  type Widget,
  type WidgetInput,
  buildWidgetInput,
  mergeTags,
  queryAttributes,
  queryNames,
  validateWidgetForm,
  widgetFormFrom,
} from "../lib/dashboards";
import type { TagAxes } from "../lib/tags";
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

const control =
  "w-full rounded-md border border-dp-default bg-dp-inset px-2.5 py-2 text-sm text-dp-primary outline-none focus:border-dp-focus focus:ring-2 focus:ring-dp-focus-ring";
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
  const [errors, setErrors] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [names, setNames] = useState<string[]>([]);
  const [attributes, setAttributes] = useState<string[]>([]);
  const formTags = useMemo(() => mergeTags(dashboardTags, headerTags, form.tags), [
    dashboardTags,
    headerTags,
    form.tags,
  ]);
  const axesWithSaved = Array.from(new Set([...Object.keys(axes), ...Object.keys(form.tags)])).sort();

  useEffect(() => {
    const controller = new AbortController();
    setNames([]);
    queryNames(form.signal, formTags, controller.signal)
      .then((items) => {
        if (!controller.signal.aborted) setNames(items);
      })
      .catch(() => {
        if (!controller.signal.aborted) setNames([]);
      });
    return () => controller.abort();
  }, [form.signal, JSON.stringify(formTags)]);

  useEffect(() => {
    if (!form.name) {
      setAttributes([]);
      return;
    }
    const controller = new AbortController();
    queryAttributes(form.signal, form.name, formTags, controller.signal)
      .then((items) => {
        if (!controller.signal.aborted) setAttributes(items);
      })
      .catch(() => {
        if (!controller.signal.aborted) setAttributes([]);
      });
    return () => controller.abort();
  }, [form.signal, form.name, JSON.stringify(formTags)]);

  function setSignal(signal: Signal) {
    setForm((current) => ({
      ...current,
      signal,
      name: "",
      agg: signal === "logs" ? "count" : current.agg.match(/^p\d+$/) && signal === "metrics" ? "avg" : current.agg,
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

  async function submit(event: FormEvent) {
    event.preventDefault();
    const nextErrors = validateWidgetForm(form);
    setErrors(nextErrors);
    setSaveError("");
    if (nextErrors.length) return;
    setBusy(true);
    try {
      await onSave(buildWidgetInput(form, range));
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : "Unable to save widget.");
    } finally {
      setBusy(false);
    }
  }

  const previewInput = useMemo(
    () => (validateWidgetForm(form).length ? null : buildWidgetInput(form, range)),
    [form, range],
  );

  return (
    <div className="fixed inset-0 z-50 overflow-y-auto bg-dp-canvas/95 p-3 sm:p-6">
      <form onSubmit={submit} className="mx-auto grid max-w-6xl gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(340px,0.8fr)]">
        <section className="rounded-xl border border-dp-subtle bg-dp-surface p-4 sm:p-5">
          <div className="flex items-start justify-between gap-4">
            <div>
              <p className="font-mono text-[11px] uppercase tracking-[0.08em] text-dp-mist-ink">
                Widget editor
              </p>
              <h1 className="mt-1 text-lg font-semibold text-dp-heading">
                {widget ? "Edit widget" : "Add widget"}
              </h1>
            </div>
            <button type="button" onClick={onCancel} aria-label="Close widget editor" className="rounded-md p-1.5 text-dp-secondary hover:bg-dp-elevated">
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
              <select className={control} value={form.agg} onChange={(event) => setForm({ ...form, agg: event.target.value as Aggregation })}>
                {aggregations
                  .filter((agg) => (form.signal !== "logs" || ["count", "rate"].includes(agg))
                    && (form.signal !== "metrics" || !/^p\d+$/.test(agg))
                    && (form.signal === "spans" || !/^p\d+$/.test(agg)))
                  .map((agg) => <option key={agg}>{agg}</option>)}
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

            <div className="sm:col-span-2">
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
          </fieldset>

          {errors.length > 0 && (
            <div role="alert" className="mt-4 rounded-lg border border-dp-err-border bg-dp-err-bg px-3 py-2.5 text-xs text-dp-err-ink">
              {errors.map((error) => <p key={error}>{error}</p>)}
            </div>
          )}
          {saveError && <p role="alert" className="mt-4 text-sm text-dp-err-ink">{saveError}</p>}

          <div className="mt-5 flex justify-end gap-2 border-t border-dp-subtle pt-4">
            <button type="button" onClick={onCancel} className="rounded-md border border-dp-default px-3 py-2 text-sm hover:bg-dp-elevated">Cancel</button>
            <button disabled={busy} className="inline-flex items-center gap-2 rounded-md bg-dp-cta px-3 py-2 text-sm font-semibold text-dp-cta-ink disabled:opacity-60">
              <Save className="h-4 w-4" /> {busy ? "Saving…" : "Save widget"}
            </button>
          </div>
        </section>

        <aside className="min-w-0 self-start rounded-xl border border-dp-subtle bg-dp-inset p-3">
          <p className="mb-3 font-mono text-[11px] uppercase tracking-[0.08em] text-dp-muted">Live preview</p>
          {previewInput ? (
            <WidgetRenderer input={previewInput} range={range} tags={formTags} onServices={onServices} />
          ) : (
            <div className="flex min-h-64 items-center justify-center rounded-xl border border-dashed border-dp-default px-6 text-center text-sm text-dp-secondary">
              Complete the widget form to see a live preview.
            </div>
          )}
        </aside>
      </form>
    </div>
  );
}
