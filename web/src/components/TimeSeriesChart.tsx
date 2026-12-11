import { useEffect, useRef } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { type Theme, useTheme } from "../lib/theme";

export type ChartSeriesToken =
  | "butter"
  | "mist"
  | "ochre"
  | "error"
  | "success"
  | "lavender";

interface ThemeSeriesColors {
  stroke: string;
  fill: string;
}

const CHART_SERIES_PALETTE: Record<
  ChartSeriesToken,
  Record<Theme, ThemeSeriesColors>
> = {
  butter: {
    dark: { stroke: "#E5D4A0", fill: "rgba(229, 212, 160, 0.12)" },
    light: { stroke: "#A68635", fill: "rgba(229, 212, 160, 0.28)" },
  },
  mist: {
    dark: { stroke: "#7697B2", fill: "rgba(118, 151, 178, 0.14)" },
    light: { stroke: "#527694", fill: "rgba(118, 151, 178, 0.18)" },
  },
  ochre: {
    dark: { stroke: "#D9A773", fill: "rgba(217, 167, 115, 0.10)" },
    light: { stroke: "#B86B35", fill: "rgba(184, 107, 53, 0.12)" },
  },
  error: {
    dark: { stroke: "#E08B86", fill: "rgba(224, 139, 134, 0.12)" },
    light: { stroke: "#B54B45", fill: "rgba(181, 75, 69, 0.12)" },
  },
  success: {
    dark: { stroke: "#94BFA7", fill: "rgba(148, 191, 167, 0.10)" },
    light: { stroke: "#3D7A5B", fill: "rgba(61, 122, 91, 0.12)" },
  },
  lavender: {
    dark: { stroke: "#A89EC9", fill: "rgba(168, 158, 201, 0.10)" },
    light: { stroke: "#6B6094", fill: "rgba(107, 96, 148, 0.12)" },
  },
};

const CHART_CHROME: Record<
  Theme,
  { axisStroke: string; gridStroke: string; tickStroke: string }
> = {
  dark: {
    axisStroke: "#8AA4BC",
    gridStroke: "rgba(118, 151, 178, 0.14)",
    tickStroke: "rgba(118, 151, 178, 0.24)",
  },
  light: {
    axisStroke: "#5C7085",
    gridStroke: "rgba(38, 45, 58, 0.08)",
    tickStroke: "rgba(38, 45, 58, 0.16)",
  },
};

const AXIS_FONT = "11px 'IBM Plex Mono', ui-monospace, monospace";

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

    const chrome = CHART_CHROME[theme];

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
          font: AXIS_FONT,
          grid: { stroke: chrome.gridStroke, width: 1 },
          ticks: { stroke: chrome.tickStroke, width: 1 },
        },
        {
          stroke: chrome.axisStroke,
          font: AXIS_FONT,
          grid: { stroke: chrome.gridStroke, width: 1 },
          ticks: { stroke: chrome.tickStroke, width: 1 },
          values: (_u, vals) => vals.map((v) => `${v}${unit}`),
        },
      ],
      series: [
        {},
        ...series.map((s) => {
          const palette = s.token ? CHART_SERIES_PALETTE[s.token][theme] : null;
          return {
            label: s.label,
            stroke: s.stroke ?? palette?.stroke ?? CHART_SERIES_PALETTE.butter[theme].stroke,
            fill: s.fill ?? palette?.fill,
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
    <div className={framed ? "rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(38,45,58,0.04)] dark:shadow-none" : undefined}>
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
