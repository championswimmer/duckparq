export function Traces() {
  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-6">
      <h2 className="text-base font-semibold text-zinc-100">Traces Explorer</h2>
      <p className="mt-1 text-sm text-zinc-400">
        Skeleton view for <code className="text-amber-300">GET /api/v1/traces</code>. Next phase
        will render span waterfalls and service latency distributions from DuckDB + Parquet.
      </p>
    </div>
  );
}
