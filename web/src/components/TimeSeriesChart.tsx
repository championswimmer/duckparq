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

const COMPACT_UNITS: ReadonlyArray<readonly [threshold: number, divisor: number, suffix: string]> = [
  [1e12, 1e12, "T"],
  [1e9, 1e9, "G"],
  [1e6, 1e6, "M"],
  [1e4, 1e3, "K"],
];
const tickNumberFormat = new Intl.NumberFormat("en-US", { maximumFractionDigits: 6 });

export function axisUnitSuffix(unit: string): string {
  const trimmed = unit.trim();
  if (
    !trimmed ||
    trimmed.toLowerCase() === "unitless" ||
    trimmed === "1" ||
    trimmed.includes("{") ||
    trimmed.includes("}") ||
    trimmed.length > 4
  ) {
    return "";
  }
  return trimmed;
}

export function formatYAxisValue(value: number | null, unit: string): string {
  if (value == null || !Number.isFinite(value)) return "";
  let formatted: string;
  if (value === 0) {
    formatted = "0";
  } else {
    const abs = Math.abs(value);
    const compact = COMPACT_UNITS.find(([threshold]) => abs >= threshold);
    if (compact) {
      const [, divisor, suffix] = compact;
      formatted = `${Number((value / divisor).toFixed(2))}${suffix}`;
    } else if (abs < 1e-4) {
      formatted = value.toExponential(1).replace(/\.0+e/, "e");
    } else {
      formatted = tickNumberFormat.format(value);
    }
  }
  return `${formatted}${axisUnitSuffix(unit)}`;
}

export function measureYAxisSize(
  values: Array<string | number | null> | null,
  font: string,
  ctx?: CanvasRenderingContext2D | null,
  baseSize = 23,
): number {
  if (!values || values.length === 0) return 50;
  let longest = "";
  for (const value of values) {
    if (value == null) continue;
    const text = String(value);
    if (text.length > longest.length) longest = text;
  }
  if (!longest) return 50;
  let textWidth = longest.length * 7;
  if (ctx && typeof ctx.measureText === "function") {
    ctx.save();
    ctx.font = font;
    const measured = ctx.measureText(longest).width;
    ctx.restore();
    if (measured > 0) textWidth = measured;
  }
  return Math.max(50, Math.ceil(baseSize + textWidth));
}

export function isolatedPointIndices(
  values: ReadonlyArray<number | null | undefined>,
  startIdx = 0,
  endIdx = values.length - 1,
): number[] {
  const indices: number[] = [];
  if (values.length === 0) return indices;
  const from = Math.max(0, startIdx);
  const to = Math.min(values.length - 1, endIdx);
  for (let i = from; i <= to; i++) {
    if (values[i] == null) continue;
    const prevNull = i === 0 || values[i - 1] == null;
    const nextNull = i === values.length - 1 || values[i + 1] == null;
    if (prevNull && nextNull) indices.push(i);
  }
  return indices;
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
          values: (_u, vals) => vals.map((v) => formatYAxisValue(v, unit)),
          size: (u, vals, axisIdx) => {
            const axis = u.axes[axisIdx];
            const baseSize = (axis?.ticks?.size ?? 10) + (axis?.gap ?? 5) + 8;
            return measureYAxisSize(vals, chrome.axisFont, u.ctx, baseSize);
          },
        },
      ],
      series: [
        {},
        ...series.map((s) => {
          const palette = readChartSeriesColor(s.token ?? "butter");
          const strokeColor = s.stroke ? resolveCssColor(s.stroke) : palette.stroke;
          return {
            label: s.label,
            stroke: strokeColor,
            fill: s.fill ? resolveCssColor(s.fill) : palette.fill,
            width: s.width ?? 2,
            points: {
              filter: (u: uPlot, seriesIdx: number, show: boolean) => {
                if (show) return null;
                const values = u.data[seriesIdx] as ReadonlyArray<number | null | undefined> | undefined;
                if (!values) return null;
                const idxs = u.series[0]?.idxs;
                const isolated = isolatedPointIndices(
                  values,
                  idxs?.[0] ?? 0,
                  idxs?.[1] ?? values.length - 1,
                );
                return isolated.length > 0 ? isolated : null;
              },
              size: 5,
              stroke: strokeColor,
              fill: strokeColor,
            },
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
    <div className={framed ? "dp-card p-4" : undefined}>
      {framed && (
        <div className="mb-3 flex items-baseline justify-between gap-3 border-b border-dp-subtle pb-2.5">
          <div>
            <h3 className="text-sm font-semibold tracking-tight text-dp-heading">{title}</h3>
            {subtitle && <p className="mt-0.5 text-xs text-dp-muted">{subtitle}</p>}
          </div>
          <span className="shrink-0 font-mono text-[11px] text-dp-muted">
            uPlot · {unit || "series"}
          </span>
        </div>
      )}
      <div ref={containerRef} className="w-full" />
    </div>
  );
}
