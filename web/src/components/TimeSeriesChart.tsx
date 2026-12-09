import { useEffect, useRef } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";

export interface SeriesConfig {
  label: string;
  stroke: string;
  fill?: string;
  width?: number;
}

interface TimeSeriesChartProps {
  title: string;
  subtitle?: string;
  /** Columnar uPlot data: [unixSeconds[], ...seriesValues[]] */
  data: uPlot.AlignedData;
  series: SeriesConfig[];
  height?: number;
  unit?: string;
}

export function TimeSeriesChart({
  title,
  subtitle,
  data,
  series,
  height = 240,
  unit = "",
}: TimeSeriesChartProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const plotRef = useRef<uPlot | null>(null);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    const opts: uPlot.Options = {
      width: el.clientWidth || 600,
      height,
      padding: [12, 12, 0, 0],
      cursor: {
        drag: { x: true, y: false },
      },
      scales: {
        x: { time: true },
      },
      axes: [
        {
          stroke: "#71717a",
          grid: { stroke: "rgba(63, 63, 70, 0.45)", width: 1 },
          ticks: { stroke: "rgba(63, 63, 70, 0.45)", width: 1 },
        },
        {
          stroke: "#71717a",
          grid: { stroke: "rgba(63, 63, 70, 0.45)", width: 1 },
          ticks: { stroke: "rgba(63, 63, 70, 0.45)", width: 1 },
          values: (_u, vals) => vals.map((v) => `${v}${unit}`),
        },
      ],
      series: [
        {},
        ...series.map((s) => ({
          label: s.label,
          stroke: s.stroke,
          fill: s.fill,
          width: s.width ?? 2,
        })),
      ],
    };

    const plot = new uPlot(opts, data, el);
    plotRef.current = plot;

    const observer = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const nextWidth = Math.floor(entry.contentRect.width);
        if (nextWidth > 0 && plotRef.current) {
          plotRef.current.setSize({ width: nextWidth, height });
        }
      }
    });
    observer.observe(el);

    return () => {
      observer.disconnect();
      plot.destroy();
      plotRef.current = null;
    };
  }, [data, series, height, unit]);

  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/70 p-4">
      <div className="mb-3 flex items-baseline justify-between">
        <div>
          <h3 className="text-sm font-medium text-zinc-100">{title}</h3>
          {subtitle && <p className="text-xs text-zinc-400">{subtitle}</p>}
        </div>
        <span className="rounded bg-zinc-800 px-2 py-0.5 font-mono text-[11px] text-zinc-400">
          uPlot canvas
        </span>
      </div>
      <div ref={containerRef} className="w-full" />
    </div>
  );
}
