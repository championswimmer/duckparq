# Data Visualization & uPlot Theming

Scope: `web/src/components/TimeSeriesChart.tsx` and all chart usages in `web/src/pages/*`.

## 1. Core uPlot Invariants

Follow these invariants alongside `.agents/skills/frontend-charts/SKILL.md`:

1. **Columnar Data**: Pass `[unixSeconds[], ...seriesValues[]]` (`uPlot.AlignedData`).
2. **Stylesheet**: Always import `uplot/dist/uPlot.min.css`.
3. **Responsive Resizing**: Attach a `ResizeObserver` to the chart container and call `plot.setSize({ width, height })` without recreating the chart instance on resize.
4. **StrictMode-Safe Cleanup**: Always disconnect `ResizeObserver` and call `plot.destroy()` in the `useEffect` cleanup function.
5. **Live Theme Sync**: `ThemeProvider` applies `data-theme` via `useLayoutEffect`, and `TimeSeriesChart` reads `--dp-chart-*` CSS custom properties via `web/src/lib/tokens.ts` (`readChartChrome`, `readChartSeriesColor`, `resolveCssColor`) inside `useEffect([..., theme])`, rebuilding the canvas with calibrated axis, grid, tick, and series colors whenever theme changes. Never pass raw `var(...)` strings directly to uPlot/Canvas; resolve them through `resolveCssColor` or `readChartSeriesColor("muted")`.

---

## 2. 6-Series High-Contrast Palette (Dark & Light Calibrated)

Never hardcode chart hex/rgba colors in TypeScript or use neon chart colors (`#facc15`, `#f97316`, `#38bdf8`, `#fb7185`). Palette values are defined in `design/tokens.css` under `--dp-chart-series-<token>` / `--dp-chart-series-<token>-fill` and read at runtime via `readChartSeriesColor(token)`. Select series via semantic `ChartSeriesToken` keys (`CHART_SERIES_TOKENS` in `web/src/lib/tokens.ts`):

| Token | Telemetry Role | Dark Stroke | Dark Fill | Light Stroke | Light Fill |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `butter` | Primary / p50 / DuckDB | `#F0C654` | `rgba(240, 198, 84, 0.16)` | `#C2820A` | `rgba(240, 198, 84, 0.22)` |
| `mist` | Throughput / Requests / Parquet | `#5EA6DE` | `rgba(94, 166, 222, 0.16)` | `#1F6CA8` | `rgba(31, 108, 168, 0.15)` |
| `ochre` | Tail Latency / p95 / p99 | `#F2994A` | `rgba(242, 153, 74, 0.13)` | `#D4621A` | `rgba(212, 98, 26, 0.13)` |
| `error` | Error Rate / 5xx / Drops | `#F0645E` | `rgba(240, 100, 94, 0.14)` | `#D13834` | `rgba(209, 56, 52, 0.12)` |
| `success` | Healthy / 2xx / Cache Hits | `#34C77B` | `rgba(52, 199, 123, 0.13)` | `#168A53` | `rgba(22, 138, 83, 0.12)` |
| `lavender` | Auxiliary / Queue / Flush Depth | `#A78BFA` | `rgba(167, 139, 250, 0.13)` | `#6D4DC7` | `rgba(109, 77, 199, 0.12)` |

### Why Separate Light Strokes?

Bright gold `#F0C654` and `#34C77B` look crisp on `#171E2B` cards, but wash out on `#FFFFFF` paper. Deepening Light Mode strokes to `#C2820A` / `#1F6CA8` / `#168A53` preserves brand warmth and `>= 3:1` graphical contrast against white surfaces.

---

## 3. Axis, Grid, Cursor & Legend Styling

| uPlot Option | Dark Mode (`#171E2B` card) | Light Mode (`#FFFFFF` card) |
| :--- | :--- | :--- |
| Axis `stroke` (labels) | `#8DA4BF` | `#4C5F78` |
| Axis `font` | `11px 'Red Hat Mono', ui-monospace, monospace` | `11px 'Red Hat Mono', ui-monospace, monospace` |
| `grid.stroke` | `rgba(122, 179, 224, 0.14)` | `rgba(28, 37, 52, 0.09)` |
| `ticks.stroke` | `rgba(122, 179, 224, 0.28)` | `rgba(28, 37, 52, 0.20)` |
| Series `width` | `2` | `2` |
| Legend CSS (`.u-legend`) | `var(--dp-text-secondary)` | `var(--dp-text-secondary)` |
| Legend Value (`.u-value`) | `var(--dp-text-primary)`, `font-weight: 600`, `tabular-nums` | `var(--dp-text-primary)`, `font-weight: 600`, `tabular-nums` |
| Drag Select (`.u-select`) | `rgba(122, 179, 224, 0.20)` | `rgba(31, 93, 140, 0.18)` |
| Crosshair (`.u-cursor-x/y`) | `1px dashed rgba(240, 198, 84, 0.65)` | `1px dashed rgba(28, 37, 52, 0.45)` |

---

## 4. Chart Card Container Anatomy

```tsx
<div className="dp-card p-5">
  <div className="mb-3 flex items-baseline justify-between gap-3">
    <div>
      <h3 className="text-sm font-semibold tracking-tight text-dp-heading">{title}</h3>
      {subtitle && <p className="mt-0.5 text-xs text-dp-muted">{subtitle}</p>}
    </div>
    <span className="shrink-0 rounded-md border border-dp-subtle bg-dp-inset px-2 py-0.5 font-mono text-[11px] text-dp-mist-ink">
      uPlot · {unit || "series"}
    </span>
  </div>
  <div ref={containerRef} className="w-full" />
</div>
```
