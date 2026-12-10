export function Logs() {
  return (
    <div className="space-y-4">
      <div>
        <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-mist-ink">
          04 // Structured Logs
        </p>
        <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">
          Logs Stream
        </h1>
      </div>

      <div className="rounded-xl border border-dp-subtle bg-dp-surface p-6 shadow-[0_1px_2px_rgba(38,45,58,0.04)] dark:shadow-none">
        <p className="text-sm leading-relaxed text-dp-secondary">
          Skeleton view for{" "}
          <code className="rounded border border-dp-subtle bg-dp-inset px-1.5 py-0.5 font-mono text-xs text-dp-accent-ink">
            GET /api/v1/logs
          </code>
          . Will query hot DuckDB logs and federated historical Parquet partitions.
        </p>
        <div className="mt-4 flex flex-wrap gap-2 font-mono text-[11px] text-dp-mist-ink">
          <span className="rounded-md border border-dp-subtle bg-dp-inset px-2.5 py-1">
            Hot DuckDB Logs
          </span>
          <span className="rounded-md border border-dp-subtle bg-dp-inset px-2.5 py-1">
            Federated Parquet Partitions
          </span>
        </div>
      </div>
    </div>
  );
}
