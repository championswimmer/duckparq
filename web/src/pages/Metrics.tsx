import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  Activity,
  Check,
  ChevronDown,
  Database,
  RefreshCw,
  Search,
  Share2,
  SlidersHorizontal,
} from "lucide-react";
import { TimeSeriesChart, type ChartSeriesToken } from "../components/TimeSeriesChart";
import {
  DEFAULT_METRIC_LOCATION,
  displayMetricUnit,
  fetchMetricDiscovery,
  fetchMetricQuery,
  frozenMetricShareURL,
  locationMatchesMetric,
  metricIdentity,
  metricLocation,
  operationLabel,
  type MetricDimensionFilter,
  type MetricLocation,
  type MetricMetadata,
  type MetricOperation,
  type MetricRange,
  type MetricRequestError,
  type MetricTimeseriesResponse,
  metricWindow,
} from "../lib/metrics";
import { fetchServices, type ServiceDetail } from "../lib/tags";

const fieldClass =
  "min-w-0 w-full rounded-md border border-dp-default bg-dp-inset px-2.5 py-2 text-sm text-dp-primary placeholder:text-dp-muted focus:border-dp-focus focus:outline-none focus:ring-2 focus:ring-dp-focus-ring";
const secondaryButton =
  "inline-flex items-center justify-center gap-1.5 rounded-md border border-dp-default bg-dp-surface px-2.5 py-2 text-xs font-medium text-dp-secondary transition hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary disabled:cursor-not-allowed disabled:opacity-50";
const seriesTokens: ChartSeriesToken[] = [
  "butter",
  "mist",
  "ochre",
  "success",
  "lavender",
  "error",
];

interface Props {
  location: MetricLocation;
  tagQuery: string;
  onLocationChange: (location: MetricLocation) => void;
  onConnect: () => void;
}

export function Metrics({ location, tagQuery, onLocationChange, onConnect }: Props) {
  const [search, setSearch] = useState(location.search);
  const [metrics, setMetrics] = useState<MetricMetadata[]>([]);
  const [services, setServices] = useState<ServiceDetail[]>([]);
  const [result, setResult] = useState<MetricTimeseriesResponse | null>(null);
  const [discoveryLoading, setDiscoveryLoading] = useState(true);
  const [queryLoading, setQueryLoading] = useState(false);
  const [discoveryError, setDiscoveryError] = useState<MetricRequestError | null>(null);
  const [queryError, setQueryError] = useState<MetricRequestError | null>(null);
  const [revision, setRevision] = useState(0);
  const [copied, setCopied] = useState(false);
  const discoverySeq = useRef(0);
  const querySeq = useRef(0);
  const discoveryKey = [
    location.search,
    location.service,
    location.range,
    location.start,
    location.end,
    tagQuery,
    revision,
  ].join("\u0001");

  useEffect(() => setSearch(location.search), [location.search]);

  useEffect(() => {
    const controller = new AbortController();
    const sequence = ++discoverySeq.current;
    setDiscoveryLoading(true);
    setDiscoveryError(null);
    void fetchMetricDiscovery(location, tagQuery, controller.signal)
      .then((nextMetrics) => {
        if (!controller.signal.aborted && sequence === discoverySeq.current) {
          setMetrics(nextMetrics);
        }
      })
      .catch((error: MetricRequestError) => {
        if (!controller.signal.aborted && sequence === discoverySeq.current) {
          setDiscoveryError(error);
        }
      })
      .finally(() => {
        if (!controller.signal.aborted && sequence === discoverySeq.current) {
          setDiscoveryLoading(false);
        }
      });
    return () => controller.abort();
    // discoveryKey intentionally snapshots every server selector and refresh revision.
  }, [discoveryKey, tagQuery, revision]);

  useEffect(() => {
    const controller = new AbortController();
    fetchServices(new URLSearchParams(tagQuery), controller.signal)
      .then((nextServices) => {
        if (!controller.signal.aborted) setServices(nextServices);
      })
      .catch(() => {
        if (!controller.signal.aborted) setServices([]);
      });
    return () => controller.abort();
  }, [tagQuery, revision]);

  const selectedMetric = useMemo(
    () => metrics.find((metric) => locationMatchesMetric(location, metric)) ?? null,
    [metrics, location],
  );

  useEffect(() => {
    if (!location.metric || !location.operation) {
      setResult(null);
      setQueryLoading(false);
      setQueryError(null);
      return;
    }
    const controller = new AbortController();
    const sequence = ++querySeq.current;
    setQueryLoading(true);
    setQueryError(null);
    void fetchMetricQuery(location, tagQuery, controller.signal)
      .then((nextResult) => {
        if (!controller.signal.aborted && sequence === querySeq.current) setResult(nextResult);
      })
      .catch((error: MetricRequestError) => {
        if (!controller.signal.aborted && sequence === querySeq.current) setQueryError(error);
      })
      .finally(() => {
        if (!controller.signal.aborted && sequence === querySeq.current) setQueryLoading(false);
      });
    return () => controller.abort();
  }, [
    location.metric,
    location.kind,
    location.type,
    location.unit,
    location.temporality,
    location.monotonic,
    location.service,
    location.operation,
    location.groupBy,
    JSON.stringify(location.filters),
    location.start,
    location.end,
    tagQuery,
    revision,
  ]);

  function submitSearch(event: FormEvent) {
    event.preventDefault();
    onLocationChange({ ...location, search: search.trim(), metric: "", kind: "", operation: "" });
  }

  function chooseRange(range: MetricRange) {
    onLocationChange({ ...location, range, ...metricWindow(range) });
  }

  async function share() {
    await copyText(frozenMetricShareURL(window.location.href, location));
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1600);
  }

  const serviceNames = Array.from(
    new Set([
      ...services.map((service) => service.name),
      ...metrics.flatMap((metric) => metric.services),
      ...(selectedMetric?.services ?? []),
      ...(location.service ? [location.service] : []),
    ]),
  ).sort();
  const hasTags = new URLSearchParams(tagQuery).getAll("tag").length > 0;
  const hasNarrowing = Boolean(location.search || location.service || hasTags);

  return (
    <section className="min-w-0 space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-mist-ink">
            03 // Time-Series Metrics
          </p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">
            Metrics Explorer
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
          <button type="button" className={secondaryButton} onClick={() => void share()}>
            {copied ? <Check className="h-3.5 w-3.5" /> : <Share2 className="h-3.5 w-3.5" />}
            {copied ? "Link copied" : "Share"}
          </button>
        </div>
      </div>

      <div className="rounded-xl border border-dp-subtle bg-dp-surface p-3">
        <form aria-label="Metric search" onSubmit={submitSearch}>
          <div className="grid min-w-0 gap-3 sm:grid-cols-2 lg:grid-cols-12">
            <label className="grid min-w-0 gap-1 text-xs text-dp-secondary lg:col-span-5">
              Metric name or prefix
              <div className="relative min-w-0">
                <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-dp-muted" />
                <input
                  className={`${fieldClass} pl-8 font-mono`}
                  value={search}
                  onChange={(event) => setSearch(event.target.value)}
                  placeholder="http.server.request"
                  autoComplete="off"
                />
              </div>
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
              Service
              <select
                className={fieldClass}
                value={location.service}
                onChange={(event) =>
                  onLocationChange({ ...location, service: event.target.value })
                }
              >
                <option value="">All services</option>
                {serviceNames.map((service) => <option key={service}>{service}</option>)}
              </select>
            </label>
            <label className="grid gap-1 text-xs text-dp-secondary lg:col-span-2">
              Time range
              <select
                className={fieldClass}
                value={location.range}
                onChange={(event) => chooseRange(event.target.value as MetricRange)}
              >
                <option value="15m">Last 15 min</option>
                <option value="1h">Last hour</option>
                <option value="6h">Last 6 hours</option>
                <option value="24h">Last 24 hours</option>
                <option value="7d">Last 7 days</option>
              </select>
            </label>
            <div className="flex items-end gap-2 sm:col-span-2 lg:col-span-3">
              <button type="submit" className={`${secondaryButton} flex-1`}>
                Find metrics
              </button>
              {(location.search || location.service) && (
                <button
                  type="button"
                  className={secondaryButton}
                  onClick={() =>
                    onLocationChange({
                      ...DEFAULT_METRIC_LOCATION,
                      range: location.range,
                      start: location.start,
                      end: location.end,
                    })
                  }
                >
                  Reset
                </button>
              )}
            </div>
          </div>
        </form>
        <p className="mt-3 border-t border-dp-subtle pt-3 font-mono text-[10px] tabular-nums text-dp-muted">
          UTC · {location.start} → {location.end}
        </p>
      </div>

      <div className="grid min-w-0 gap-5 lg:grid-cols-[minmax(16rem,0.34fr)_minmax(0,1fr)]">
        <aside className="min-w-0 overflow-hidden rounded-xl border border-dp-subtle bg-dp-surface">
          <div className="border-b border-dp-subtle px-4 py-3">
            <h2 className="text-sm font-semibold text-dp-heading">Metric catalog</h2>
            <p className="mt-0.5 font-mono text-[10px] text-dp-muted">
              {discoveryLoading ? "Searching…" : `${metrics.length} metric shapes`}
            </p>
          </div>
          {discoveryError ? (
            <CompactState
              title={discoveryError.status === 422 ? "Discovery is too broad" : "Metrics could not be loaded"}
              description={discoveryError.message}
              action="Retry"
              onAction={() => setRevision((value) => value + 1)}
            />
          ) : discoveryLoading ? (
            <div role="status" className="flex items-center justify-center gap-2 px-4 py-12 text-xs text-dp-secondary">
              <RefreshCw className="h-3.5 w-3.5 animate-spin" />
              Discovering metrics…
            </div>
          ) : metrics.length === 0 ? (
            hasTags && services.length === 0 ? (
              <CompactState
                title="No services match these tags"
                description="Change the global tag filters or tag an existing service."
                action="Connect a source"
                onAction={onConnect}
              />
            ) : location.service ? (
              <CompactState
                title="No metrics match this service"
                description="Choose another service or widen the time range."
                action="All services"
                onAction={() => onLocationChange({ ...location, service: "" })}
              />
            ) : hasNarrowing || location.range !== "1h" ? (
              <CompactState
                title="No metrics match this range"
                description="Try another prefix or a wider time range."
                action="Clear search"
                onAction={() =>
                  onLocationChange({ ...location, search: "", service: "", metric: "" })
                }
              />
            ) : (
              <CompactState
                title="No metrics yet"
                description="Connect OpenTelemetry or Datadog metrics to begin exploring."
                action="Connect a source"
                onAction={onConnect}
              />
            )
          ) : (
            <div className="max-h-[42rem] overflow-y-auto" aria-label="Discovered metrics">
              {metrics.map((metric) => {
                const selected = locationMatchesMetric(location, metric);
                return (
                  <button
                    key={metricIdentity(metric)}
                    type="button"
                    aria-pressed={selected}
                    onClick={() => onLocationChange(metricLocation(metric, location))}
                    className={`block w-full border-b border-dp-subtle px-4 py-3 text-left transition last:border-b-0 ${
                      selected ? "bg-dp-mist-soft" : "hover:bg-dp-elevated/60"
                    }`}
                  >
                    <span className="block truncate font-mono text-xs font-medium text-dp-heading">
                      {metric.name}
                    </span>
                    <span className="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-dp-secondary">
                      <span>{metric.kind}</span>
                      <span aria-hidden="true">·</span>
                      <span>{metric.type}</span>
                      <span aria-hidden="true">·</span>
                      <span>{metric.unit || "unitless"}</span>
                    </span>
                    <span className="mt-2 block truncate text-[11px] text-dp-muted">
                      Last seen {formatTimestamp(metric.last_seen)} · {metric.services.length} service
                      {metric.services.length === 1 ? "" : "s"}
                    </span>
                    <span className="mt-1.5 block truncate text-[10px] text-dp-accent-ink">
                      {metric.valid_operations.map(operationLabel).join(" · ")}
                    </span>
                    {metric.truncated && (
                      <span className="mt-1 block text-[10px] text-dp-warn-ink">
                        Metadata abbreviated
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </aside>

        <div className="min-w-0 space-y-4">
          {!location.metric ? (
            <EmptyPanel
              icon={<SlidersHorizontal className="h-5 w-5 text-dp-muted" />}
              title="Choose a metric"
              description="Select one catalog entry to configure its operation, dimensions, and time series."
            />
          ) : !selectedMetric && discoveryLoading ? (
            <EmptyPanel title="Opening selected metric" description="Resolving its stored shape…" loading />
          ) : !selectedMetric ? (
            <EmptyPanel
              icon={<Database className="h-5 w-5 text-dp-muted" />}
              title="Selected metric is not in this range"
              description="The shared metric shape was not found with the current filters and time window."
            />
          ) : (
            <>
              <MetricConfiguration
                metric={selectedMetric}
                location={location}
                onChange={onLocationChange}
              />
              <QueryPanel
                metric={selectedMetric}
                location={location}
                result={result}
                loading={queryLoading}
                error={queryError}
                onRetry={() => setRevision((value) => value + 1)}
              />
            </>
          )}
        </div>
      </div>
    </section>
  );
}

function MetricConfiguration({
  metric,
  location,
  onChange,
}: {
  metric: MetricMetadata;
  location: MetricLocation;
  onChange: (location: MetricLocation) => void;
}) {
  function changeFilter(index: number, filter: MetricDimensionFilter) {
    const filters = [...location.filters];
    filters[index] = filter;
    onChange({ ...location, filters: filters.filter((item) => item.key && item.value) });
  }

  const dimensionKeys = metric.dimension_keys;
  return (
    <div className="min-w-0 rounded-xl border border-dp-subtle bg-dp-surface p-4">
      <div className="flex min-w-0 flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="truncate font-mono text-sm font-semibold text-dp-heading">{metric.name}</h2>
          <p className="mt-1 font-mono text-[10px] text-dp-secondary">
            {metric.kind} · stored {metric.type} · {metric.unit || "unitless"}
            {metric.temporality ? ` · ${metric.temporality}` : ""}
            {metric.monotonic == null ? "" : ` · monotonic ${metric.monotonic}`}
          </p>
        </div>
        <span className="rounded-md border border-dp-subtle bg-dp-inset px-2 py-1 font-mono text-[10px] text-dp-muted">
          {formatTimestamp(metric.last_seen)}
        </span>
      </div>

      <div className="mt-4 grid min-w-0 gap-3 sm:grid-cols-2">
        <label className="grid gap-1 text-xs text-dp-secondary">
          Operation
          <select
            className={fieldClass}
            value={location.operation}
            onChange={(event) =>
              onChange({ ...location, operation: event.target.value as MetricOperation })
            }
          >
            {metric.valid_operations.map((operation) => (
              <option key={operation} value={operation}>{operationLabel(operation)}</option>
            ))}
          </select>
        </label>
        <label className="grid gap-1 text-xs text-dp-secondary">
          Group series by
          <select
            className={fieldClass}
            value={location.groupBy}
            onChange={(event) => onChange({ ...location, groupBy: event.target.value })}
          >
            <option value="">Metric / one total</option>
            <option value="service_name">Service</option>
            {dimensionKeys.map((key) => <option key={key}>{key}</option>)}
          </select>
        </label>
      </div>

      <div className="mt-4 border-t border-dp-subtle pt-3">
        <div className="mb-2 flex items-center justify-between gap-3">
          <p className="text-xs font-medium text-dp-secondary">Dimension filters</p>
          {location.filters.length < 3 && (
            <button
              type="button"
              className="text-xs font-medium text-dp-accent-ink underline"
              onClick={() => {
                const key = dimensionKeys.find(
                  (candidate) => !location.filters.some((filter) => filter.key === candidate),
                );
                if (key && metric.dimension_values[key]?.[0]) {
                  onChange({
                    ...location,
                    filters: [...location.filters, { key, value: metric.dimension_values[key][0] }],
                  });
                }
              }}
              disabled={!dimensionKeys.length}
            >
              Add filter
            </button>
          )}
        </div>
        {dimensionKeys.length === 0 ? (
          <p className="text-xs text-dp-muted">This metric has no ordinary dimensions in this window.</p>
        ) : location.filters.length === 0 ? (
          <p className="text-xs text-dp-muted">No dimension filters. All metric streams are included.</p>
        ) : (
          <div className="space-y-2">
            {location.filters.map((filter, index) => (
              <div key={`${filter.key}-${index}`} className="grid min-w-0 gap-2 sm:grid-cols-[1fr_1fr_auto]">
                <select
                  aria-label={`Dimension ${index + 1}`}
                  className={fieldClass}
                  value={filter.key}
                  onChange={(event) => {
                    const key = event.target.value;
                    changeFilter(index, { key, value: metric.dimension_values[key]?.[0] ?? "" });
                  }}
                >
                  {dimensionKeys.map((key) => <option key={key}>{key}</option>)}
                </select>
                <select
                  aria-label={`Value for ${filter.key}`}
                  className={fieldClass}
                  value={filter.value}
                  onChange={(event) => changeFilter(index, { ...filter, value: event.target.value })}
                >
                  {(metric.dimension_values[filter.key] ?? []).map((value) => (
                    <option key={value}>{value}</option>
                  ))}
                </select>
                <button
                  type="button"
                  className={secondaryButton}
                  aria-label={`Remove ${filter.key} filter`}
                  onClick={() =>
                    onChange({ ...location, filters: location.filters.filter((_, at) => at !== index) })
                  }
                >
                  Remove
                </button>
              </div>
            ))}
          </div>
        )}
      </div>
      {metric.truncated && (
        <p className="mt-3 rounded-md border border-dp-warn-border bg-dp-warn-bg px-3 py-2 text-xs text-dp-warn-ink">
          Discovery metadata was abbreviated: some services or dimension values may not be listed.
        </p>
      )}
    </div>
  );
}

function QueryPanel({
  metric,
  location,
  result,
  loading,
  error,
  onRetry,
}: {
  metric: MetricMetadata;
  location: MetricLocation;
  result: MetricTimeseriesResponse | null;
  loading: boolean;
  error: MetricRequestError | null;
  onRetry: () => void;
}) {
  if (error) {
    const broad = error.status === 422;
    return (
      <div className="rounded-xl border border-dp-err-border bg-dp-err-bg p-5">
        <h2 className="text-sm font-semibold text-dp-err-ink">
          {broad ? "Query is too broad" : "Metric series could not be loaded"}
        </h2>
        <p className="mt-1 text-xs leading-relaxed text-dp-err-ink">{error.message}</p>
        <button type="button" className={`${secondaryButton} mt-3`} onClick={onRetry}>Retry</button>
      </div>
    );
  }
  if (loading || !result) {
    return (
      <div role="status" className="flex min-h-72 items-center justify-center gap-2 rounded-xl border border-dp-subtle bg-dp-surface text-sm text-dp-secondary">
        <RefreshCw className="h-4 w-4 animate-spin" />
        Loading metric series…
      </div>
    );
  }
  if (result.series.length === 0 || result.timestamps.length === 0) {
    return (
      <EmptyPanel
        icon={<Activity className="h-5 w-5 text-dp-muted" />}
        title="No points match this query"
        description="Try a wider window, another service, or fewer dimension filters."
      />
    );
  }

  const data = [
    result.timestamps,
    ...result.series.map((series) => series.values),
  ] as [number[], ...Array<Array<number | null>>];
  const chartSeries = result.series.map((series, index) => ({
    label: series.name,
    token: seriesTokens[index % seriesTokens.length],
  }));
  const unit = displayMetricUnit(metric, location.operation);
  return (
    <div className="min-w-0 space-y-3">
      <TimeSeriesChart
        title={operationLabel(location.operation as MetricOperation)}
        subtitle={`${metric.name} · ${seriesGrouplabel(location)} · UTC`}
        data={data}
        series={chartSeries}
        unit={unit}
        height={300}
      />
      {result.truncated && (
        <p role="status" className="rounded-md border border-dp-warn-border bg-dp-warn-bg px-3 py-2 text-xs text-dp-warn-ink">
          Showing the 10 highest-ranked series. Narrow the window or add filters to see the rest.
        </p>
      )}
      {result.notices?.map((notice) => (
        <p key={notice} role="note" className="rounded-md border border-dp-warn-border bg-dp-warn-bg px-3 py-2 text-xs text-dp-warn-ink">
          {notice}
        </p>
      ))}
      <PointTable result={result} unit={unit} />
    </div>
  );
}

function PointTable({ result, unit }: { result: MetricTimeseriesResponse; unit: string }) {
  return (
    <details className="overflow-hidden rounded-xl border border-dp-subtle bg-dp-surface">
      <summary className="cursor-pointer px-4 py-3 text-sm font-medium text-dp-secondary focus:outline-none focus:ring-2 focus:ring-inset focus:ring-dp-focus">
        Accessible point values
        <ChevronDown className="ml-1 inline h-3.5 w-3.5" />
      </summary>
      <div className="overflow-x-auto border-t border-dp-subtle">
        <table className="w-full min-w-max border-collapse text-left text-xs">
          <caption className="sr-only">Metric point values by UTC timestamp, gaps are marked missing</caption>
          <thead className="bg-dp-inset font-mono text-[10px] uppercase tracking-[0.06em] text-dp-muted">
            <tr>
              <th className="px-3 py-2">UTC time</th>
              {result.series.map((series) => <th key={series.name} className="px-3 py-2">{series.name} ({unit})</th>)}
            </tr>
          </thead>
          <tbody>
            {result.timestamps.map((timestamp, index) => (
              <tr key={timestamp} className="border-t border-dp-subtle text-dp-secondary">
                <th className="whitespace-nowrap px-3 py-2 font-mono font-normal tabular-nums">
                  {new Date(timestamp * 1000).toISOString()}
                </th>
                {result.series.map((series) => (
                  <td key={series.name} className="px-3 py-2 font-mono tabular-nums">
                    {series.values[index] == null ? (
                      <span><span aria-hidden="true">—</span><span className="sr-only">No point</span></span>
                    ) : formatNumber(series.values[index] as number)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </details>
  );
}

function CompactState({
  title,
  description,
  action,
  onAction,
}: {
  title: string;
  description: string;
  action: string;
  onAction: () => void;
}) {
  return (
    <div className="px-5 py-10 text-center">
      <h3 className="text-sm font-medium text-dp-primary">{title}</h3>
      <p className="mt-1 text-xs leading-relaxed text-dp-secondary">{description}</p>
      <button type="button" className={`${secondaryButton} mt-3`} onClick={onAction}>{action}</button>
    </div>
  );
}

function EmptyPanel({
  title,
  description,
  icon,
  loading = false,
}: {
  title: string;
  description: string;
  icon?: React.ReactNode;
  loading?: boolean;
}) {
  return (
    <div className="flex min-h-72 flex-col items-center justify-center rounded-xl border border-dp-subtle bg-dp-surface px-6 py-10 text-center">
      {loading ? <RefreshCw className="h-5 w-5 animate-spin text-dp-muted" /> : icon}
      <h2 className="mt-3 text-sm font-medium text-dp-primary">{title}</h2>
      <p className="mt-1 max-w-md text-xs leading-relaxed text-dp-secondary">{description}</p>
    </div>
  );
}

function seriesGrouplabel(location: MetricLocation) {
  if (location.groupBy) return `grouped by ${location.groupBy}`;
  if (location.service) return location.service;
  return "all matching series";
}

function formatTimestamp(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toISOString().replace(".000Z", "Z");
}

function formatNumber(value: number) {
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 6 }).format(value);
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
