import type { MetricKind, MetricOperation } from "./metrics";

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
  query?: string;
  signal: Signal;
  name: string;
  service?: string;
  filters: QueryFilter[];
  agg?: Aggregation;
  operation?: MetricOperation;
  metric_type?: MetricKind;
  type?: MetricKind;
  unit?: string;
  metric_unit?: string;
  aggregation_temporality?: "DELTA" | "CUMULATIVE";
  temporality?: "DELTA" | "CUMULATIVE";
  monotonic?: boolean;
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
  service?: string;
  agg: Aggregation;
  operation?: MetricOperation | "";
  metricType?: MetricKind | "";
  unit?: string | null;
  temporality?: "" | "DELTA" | "CUMULATIVE";
  monotonic?: "" | "true" | "false";
  groupBy: string;
  filters: QueryFilter[];
  tags: Record<string, string>;
}

export interface TimeseriesResult {
  timestamps: number[];
  series: Array<{ name: string; values: Array<number | null> }>;
  truncated: boolean;
  unit?: string;
  notices?: string[];
}

export interface TopResult {
  rows: Array<{ name: string; value: number }>;
  truncated: boolean;
  unit?: string;
  notices?: string[];
}

export interface SingleResult {
  value: number | null;
  previous: number | null;
  delta: number | null;
  unit?: string;
  notices?: string[];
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
  const query = widget?.query;
  const rawType = query?.metric_type ?? query?.type ?? "";
  const rawTemporality = query?.aggregation_temporality ?? query?.temporality ?? "";
  const rawUnit = query?.unit !== undefined ? query.unit : query?.metric_unit;
  return {
    title: widget?.title ?? "",
    kind: widget?.kind ?? "line",
    width: widget?.width ?? "third",
    signal: query?.signal ?? "metrics",
    name: query?.name ?? "",
    service: query?.service ?? "",
    agg: query?.agg ?? "avg",
    operation: query?.operation ?? "",
    metricType: rawType,
    unit: rawUnit !== undefined ? rawUnit : null,
    temporality: rawTemporality,
    monotonic: query?.monotonic === undefined ? "" : query.monotonic ? "true" : "false",
    groupBy: query?.group_by ?? "",
    filters: query?.filters ?? [{ key: "", eq: "" }],
    tags: query?.tags ?? {},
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
  const operation = form.operation ?? "";
  if (operation) {
    if (form.signal !== "metrics") {
      errors.push("Structured metric operations require the metrics signal.");
    }
    const metricType = form.metricType ?? "";
    const temporality = form.temporality ?? "";
    const unit = form.unit ?? null;
    if (!metricType) errors.push("Metric operations require metric_type.");
    if (unit === null) errors.push('Metric operations require unit (use "" for unitless).');
    switch (operation) {
      case "gauge_level":
        if (metricType && metricType !== "gauge") {
          errors.push("gauge_level requires metric_type gauge.");
        }
        break;
      case "delta_total":
        if (
          metricType &&
          metricType !== "delta_counter" &&
          !(metricType === "sum" && (!temporality || temporality === "DELTA"))
        ) {
          errors.push("delta_total requires delta_counter or sum with DELTA temporality.");
        }
        if (metricType === "delta_counter" && temporality && temporality !== "DELTA") {
          errors.push("delta_counter requires DELTA temporality.");
        }
        if (form.monotonic === "false") {
          errors.push("delta_total requires monotonic events.");
        }
        break;
      case "cumulative_increase":
        if (
          metricType &&
          metricType !== "cumulative_counter" &&
          !(metricType === "sum" && (!temporality || temporality === "CUMULATIVE"))
        ) {
          errors.push("cumulative_increase requires cumulative_counter or sum with CUMULATIVE temporality.");
        }
        if (metricType === "cumulative_counter" && temporality && temporality !== "CUMULATIVE") {
          errors.push("cumulative_counter requires CUMULATIVE temporality.");
        }
        if (form.monotonic === "false") {
          errors.push("cumulative_increase requires monotonic events.");
        }
        break;
      case "throughput":
        if (metricType) {
          if (metricType === "rate") {
            // Valid Datadog rate
          } else if (metricType === "delta_counter") {
            if (temporality && temporality !== "DELTA") {
              errors.push("delta_counter requires DELTA temporality.");
            }
          } else if (metricType === "cumulative_counter") {
            if (temporality && temporality !== "CUMULATIVE") {
              errors.push("cumulative_counter requires CUMULATIVE temporality.");
            }
          } else if (metricType === "sum") {
            if (!temporality) errors.push("throughput sum requires temporality.");
          } else {
            errors.push("throughput requires a counter or rate metric.");
          }
          if (metricType !== "rate" && form.monotonic === "false") {
            errors.push("throughput requires monotonic events.");
          }
        }
        break;
      case "observation_count":
      case "weighted_mean":
      case "histogram_p50":
      case "histogram_p95":
      case "histogram_p99":
        if (metricType === "histogram" || metricType === "exponential_histogram") {
          if (temporality !== "DELTA" && temporality !== "CUMULATIVE") {
            errors.push("Distribution operations require DELTA or CUMULATIVE temporality.");
          }
        } else if (metricType === "summary") {
          if (temporality) errors.push("Summary operations do not accept temporality.");
        } else if (metricType) {
          errors.push("Distribution operations require histogram, exponential_histogram, or summary.");
        }
        break;
    }
    return errors;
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
  const operation = form.signal === "metrics" ? form.operation ?? "" : "";
  const service = form.signal === "metrics" ? form.service?.trim() ?? "" : "";
  if (operation) {
    return {
      title: form.title.trim(),
      kind: form.kind,
      width: form.width,
      query: {
        signal: form.signal,
        name: form.name.trim(),
        ...(service ? { service } : {}),
        filters,
        operation,
        ...(form.metricType ? { metric_type: form.metricType } : {}),
        unit: form.unit ?? "",
        ...(form.temporality ? { aggregation_temporality: form.temporality } : {}),
        ...(form.monotonic ? { monotonic: form.monotonic === "true" } : {}),
        ...(form.groupBy.trim() ? { group_by: form.groupBy.trim() } : {}),
        ...(Object.keys(form.tags).length ? { tags: form.tags } : {}),
        range,
        shape: shapes[form.kind],
      },
    };
  }
  return {
    title: form.title.trim(),
    kind: form.kind,
    width: form.width,
    query: {
      signal: form.signal,
      name: form.name.trim(),
      ...(service ? { service } : {}),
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
