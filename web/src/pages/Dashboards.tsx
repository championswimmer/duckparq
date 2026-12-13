import { useDurationSetting } from "../lib/settings";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  ArrowDown,
  ArrowLeft,
  ArrowUp,
  Clock3,
  Edit3,
  LayoutDashboard,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  X,
} from "lucide-react";
import { WidgetEditor } from "../components/WidgetEditor";
import { WidgetRenderer } from "../components/WidgetRenderer";
import {
  type Dashboard,
  type DashboardDetail,
  type DashboardRange,
  type Widget,
  deleteDashboard,
  deleteWidget,
  fetchDashboard,
  fetchDashboards,
  mergeTags,
  reorderWidgets,
  saveDashboard,
  saveWidget,
  tagsFromQuery,
} from "../lib/dashboards";
import type { TagAxes } from "../lib/tags";

interface CommonProps {
  axes: TagAxes;
  query: string;
  onServices: () => void;
}

interface ListProps extends CommonProps {
  onOpen: (id: number) => void;
}

export function DashboardList({ axes, query, onServices, onOpen }: ListProps) {
  const [dashboards, setDashboards] = useState<Dashboard[] | null>(null);
  const [error, setError] = useState("");
  const [editor, setEditor] = useState<Dashboard | "new" | null>(null);
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setError("");
    fetchDashboards(controller.signal)
      .then((items) => {
        if (!controller.signal.aborted) setDashboards(items);
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted) setError(err.message);
      });
    return () => controller.abort();
  }, [revision]);

  async function remove(dashboard: Dashboard) {
    if (!window.confirm(`Delete "${dashboard.name}" and all of its widgets?`)) return;
    try {
      await deleteDashboard(dashboard.id);
      setDashboards((items) => items?.filter((item) => item.id !== dashboard.id) ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to delete dashboard.");
    }
  }

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="dp-eyebrow">
            Visualize · Dashboards
          </p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">Your dashboards</h1>
        </div>
        <button
          type="button"
          onClick={() => setEditor("new")}
          className="dp-btn-primary px-3"
        >
          <Plus className="h-4 w-4" /> New dashboard
        </button>
      </div>

      {editor && (
        <DashboardEditor
          dashboard={editor === "new" ? undefined : editor}
          axes={axes}
          defaultTags={tagsFromQuery(query)}
          onCancel={() => setEditor(null)}
          onSave={async (input) => {
            const saved = await saveDashboard(input, editor === "new" ? undefined : editor.id);
            setEditor(null);
            setRevision((value) => value + 1);
            if (editor === "new") onOpen(saved.id);
          }}
        />
      )}

      {error ? (
        <div role="alert" className="dp-alert-err p-4 text-sm">
          {error} <button className="ml-2 underline" onClick={() => setRevision((value) => value + 1)}>Retry</button>
        </div>
      ) : !dashboards ? (
        <p role="status" className="text-sm text-dp-secondary">Loading dashboards…</p>
      ) : dashboards.length === 0 ? (
        <div className="dp-empty">
          <LayoutDashboard className="mx-auto h-7 w-7 text-dp-muted" />
          <h2 className="mt-4 text-base font-semibold text-dp-heading">No dashboards yet</h2>
          <p className="mt-1 text-sm text-dp-secondary">Create one, then add line, stat and table widgets.</p>
          <button type="button" onClick={() => setEditor("new")} className="dp-btn-primary mt-4 px-3">
            Create your first dashboard
          </button>
        </div>
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {dashboards.map((dashboard) => (
            <article key={dashboard.id} className="dp-card flex min-h-44 flex-col p-4 transition duration-150 hover:border-dp-default">
              <div className="flex items-start justify-between gap-3">
                <button type="button" onClick={() => onOpen(dashboard.id)} className="min-w-0 text-left">
                  <h2 className="truncate font-semibold text-dp-heading hover:text-dp-accent-ink">{dashboard.name}</h2>
                  <p className="mt-1 font-mono text-[11px] text-dp-muted">
                    <Clock3 className="mr-1 inline h-3 w-3" /> {dashboard.default_range}
                  </p>
                </button>
                <div className="flex gap-1">
                  <button type="button" onClick={() => setEditor(dashboard)} aria-label={`Edit ${dashboard.name}`} className="rounded p-1.5 text-dp-secondary hover:bg-dp-elevated">
                    <Pencil className="h-3.5 w-3.5" />
                  </button>
                  <button type="button" onClick={() => void remove(dashboard)} aria-label={`Delete ${dashboard.name}`} className="rounded p-1.5 text-dp-secondary hover:bg-dp-err-bg hover:text-dp-err-ink">
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
              <div className="mt-3 flex flex-wrap gap-1.5">
                {Object.entries(dashboard.tags).map(([axis, value]) => (
                  <span key={axis} className="rounded border border-dp-subtle bg-dp-mist-soft px-2 py-0.5 font-mono text-[10px] text-dp-mist-ink">
                    {axis}:{value}
                  </span>
                ))}
                {!Object.keys(dashboard.tags).length && <span className="font-mono text-[10px] text-dp-muted">all services</span>}
              </div>
              <button type="button" onClick={() => onOpen(dashboard.id)} className="mt-auto pt-5 text-left text-xs font-medium text-dp-accent-ink">
                Open dashboard →
              </button>
            </article>
          ))}
        </div>
      )}
      <p className="text-xs text-dp-muted">
        Header filters apply to every dashboard. Tag a service from the{" "}
        <button type="button" className="underline" onClick={onServices}>Services page</button>.
      </p>
    </section>
  );
}

interface ViewProps extends CommonProps {
  id: number;
  onBack: () => void;
}

export function DashboardView({ id, axes, query, onServices, onBack }: ViewProps) {
  const [dashboard, setDashboard] = useState<DashboardDetail | null>(null);
  const [range, setRange] = useState<DashboardRange>("1h");
  const [error, setError] = useState("");
  const [dataRevision, setDataRevision] = useState(0);
  const [refreshRevision, setRefreshRevision] = useState(0);
  const [editing, setEditing] = useState(false);
  const [widgetEditor, setWidgetEditor] = useState<Widget | "new" | null>(null);
  const [busy, setBusy] = useState(false);
  const loadedDashboardID = useRef<number | null>(null);
  const headerTags = useMemo(() => tagsFromQuery(query), [query]);

  useEffect(() => {
    const controller = new AbortController();
    setDashboard(null);
    setError("");
    fetchDashboard(id, controller.signal)
      .then((item) => {
        if (controller.signal.aborted) return;
        setDashboard(item);
        if (loadedDashboardID.current !== id) setRange(item.default_range);
        loadedDashboardID.current = id;
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted) setError(err.message);
      });
    return () => controller.abort();
  }, [id, dataRevision]);

  const refreshMs = useDurationSetting("dashboard_refresh_interval", 60_000);
  useEffect(() => {
    if (refreshMs <= 0) return;
    const timer = window.setInterval(() => setRefreshRevision((value) => value + 1), refreshMs);
    return () => window.clearInterval(timer);
  }, [refreshMs]);

  async function removeWidget(widget: Widget) {
    if (!window.confirm(`Delete "${widget.title}"?`)) return;
    setBusy(true);
    try {
      await deleteWidget(widget.id);
      setDataRevision((value) => value + 1);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to delete widget.");
    } finally {
      setBusy(false);
    }
  }

  async function move(widgetIndex: number, direction: -1 | 1) {
    if (!dashboard) return;
    const destination = widgetIndex + direction;
    if (destination < 0 || destination >= dashboard.widgets.length) return;
    const ids = dashboard.widgets.map((widget) => widget.id);
    [ids[widgetIndex], ids[destination]] = [ids[destination], ids[widgetIndex]];
    setBusy(true);
    try {
      await reorderWidgets(dashboard.id, ids);
      setDataRevision((value) => value + 1);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to reorder widgets.");
    } finally {
      setBusy(false);
    }
  }

  if (error) {
    return (
      <div role="alert" className="dp-alert-err p-5 text-sm">
        {error}
        <button type="button" onClick={onBack} className="ml-3 underline">Back to dashboards</button>
      </div>
    );
  }
  if (!dashboard) return <p role="status" className="text-sm text-dp-secondary">Loading dashboard…</p>;

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-dp-subtle pb-4">
        <div>
          <button type="button" onClick={onBack} className="mb-2 inline-flex items-center gap-1.5 text-xs text-dp-secondary hover:text-dp-primary">
            <ArrowLeft className="h-3.5 w-3.5" /> All dashboards
          </button>
          <h1 className="text-xl font-semibold tracking-tight text-dp-heading">{dashboard.name}</h1>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <label className="flex items-center gap-2 text-xs text-dp-secondary">
            Range
            <select value={range} onChange={(event) => setRange(event.target.value as DashboardRange)} className="dp-input w-auto py-1 font-mono text-xs">
              <option value="1h">1h</option>
              <option value="6h">6h</option>
              <option value="24h">24h</option>
              <option value="7d">7d</option>
            </select>
          </label>
          <button type="button" onClick={() => setRefreshRevision((value) => value + 1)} aria-label="Refresh dashboard" className="dp-btn-secondary p-2">
            <RefreshCw className="h-3.5 w-3.5" />
          </button>
          <button type="button" onClick={() => setEditing((value) => !value)} className="dp-btn-secondary px-3">
            {editing ? <X className="h-3.5 w-3.5" /> : <Edit3 className="h-3.5 w-3.5" />}
            {editing ? "Done editing" : "Edit"}
          </button>
          {editing && (
            <button type="button" onClick={() => setWidgetEditor("new")} className="dp-btn-primary px-3 text-xs">
              <Plus className="h-3.5 w-3.5" /> Add widget
            </button>
          )}
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 md:grid-cols-6">
        {dashboard.widgets.map((widget, index) => (
          <div key={widget.id} className={widthClass(widget.width)}>
            <WidgetRenderer
              input={widget}
              range={range}
              tags={mergeTags(dashboard.tags, headerTags, widget.query.tags)}
              revision={refreshRevision}
              onServices={onServices}
              actions={editing ? (
                <>
                  <button type="button" disabled={busy || index === 0} onClick={() => void move(index, -1)} aria-label={`Move ${widget.title} up`} className="rounded p-1.5 text-dp-secondary hover:bg-dp-elevated disabled:opacity-30"><ArrowUp className="h-3.5 w-3.5" /></button>
                  <button type="button" disabled={busy || index === dashboard.widgets.length - 1} onClick={() => void move(index, 1)} aria-label={`Move ${widget.title} down`} className="rounded p-1.5 text-dp-secondary hover:bg-dp-elevated disabled:opacity-30"><ArrowDown className="h-3.5 w-3.5" /></button>
                  <button type="button" onClick={() => setWidgetEditor(widget)} aria-label={`Edit ${widget.title}`} className="rounded p-1.5 text-dp-secondary hover:bg-dp-elevated"><Pencil className="h-3.5 w-3.5" /></button>
                  <button type="button" disabled={busy} onClick={() => void removeWidget(widget)} aria-label={`Delete ${widget.title}`} className="rounded p-1.5 text-dp-secondary hover:bg-dp-err-bg hover:text-dp-err-ink"><Trash2 className="h-3.5 w-3.5" /></button>
                </>
              ) : undefined}
            />
          </div>
        ))}
        {!dashboard.widgets.length && (
          <div className="col-span-full dp-empty">
            <p className="text-sm font-medium text-dp-heading">This dashboard has no widgets</p>
            <p className="mt-1 text-xs text-dp-secondary">Add a line, stat or table widget to begin.</p>
            <button type="button" onClick={() => setWidgetEditor("new")} className="dp-btn-primary mt-4 px-3 text-xs">Add widget</button>
          </div>
        )}
      </div>

      {widgetEditor && (
        <WidgetEditor
          widget={widgetEditor === "new" ? undefined : widgetEditor}
          axes={axes}
          dashboardTags={dashboard.tags}
          headerTags={headerTags}
          range={range}
          onServices={onServices}
          onCancel={() => setWidgetEditor(null)}
          onSave={async (input) => {
            await saveWidget(dashboard.id, input, widgetEditor === "new" ? undefined : widgetEditor.id);
            setWidgetEditor(null);
            setDataRevision((value) => value + 1);
          }}
        />
      )}
    </section>
  );
}

function widthClass(width: Widget["width"]) {
  return { third: "md:col-span-2", half: "md:col-span-3", full: "md:col-span-6" }[width];
}

function DashboardEditor({
  dashboard,
  axes,
  defaultTags,
  onSave,
  onCancel,
}: {
  dashboard?: Dashboard;
  axes: TagAxes;
  defaultTags: Record<string, string>;
  onSave: (input: Pick<Dashboard, "name" | "tags" | "default_range">) => Promise<void>;
  onCancel: () => void;
}) {
  const [name, setName] = useState(dashboard?.name ?? "");
  const [range, setRange] = useState<DashboardRange>(dashboard?.default_range ?? "1h");
  const [tags, setTags] = useState<Record<string, string>>(dashboard?.tags ?? defaultTags);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(event: FormEvent) {
    event.preventDefault();
    setError("");
    if (!name.trim()) {
      setError("Dashboard name is required.");
      return;
    }
    setBusy(true);
    try {
      await onSave({ name: name.trim(), tags, default_range: range });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to save dashboard.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="fixed inset-0 z-40 flex items-start justify-center overflow-y-auto bg-dp-canvas/95 p-4 sm:pt-20">
      <form onSubmit={submit} className="dp-modal-card w-full max-w-lg p-5">
        <div className="flex items-start justify-between border-b border-dp-subtle pb-3">
          <h2 className="font-semibold text-dp-heading">{dashboard ? "Edit dashboard" : "New dashboard"}</h2>
          <button type="button" onClick={onCancel} aria-label="Close dashboard editor" className="rounded p-1 text-dp-secondary hover:bg-dp-elevated"><X className="h-4 w-4" /></button>
        </div>
        <fieldset disabled={busy} className="mt-4 grid gap-4">
          <label className="grid gap-1 text-xs">
            Name
            <input autoFocus value={name} onChange={(event) => setName(event.target.value)} className="dp-input px-3" />
          </label>
          <label className="grid gap-1 text-xs">
            Default time range
            <select value={range} onChange={(event) => setRange(event.target.value as DashboardRange)} className="dp-input px-3">
              <option value="1h">1 hour</option><option value="6h">6 hours</option><option value="24h">24 hours</option><option value="7d">7 days</option>
            </select>
          </label>
          <div>
            <p className="mb-2 text-xs font-medium text-dp-secondary">Default tag filters</p>
            <div className="grid gap-3 sm:grid-cols-2">
              {Object.entries(axes).map(([axis, values]) => (
                <label key={axis} className="grid gap-1 text-xs">
                  {axis}
                  <select value={tags[axis] ?? ""} onChange={(event) => setTags((current) => {
                    const next = { ...current };
                    if (event.target.value) next[axis] = event.target.value;
                    else delete next[axis];
                    return next;
                  })} className="dp-input">
                    <option value="">All</option>
                    {values.map((value) => <option key={value}>{value}</option>)}
                  </select>
                </label>
              ))}
            </div>
          </div>
        </fieldset>
        {error && <p role="alert" className="mt-3 text-sm text-dp-err-ink">{error}</p>}
        <div className="mt-5 flex justify-end gap-2 border-t border-dp-subtle pt-4">
          <button type="button" onClick={onCancel} className="dp-btn-secondary px-3 text-sm">Cancel</button>
          <button disabled={busy} className="dp-btn-primary px-3">{busy ? "Saving…" : "Save"}</button>
        </div>
      </form>
    </div>
  );
}
