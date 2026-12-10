# Data Visualization & uPlot Theming

Scope: `web/src/components/TimeSeriesChart.tsx` and all chart usages in `web/src/pages/*`.

## 1. Core uPlot Invariants

Follow these invariants alongside `.agents/skills/frontend-charts/SKILL.md`:

1. **Columnar Data**: Pass `[unixSeconds[], ...seriesValues[]]` (`uPlot.AlignedData`).
2. **Stylesheet**: Always import `uplot/dist/uPlot.min.css`.
3. **Responsive Resizing**: Attach a `ResizeObserver` to the chart container and call `plot.setSize({ width, height })` without recreating the chart instance on resize.
4. **StrictMode-Safe Cleanup**: Always disconnect `ResizeObserver` and call `plot.destroy()` in the `useEffect` cleanup function.
5. **Live Theme Sync**: Read `useTheme()` inside `TimeSeriesChart` and include `theme` in the `useEffect` dependency array so switching between Dark Mode and Light Mode cleanly destroys and rebuilds the canvas with calibrated axis, grid, tick, and series colors.

---

## 2. 6-Series Muted-Pastel Palette (Dark & Light Calibrated)

Never use neon chart colors (`#facc15`, `#f97316`, `#38bdf8`, `#fb7185`). Select series via semantic `ChartSeriesToken` keys so both themes remain legible and faithful to the 3 brand colors:

| Token | Telemetry Role | Dark Stroke | Dark Fill | Light Stroke | Light Fill |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `butter` | Primary / p50 / DuckDB | `#E5D4A0` | `rgba(229, 212, 160, 0.12)` | `#A68635` | `rgba(229, 212, 160, 0.28)` |
| `mist` | Throughput / Requests / Parquet | `#7697B2` | `rgba(118, 151, 178, 0.14)` | `#527694` | `rgba(118, 151, 178, 0.18)` |
| `ochre` | Tail Latency / p95 / p99 | `#D9A773` | `rgba(217, 167, 115, 0.10)` | `#B86B35` | `rgba(184, 107, 53, 0.12)` |
| `error` | Error Rate / 5xx / Drops | `#E08B86` | `rgba(224, 139, 134, 0.12)` | `#B54B45` | `rgba(181, 75, 69, 0.12)` |
| `success` | Healthy / 2xx / Cache Hits | `#94BFA7` | `rgba(148, 191, 167, 0.10)` | `#3D7A5B` | `rgba(61, 122, 91, 0.12)` |
| `lavender` | Auxiliary / Queue / Flush Depth | `#A89EC9` | `rgba(168, 158, 201, 0.10)` | `#6B6094` | `rgba(107, 96, 148, 0.12)` |

### Why Separate Light Strokes?

Raw `#E5D4A0` and `#94BFA7` look crisp on `#262D3A` Slate, but wash out on a `#FFFFFF` chart card. Darkening the Light Mode stroke to `#A68635` (while keeping the warm `#E5D4A0` area fill) preserves brand warmth *and* `> 3:1` graphical contrast against white paper.

---

## 3. Axis, Grid, Cursor & Legend Styling

| uPlot Option | Dark Mode (`#262D3A` card) | Light Mode (`#FFFFFF` card) |
| :--- | :--- | :--- |
| Axis `stroke` (labels) | `#8AA4BC` | `#5C7085` |
| Axis `font` | `11px 'IBM Plex Mono', ui-monospace, monospace` | `11px 'IBM Plex Mono', ui-monospace, monospace` |
| `grid.stroke` | `rgba(118, 151, 178, 0.14)` | `rgba(38, 45, 58, 0.08)` |
| `ticks.stroke` | `rgba(118, 151, 178, 0.24)` | `rgba(38, 45, 58, 0.16)` |
| Series `width` | `2` | `2` |
| Legend CSS (`.u-legend`) | `var(--dp-text-secondary)` | `var(--dp-text-secondary)` |
| Legend Value (`.u-value`) | `var(--dp-text-primary)`, `tabular-nums` | `var(--dp-text-primary)`, `tabular-nums` |
| Drag Select (`.u-select`) | `rgba(118, 151, 178, 0.18)` | `rgba(118, 151, 178, 0.22)` |
| Crosshair (`.u-cursor-x/y`) | `1px dashed rgba(229, 212, 160, 0.45)` | `1px dashed rgba(38, 45, 58, 0.35)` |

---

## 4. Chart Card Container Anatomy

```tsx
<div className="rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(38,45,58,0.04)] dark:shadow-none">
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
