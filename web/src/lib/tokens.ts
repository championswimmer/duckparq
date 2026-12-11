export type ChartSeriesToken =
  | "butter"
  | "mist"
  | "ochre"
  | "error"
  | "success"
  | "lavender"
  | "muted";

export const CHART_SERIES_TOKENS: readonly ChartSeriesToken[] = [
  "butter",
  "mist",
  "ochre",
  "error",
  "success",
  "lavender",
];

const CSS_VAR_RE = /^var\(\s*(--[a-zA-Z0-9-]+)\s*(?:,\s*([^)]+))?\)$/;

/** Read a CSS custom property from `:root` / `document.documentElement`. */
export function readCssToken(name: string, fallback = ""): string {
  if (typeof document === "undefined" || typeof getComputedStyle === "undefined") {
    return fallback;
  }
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value || fallback;
}

/**
 * Resolve `var(--token)` references into concrete color strings for non-CSS
 * sinks such as HTML5 Canvas / uPlot. Plain color values pass through unchanged.
 */
export function resolveCssColor(value: string): string {
  const match = value.trim().match(CSS_VAR_RE);
  if (!match) {
    return value;
  }
  const [, varName, fallback] = match;
  return readCssToken(varName, fallback?.trim() ?? "");
}

export interface ChartChromeTokens {
  axisStroke: string;
  gridStroke: string;
  tickStroke: string;
  axisFont: string;
}

export function readChartChrome(): ChartChromeTokens {
  const fontMono = readCssToken("--dp-font-mono", "ui-monospace, monospace");
  return {
    axisStroke: readCssToken("--dp-chart-axis"),
    gridStroke: readCssToken("--dp-chart-grid"),
    tickStroke: readCssToken("--dp-chart-tick"),
    axisFont: `11px ${fontMono}`,
  };
}

export interface ChartSeriesColors {
  stroke: string;
  fill?: string;
}

export function readChartSeriesColor(token: ChartSeriesToken): ChartSeriesColors {
  const rawStroke = readCssToken(`--dp-chart-series-${token}`);
  const stroke = rawStroke
    ? resolveCssColor(rawStroke)
    : token === "muted"
      ? readCssToken("--dp-text-muted")
      : "";
  const rawFill = token === "muted" ? "" : readCssToken(`--dp-chart-series-${token}-fill`);
  const fill = rawFill ? resolveCssColor(rawFill) : undefined;
  return fill ? { stroke, fill } : { stroke };
}
