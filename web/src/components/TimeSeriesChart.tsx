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
    dark: { stroke: "#F0C654", fill: "rgba(240, 198, 84, 0.16)" },
    light: { stroke: "#C2820A", fill: "rgba(240, 198, 84, 0.22)" },
  },
  mist: {
    dark: { stroke: "#5EA6DE", fill: "rgba(94, 166, 222, 0.16)" },
    light: { stroke: "#1F6CA8", fill: "rgba(31, 108, 168, 0.15)" },
  },
  ochre: {
    dark: { stroke: "#F2994A", fill: "rgba(242, 153, 74, 0.13)" },
    light: { stroke: "#D4621A", fill: "rgba(212, 98, 26, 0.13)" },
  },
  error: {
    dark: { stroke: "#F0645E", fill: "rgba(240, 100, 94, 0.14)" },
    light: { stroke: "#D13834", fill: "rgba(209, 56, 52, 0.12)" },
  },
  success: {
    dark: { stroke: "#34C77B", fill: "rgba(52, 199, 123, 0.13)" },
    light: { stroke: "#168A53", fill: "rgba(22, 138, 83, 0.12)" },
  },
  lavender: {
    dark: { stroke: "#A78BFA", fill: "rgba(167, 139, 250, 0.13)" },
    light: { stroke: "#6D4DC7", fill: "rgba(109, 77, 199, 0.12)" },
  },
};

const CHART_CHROME: Record<
  Theme,
  { axisStroke: string; gridStroke: string; tickStroke: string }
> = {
  dark: {
    axisStroke: "#8DA4BF",
    gridStroke: "rgba(122, 179, 224, 0.14)",
    tickStroke: "rgba(122, 179, 224, 0.28)",
  },
  light: {
    axisStroke: "#4C5F78",
    gridStroke: "rgba(28, 37, 52, 0.09)",
    tickStroke: "rgba(28, 37, 52, 0.20)",
  },
};

const AXIS_FONT = "11px 'Red Hat Mono', ui-monospace, monospace";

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
    <div className={framed ? "rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none" : undefined}>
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
