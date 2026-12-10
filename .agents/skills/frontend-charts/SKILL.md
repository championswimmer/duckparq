---
name: frontend-charts
description: >-
  Use when editing the React frontend in web/, adding uPlot time-series charts,
  updating Tailwind styles, or connecting UI pages to the Go Query API.
---

# Frontend & uPlot Charts Skill

## Scope

- `web/src/` (`App.tsx`, `pages/*`, `components/TimeSeriesChart.tsx`)
- `web/vite.config.ts`, `web/package.json`

## Guidelines

1. **uPlot Lifecycle & Performance**:
   - Pass data in uPlot's native columnar format: `[timestampsInUnixSeconds, series1Values, ...]`.
   - Always import `uplot/dist/uPlot.min.css`.
   - Use `ResizeObserver` on the chart container to call `chart.setSize({ width, height })` without recreating the instance on window resize.
   - Always call `chart.destroy()` in the `useEffect` cleanup function so React StrictMode double-mounts never leak canvas elements.
2. **API Integration**:
   - Keep `vite.config.ts` proxying `/api` and `/v1` to `http://localhost:8080` during local dev.
   - Keep UI requests relative (`/api/v1/...`) so single-binary/static serving in production works on any domain.
3. **Visual Design & Theming**:
   - Follow the `design-guidelines` skill (`.agents/skills/design-guidelines/SKILL.md`), specifically `references/dashboard-app.md` and `references/data-visualization.md`, for colors, typography, light/dark theming, and uPlot series palettes.

## Verification

```bash
cd web && bun run typecheck && bun run build
```
