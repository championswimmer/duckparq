export function Metrics() {
  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-6">
      <h2 className="text-base font-semibold text-zinc-100">Metrics Explorer</h2>
      <p className="mt-1 text-sm text-zinc-400">
        Skeleton view for <code className="text-amber-300">GET /api/v1/metrics</code>. Supports
        OTLP metrics and DogStatsD / Datadog counters, gauges, and histograms.
      </p>
    </div>
  );
}
