import { useMemo } from "react";
import type uPlot from "uplot";
import { TimeSeriesChart } from "../components/TimeSeriesChart";

function generateDemoSeries(points: number): {
  latencyData: uPlot.AlignedData;
  throughputData: uPlot.AlignedData;
} {
  const now = Math.floor(Date.now() / 1000);
  const ts = new Array<number>(points);
  const p50 = new Array<number>(points);
  const p95 = new Array<number>(points);
  const reqRate = new Array<number>(points);
  const errRate = new Array<number>(points);

  for (let i = 0; i < points; i++) {
    ts[i] = now - (points - 1 - i) * 30;
    const wave = Math.sin(i / 8) * 6 + Math.cos(i / 3) * 2.5;
    p50[i] = Math.max(4, Number((18 + wave).toFixed(1)));
    p95[i] = Math.max(12, Number((52 + wave * 2.4).toFixed(1)));
    reqRate[i] = Math.max(5, Math.round(120 + Math.sin(i / 6) * 35));
    errRate[i] = Math.max(0, Math.round(2 + Math.sin(i / 4) * 2));
  }

  return {
    latencyData: [ts, p50, p95],
    throughputData: [ts, reqRate, errRate],
  };
}

export function Overview() {
  const { latencyData, throughputData } = useMemo(() => generateDemoSeries(120), []);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="dp-eyebrow">
            01 // Telemetry Overview
          </p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">
            Storage &amp; Ingest Summary
          </h1>
        </div>
        <span className="rounded-full border border-dp-subtle bg-dp-surface px-2.5 py-1 font-mono text-[11px] text-dp-secondary">
          Demo dataset · 30s bucket
        </span>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <StatCard
          label="Buffered / Hot Tier"
          value="DuckDB"
          hint="In-memory -> local .duckdb"
          dotClass="bg-dp-accent"
        />
        <StatCard
          label="Cold Archive"
          value="Parquet / S3"
          hint="Tigris · R2 · S3 · MinIO"
          dotClass="bg-dp-mist-ink"
        />
        <StatCard
          label="Ingest Protocols"
          value="OTLP + DD"
          hint="4317/4318 · 8126 · 8125"
          dotClass="bg-dp-ok"
        />
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <TimeSeriesChart
          title="Span Duration (Demo Skeleton)"
          subtitle="p50 / p95 latency across services"
          data={latencyData}
          unit="ms"
          series={[
            { label: "p50", token: "butter" },
            { label: "p95", token: "ochre" },
          ]}
        />
        <TimeSeriesChart
          title="Request & Error Rate (Demo Skeleton)"
          subtitle="Spans ingested per 30s bucket"
          data={throughputData}
          unit="/s"
          series={[
            { label: "requests", token: "mist" },
            { label: "errors", token: "error" },
          ]}
        />
      </div>

      <div className="dp-card flex flex-wrap items-center gap-2.5 px-4 py-3 font-mono text-xs text-dp-heading">
        <span className="dp-eyebrow mr-1">
          Pipeline
        </span>
        <span>OTel / Datadog</span>
        <span aria-hidden="true" className="text-dp-mist-ink">
          -&gt;
        </span>
        <span>Go + DuckDB (hot)</span>
        <span aria-hidden="true" className="text-dp-mist-ink">
          -&gt;
        </span>
        <span>Parquet on S3 (cold)</span>
        <span aria-hidden="true" className="text-dp-mist-ink">
          -&gt;
        </span>
        <span>uPlot UI</span>
      </div>
    </div>
  );
}

function StatCard({
  label,
  value,
  hint,
  dotClass,
}: {
  label: string;
  value: string;
  hint: string;
  dotClass: string;
}) {
  return (
    <div className="dp-card p-5">
      <div className="flex items-center justify-between gap-2">
        <p className="dp-label">
          {label}
        </p>
        <span className={`h-2 w-2 rounded-full ${dotClass}`} aria-hidden="true" />
      </div>
      <p className="mt-2 text-2xl font-semibold tracking-tight tabular-nums text-dp-heading">
        {value}
      </p>
      <p className="mt-1.5 font-mono text-xs text-dp-secondary">{hint}</p>
    </div>
  );
}
