import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { BarChart3, RefreshCw } from "lucide-react";
import {
  type DashboardRange,
  type QueryResult,
  type SingleResult,
  type TimeseriesResult,
  type TopResult,
  type WidgetInput,
  queryWidget,
} from "../lib/dashboards";
import { fetchServices } from "../lib/tags";
import { CHART_SERIES_TOKENS } from "../lib/tokens";
import { TimeSeriesChart } from "./TimeSeriesChart";

interface Props {
  input: WidgetInput;
  range: DashboardRange;
  tags: Record<string, string>;
  revision?: number;
  actions?: ReactNode;
  onServices: () => void;
}

export function WidgetRenderer({ input, range, tags, revision = 0, actions, onServices }: Props) {
  const [result, setResult] = useState<QueryResult | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [retry, setRetry] = useState(0);
  const [noServices, setNoServices] = useState(false);
  const requestSeq = useRef(0);
  const previousRequest = useRef<{ revision: number; retry: number } | null>(null);
  const tagKey = JSON.stringify(tags);
  const inputKey = JSON.stringify(input);

  useEffect(() => {
    const controller = new AbortController();
    const sequence = ++requestSeq.current;
    const force =
      previousRequest.current !== null &&
      (previousRequest.current.revision !== revision ||
        previousRequest.current.retry !== retry);
    previousRequest.current = { revision, retry };
    setLoading(true);
    setError("");
    setNoServices(false);
    queryWidget(input, range, tags, controller.signal)
      .then((data) => {
        if (controller.signal.aborted || sequence !== requestSeq.current) return;
        setResult(data);
        setLoading(false);
        if (hasData(input, data) || !Object.keys(tags).length) return;
        try {
          const params = new URLSearchParams();
          for (const [axis, value] of Object.entries(tags)) params.append("tag", `${axis}:${value}`);
          void fetchServices(params, controller.signal, {
            force,
            generation: `${revision}:${retry}`,
          })
            .then((services) => {
              if (!controller.signal.aborted && sequence === requestSeq.current) {
                setNoServices(services.length === 0);
              }
            })
            .catch(() => {
              // The empty result remains useful if the secondary diagnostic request fails.
            });
        } catch {
          // The empty result remains useful if the secondary diagnostic request fails.
        }
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted && sequence === requestSeq.current) {
          setError(err.message);
          setLoading(false);
        }
      });
    return () => controller.abort();
  }, [inputKey, range, tagKey, revision, retry]);

  return (
    <div className="dp-card flex h-full min-h-64 flex-col p-4">
      <div className="mb-3 flex items-start justify-between gap-3 border-b border-dp-subtle pb-2.5">
        <div className="min-w-0">
          <h2 className="truncate text-sm font-semibold text-dp-heading">{input.title}</h2>
          <p className="mt-0.5 font-mono text-[10px] uppercase tracking-[0.08em] text-dp-muted">
            {input.query.signal} · {input.query.operation ?? input.query.agg} · {range}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-1">{actions}</div>
      </div>

      {loading ? (
        <div className="flex flex-1 items-center justify-center gap-2 text-sm text-dp-secondary" role="status">
          <RefreshCw className="h-4 w-4 animate-spin" />
          Loading widget…
        </div>
      ) : error ? (
        <ErrorState message={error} retry={() => setRetry((value) => value + 1)} />
      ) : !result || !hasData(input, result) ? (
        <EmptyState noServices={noServices} onServices={onServices} />
      ) : input.kind === "line" ? (
        <LineWidget title={input.title} result={result as TimeseriesResult} />
      ) : input.kind === "stat" ? (
        <StatWidget result={result as SingleResult} />
      ) : (
        <TableWidget result={result as TopResult} />
      )}
      {result && result.notices && result.notices.length > 0 && (
        <div role="status" className="dp-alert-warn mt-3 space-y-1">
          {result.notices.map((notice) => (
            <p key={notice}>{notice}</p>
          ))}
        </div>
      )}
    </div>
  );
}

function hasData(input: WidgetInput, result: QueryResult) {
  if (input.kind === "line") return (result as TimeseriesResult).series.length > 0;
  if (input.kind === "table") return (result as TopResult).rows.length > 0;
  return (result as SingleResult).value != null;
}

function LineWidget({ title, result }: { title: string; result: TimeseriesResult }) {
  const data = useMemo(
    () => [result.timestamps, ...result.series.map((series) => series.values)] as [number[], ...(Array<number | null>)[]],
    [result],
  );
  const series = useMemo(
    () =>
      result.series.map((item, index) => ({
        label: item.name,
        token:
          item.name === "(untagged)"
            ? ("muted" as const)
            : CHART_SERIES_TOKENS[index % CHART_SERIES_TOKENS.length],
      })),
    [result.series],
  );
  return (
    <div className="-mx-2 min-w-0 flex-1">
      <TimeSeriesChart title={title} data={data} series={series} framed={false} height={210} />
      {result.truncated && <p className="mt-1 px-2 text-xs text-dp-muted">Showing top 10 series.</p>}
    </div>
  );
}

function StatWidget({ result }: { result: SingleResult }) {
  const value = result.value ?? 0;
  const delta = result.delta ?? 0;
  const previous = result.previous;
  const percent = previous && previous !== 0 ? (delta / Math.abs(previous)) * 100 : null;
  return (
    <div className="flex flex-1 flex-col items-center justify-center py-6 text-center">
      <p className="font-mono text-4xl font-semibold tracking-tight tabular-nums text-dp-heading">
        {formatNumber(value)}
        {result.unit && (
          <span className="ml-1.5 text-sm font-normal text-dp-muted">{result.unit}</span>
        )}
      </p>
      <p className="mt-2 font-mono text-xs tabular-nums text-dp-secondary">
        {result.delta == null
          ? "No previous period"
          : `${delta >= 0 ? "+" : ""}${formatNumber(percent ?? delta)}${percent != null ? "%" : ""} vs previous period`}
      </p>
    </div>
  );
}

function TableWidget({ result }: { result: TopResult }) {
  const max = Math.max(...result.rows.map((row) => Math.abs(row.value)), 1);
  return (
    <div className="min-w-0 flex-1">
      <div className="space-y-2">
        {result.rows.map((row) => (
          <div key={row.name} className="space-y-1">
            <div className="flex items-center justify-between gap-3 text-xs">
              <span className={`truncate ${row.name === "(untagged)" ? "text-dp-muted" : "text-dp-primary"}`}>
                {row.name}
              </span>
              <span className="font-mono tabular-nums text-dp-secondary">
                {formatNumber(row.value)}
                {result.unit && <span className="ml-1 text-dp-muted">{result.unit}</span>}
              </span>
            </div>
            <div className="h-1.5 overflow-hidden rounded-[2px] bg-dp-inset">
              <div
                className={row.name === "(untagged)" ? "h-full bg-dp-muted" : "h-full bg-dp-mist-ink"}
                style={{ width: `${Math.max(2, (Math.abs(row.value) / max) * 100)}%` }}
              />
            </div>
          </div>
        ))}
      </div>
      {result.truncated && <p className="mt-3 text-xs text-dp-muted">Showing top 10 rows.</p>}
    </div>
  );
}

function EmptyState({ noServices, onServices }: { noServices: boolean; onServices: () => void }) {
  return (
    <div className="flex flex-1 flex-col items-center justify-center px-4 py-8 text-center">
      <BarChart3 className="h-5 w-5 text-dp-muted" />
      <p className="mt-3 text-sm font-medium text-dp-primary">
        {noServices ? "No services match these tags" : "No data in this range"}
      </p>
      <p className="mt-1 max-w-sm text-xs text-dp-secondary">
        {noServices
          ? "Tag a service to bring matching telemetry into this dashboard."
          : "Try a wider time range or send telemetry with this signal name."}
      </p>
      {noServices && (
        <button type="button" onClick={onServices} className="mt-3 text-xs font-medium text-dp-accent-ink underline">
          Open Services
        </button>
      )}
    </div>
  );
}

function ErrorState({ message, retry }: { message: string; retry: () => void }) {
  return (
    <div className="flex flex-1 flex-col items-center justify-center text-center">
      <p className="max-w-md text-sm text-dp-err-ink">{message}</p>
      <button
        type="button"
        onClick={retry}
        className="dp-btn-secondary mt-3"
      >
        Retry
      </button>
    </div>
  );
}

function formatNumber(value: number) {
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2, notation: Math.abs(value) >= 10000 ? "compact" : "standard" }).format(value);
}
