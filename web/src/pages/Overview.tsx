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
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <StatCard label="Buffered / Hot Tier" value="DuckDB" hint="In-memory -> local .duckdb" />
        <StatCard label="Cold Archive" value="Parquet / S3" hint="Tigris · R2 · S3 · MinIO" />
        <StatCard label="Ingest Protocols" value="OTLP + DD" hint="4317/4318 · 8126 · 8125" />
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <TimeSeriesChart
          title="Span Duration (Demo Skeleton)"
          subtitle="p50 / p95 latency across services"
          data={latencyData}
          unit="ms"
          series={[
            { label: "p50", stroke: "#facc15", fill: "rgba(250, 204, 21, 0.08)" },
            { label: "p95", stroke: "#f97316", fill: "rgba(249, 115, 22, 0.06)" },
          ]}
        />
        <TimeSeriesChart
          title="Request & Error Rate (Demo Skeleton)"
          subtitle="Spans ingested per 30s bucket"
          data={throughputData}
          unit="/s"
          series={[
            { label: "requests", stroke: "#38bdf8", fill: "rgba(56, 189, 248, 0.08)" },
            { label: "errors", stroke: "#fb7185", fill: "rgba(251, 113, 133, 0.08)" },
          ]}
        />
      </div>
    </div>
  );
}

function StatCard({ label, value, hint }: { label: string; value: string; hint: string }) {
  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-4">
      <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">{label}</p>
      <p className="mt-1 text-2xl font-semibold text-zinc-100">{value}</p>
      <p className="mt-1 text-xs text-zinc-500">{hint}</p>
    </div>
  );
}
