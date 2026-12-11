import { useEffect, useRef } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { useTheme } from "../lib/theme";
import {
  type ChartSeriesToken,
  readChartChrome,
  readChartSeriesColor,
  resolveCssColor,
} from "../lib/tokens";

export type { ChartSeriesToken };

export interface SeriesConfig {
  label: string;
  token?: ChartSeriesToken;
  stroke?: string;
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
  framed?: boolean;
}

export function TimeSeriesChart({
  title,
  subtitle,
  data,
  series,
  height = 240,
  unit = "",
  framed = true,
}: TimeSeriesChartProps) {
  const { theme } = useTheme();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const plotRef = useRef<uPlot | null>(null);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    const chrome = readChartChrome();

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
          stroke: chrome.axisStroke,
          font: chrome.axisFont,
          grid: { stroke: chrome.gridStroke, width: 1 },
          ticks: { stroke: chrome.tickStroke, width: 1 },
        },
        {
          stroke: chrome.axisStroke,
          font: chrome.axisFont,
          grid: { stroke: chrome.gridStroke, width: 1 },
          ticks: { stroke: chrome.tickStroke, width: 1 },
          values: (_u, vals) => vals.map((v) => `${v}${unit}`),
        },
      ],
      series: [
        {},
        ...series.map((s) => {
          const palette = readChartSeriesColor(s.token ?? "butter");
          return {
            label: s.label,
            stroke: s.stroke ? resolveCssColor(s.stroke) : palette.stroke,
            fill: s.fill ? resolveCssColor(s.fill) : palette.fill,
            width: s.width ?? 2,
          };
        }),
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
  }, [data, series, height, unit, theme]);

  return (
    <div className={framed ? "dp-card p-5" : undefined}>
      {framed && (
        <div className="mb-3 flex items-baseline justify-between gap-3">
          <div>
            <h3 className="text-sm font-semibold tracking-tight text-dp-heading">{title}</h3>
            {subtitle && <p className="mt-0.5 text-xs text-dp-muted">{subtitle}</p>}
          </div>
          <span className="shrink-0 rounded-md border border-dp-subtle bg-dp-inset px-2 py-0.5 font-mono text-[11px] text-dp-mist-ink">
            uPlot · {unit || "series"}
          </span>
        </div>
      )}
      <div ref={containerRef} className="w-full" />
    </div>
  );
}
