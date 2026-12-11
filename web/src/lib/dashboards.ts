export type DashboardRange = "1h" | "6h" | "24h" | "7d";
export type WidgetKind = "line" | "stat" | "table";
export type WidgetWidth = "third" | "half" | "full";
export type Signal = "metrics" | "spans" | "logs";
export type Aggregation =
  | "count"
  | "sum"
  | "avg"
  | "min"
  | "max"
  | "p50"
  | "p95"
  | "p99"
  | "rate";

export interface Dashboard {
  id: number;
  name: string;
  tags: Record<string, string>;
  default_range: DashboardRange;
  position: number;
  created_at: string;
  updated_at: string;
}

export interface DashboardDetail extends Dashboard {
  widgets: Widget[];
}

export interface QueryFilter {
  key: string;
  eq: string;
}

export interface QuerySpec {
  signal: Signal;
  name: string;
  filters: QueryFilter[];
  agg: Aggregation;
  field?: "value" | "duration_ms";
  group_by?: string;
  tags?: Record<string, string>;
  range: DashboardRange;
  shape?: "timeseries" | "top" | "single";
}

export interface WidgetInput {
  title: string;
  kind: WidgetKind;
  width: WidgetWidth;
  query: QuerySpec;
}

export interface Widget extends WidgetInput {
  id: number;
  dashboard_id: number;
  position: number;
  effective_tags: Record<string, string>;
  created_at: string;
  updated_at: string;
}

export interface WidgetForm {
  title: string;
  kind: WidgetKind;
  width: WidgetWidth;
  signal: Signal;
  name: string;
  agg: Aggregation;
  groupBy: string;
  filters: QueryFilter[];
  tags: Record<string, string>;
}

export interface TimeseriesResult {
  timestamps: number[];
  series: Array<{ name: string; values: Array<number | null> }>;
  truncated: boolean;
}

export interface TopResult {
  rows: Array<{ name: string; value: number }>;
  truncated: boolean;
}

export interface SingleResult {
  value: number | null;
  previous: number | null;
  delta: number | null;
}

export type QueryResult = TimeseriesResult | TopResult | SingleResult;

const shapes: Record<WidgetKind, QuerySpec["shape"]> = {
  line: "timeseries",
  stat: "single",
  table: "top",
};

export function tagsFromQuery(query: string): Record<string, string> {
  const tags: Record<string, string> = {};
  for (const tag of new URLSearchParams(query).getAll("tag")) {
    const [axis, ...rest] = tag.split(":");
    if (axis && rest.length) tags[axis.trim().toLowerCase()] = rest.join(":").trim().toLowerCase();
  }
  return tags;
}

export function mergeTags(
  dashboardTags: Record<string, string>,
  headerTags: Record<string, string>,
  widgetTags: Record<string, string> = {},
) {
  return { ...dashboardTags, ...headerTags, ...widgetTags };
}

export function widgetFormFrom(widget?: Widget): WidgetForm {
  return {
    title: widget?.title ?? "",
    kind: widget?.kind ?? "line",
    width: widget?.width ?? "third",
    signal: widget?.query.signal ?? "metrics",
    name: widget?.query.name ?? "",
    agg: widget?.query.agg ?? "avg",
    groupBy: widget?.query.group_by ?? "",
    filters: widget?.query.filters ?? [{ key: "", eq: "" }],
    tags: widget?.query.tags ?? {},
  };
}

export function validateWidgetForm(form: WidgetForm): string[] {
  const errors: string[] = [];
  if (!form.title.trim()) errors.push("Title is required.");
  if (!form.name.trim()) errors.push("Choose a telemetry name.");
  if (form.kind === "stat" && form.groupBy) errors.push("Stat widgets cannot use group by.");
  if (form.filters.some((filter) => Boolean(filter.key.trim()) !== Boolean(filter.eq.trim()))) {
    errors.push("Each attribute filter needs both a key and value.");
  }
  if (form.filters.filter((filter) => filter.key.trim()).length > 3) {
    errors.push("Use at most three attribute filters.");
  }
  if (form.signal === "metrics" && form.agg.match(/^p\d+$/)) {
    errors.push("Metric percentiles are not supported.");
  }
  if (form.signal === "logs" && !["count", "rate"].includes(form.agg)) {
    errors.push("Logs support count and rate only.");
  }
  return errors;
}

export function buildWidgetInput(form: WidgetForm, range: DashboardRange): WidgetInput {
  const filters = form.filters.filter((filter) => filter.key.trim() && filter.eq.trim());
  return {
    title: form.title.trim(),
    kind: form.kind,
    width: form.width,
    query: {
      signal: form.signal,
      name: form.name.trim(),
      filters,
      agg: form.agg,
      ...(form.signal === "metrics" ? { field: "value" as const } : {}),
      ...(form.signal === "spans" ? { field: "duration_ms" as const } : {}),
      ...(form.groupBy.trim() ? { group_by: form.groupBy.trim() } : {}),
      ...(Object.keys(form.tags).length ? { tags: form.tags } : {}),
      range,
      shape: shapes[form.kind],
    },
  };
}

export async function apiJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, init);
  if (!response.ok) {
    let message = `Request failed (${response.status}).`;
    try {
      const body = (await response.json()) as { error?: string };
      if (body.error) message = body.error;
    } catch {
      // Keep the status-based fallback for non-JSON responses.
    }
    throw new Error(message);
  }
  return response.status === 204 ? (undefined as T) : ((await response.json()) as T);
}

export async function fetchDashboards(signal?: AbortSignal) {
  const result = await apiJSON<{ dashboards: Dashboard[] }>("/api/v1/dashboards", { signal });
  return result.dashboards;
}

export const fetchDashboard = (id: number, signal?: AbortSignal) =>
  apiJSON<DashboardDetail>(`/api/v1/dashboards/${id}`, { signal });

export function saveDashboard(
  input: Pick<Dashboard, "name" | "tags" | "default_range">,
  id?: number,
) {
  return apiJSON<Dashboard>(id ? `/api/v1/dashboards/${id}` : "/api/v1/dashboards", {
    method: id ? "PUT" : "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
  });
}

export const deleteDashboard = (id: number) =>
  apiJSON<void>(`/api/v1/dashboards/${id}`, { method: "DELETE" });

export function saveWidget(dashboardID: number, input: WidgetInput, widgetID?: number) {
  return apiJSON<Widget>(
    widgetID ? `/api/v1/widgets/${widgetID}` : `/api/v1/dashboards/${dashboardID}/widgets`,
    {
      method: widgetID ? "PUT" : "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(input),
    },
  );
}

export const deleteWidget = (id: number) =>
  apiJSON<void>(`/api/v1/widgets/${id}`, { method: "DELETE" });

export const reorderWidgets = (dashboardID: number, ids: number[]) =>
  apiJSON<void>(`/api/v1/dashboards/${dashboardID}/order`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(ids),
  });

export function queryWidget(
  input: WidgetInput,
  range: DashboardRange,
  tags: Record<string, string>,
  signal?: AbortSignal,
) {
  return apiJSON<QueryResult>("/api/v1/query", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ...input.query, range, tags }),
    signal,
  });
}

export function queryTags(tags: Record<string, string>) {
  const params = new URLSearchParams();
  for (const [axis, value] of Object.entries(tags)) params.append("tag", `${axis}:${value}`);
  return params;
}

export async function queryNames(signal: Signal, tags: Record<string, string>, abort?: AbortSignal) {
  const params = queryTags(tags);
  params.set("signal", signal);
  const result = await apiJSON<{ names: string[] }>(`/api/v1/query/names?${params}`, {
    signal: abort,
  });
  return result.names;
}

export async function queryAttributes(
  signal: Signal,
  name: string,
  tags: Record<string, string>,
  abort?: AbortSignal,
) {
  const params = queryTags(tags);
  params.set("signal", signal);
  params.set("name", name);
  const result = await apiJSON<{ attributes: string[] }>(
    `/api/v1/query/attributes?${params}`,
    { signal: abort },
  );
  return result.attributes;
}
