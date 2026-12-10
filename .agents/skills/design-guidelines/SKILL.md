---
name: design-guidelines
description: >-
  Use when designing, styling, or building UI for the duckparq landing page
  (site/) or dashboard app (web/), choosing light/dark color tokens,
  typography, brand lockups, or uPlot chart palettes.
---

# duckparq Design Guidelines

## Core Design Philosophy

`duckparq` uses a **minimal, flat, 3-color muted-pastel** visual language combining editorial typography with scientific-instrument precision:

- **Flat & Border-Driven**: Hierarchy comes from surface contrast and crisp `1px` hairline borders—never gradients, neon glows, glassmorphism blurs over heavy cards, or drop-shadow stacks.
- **Anchored to 3 Logo Colors**: Every surface, ink, border, interactive state, and chart series traces back to the three brand colors from DuckDB and Apache Parquet.
- **Dark & Light Parity**: Both Dark Mode (`[data-theme="dark"]`, Slate-anchored) and Light Mode (`[data-theme="light"]`, Butter-parchment & crisp paper) are first-class citizens meeting WCAG AA contrast (`>= 4.5:1` for body/small text, `>= 3:1` for large text/UI).
- **Telemetry Legibility**: Numerical values, timestamps, latencies, and chart ticks always use `IBM Plex Mono` with `tabular-nums`.

## 3-Color Brand Anchor

| Token | Hex | Origin & Role |
| :--- | :--- | :--- |
| **Muted Slate** | `#262D3A` | Badge background, negative-space eye cutout, dark-mode surface, light-mode primary ink & `duck` wordmark |
| **Muted Pastel Butter** | `#E5D4A0` | DuckDB silhouette, dark-mode heading/CTA & `duck` wordmark, light-mode warm wash & CTA ink |
| **Muted Pastel Mist Blue** | `#7697B2` | Parquet columnar bars, `parq` wordmark (both modes), border/eyebrow/secondary signal anchor |

## Reference Material Index

Read only the specific reference files needed for your task:

1. [Brand Identity & Assets](./references/brand-identity.md) — Dual motif rules, SVG/PNG asset inventory, wordmark lockup specs, minimum sizes, clearspace, and brand voice.
2. [Color System (Dark & Light)](./references/color-system.md) — Complete Dark & Light token tables, WCAG contrast notes, muted-pastel semantic status colors, zero-FOUC theme initialization, and Tailwind v4 `@theme inline` bridge rules.
3. [Typography, Spacing & Elevation](./references/typography-and-spacing.md) — `Inter` & `IBM Plex Mono` font stacks, landing vs. dashboard type scales, `tabular-nums`, `01 // SECTION` mono eyebrows, 4px spacing grid, radii, and flat elevation.
4. [Landing Page Guidelines (duckparq.com)](./references/landing-page.md) — `site/` editorial column layout (`900px`), header/hero/feature-grid/pipeline-strip/footer anatomy, architecture diagram `<picture>` embedding, and Light/Dark CSS recipes.
5. [Dashboard App Guidelines (app.duckparq.com)](./references/dashboard-app.md) — `web/` application shell, sticky header, tab bar, KPI stat cards, auth/onboarding cards, explorer filter/table/waterfall/log-row specs, and empty/loading/error states.
6. [Data Visualization & uPlot Theming](./references/data-visualization.md) — 6-series muted-pastel dark/light chart palette, uPlot axis/grid/cursor/legend styling, `ResizeObserver` & `destroy()` lifecycle, and live theme-switching behavior.
7. [Canonical CSS Tokens](./resources/tokens.css) — Copy-pasteable CSS custom properties (`[data-theme="dark"]` & `[data-theme="light"]`), Tailwind v4 `@theme inline` mapping, and uPlot overrides.

## Implementation Checklist

Before finishing any UI or styling change in `site/` or `web/`:

- [ ] Both `[data-theme="dark"]` and `[data-theme="light"]` work cleanly with zero FOUC and persist via `localStorage("duckparq-theme")`.
- [ ] All small text and labels pass WCAG AA contrast (e.g., never place raw `#E5D4A0` text on light/white surfaces; use `--dp-accent-primary-ink` `#7A6226` or `--dp-text-primary` `#262D3A`).
- [ ] Zero leftover generic Tailwind palette classes (`zinc-*`, `amber-*`, `emerald-*`, `rose-*`) or ad-hoc neon hexes (`#facc15`, `#38bdf8`, etc.) in `web/src/`.
- [ ] `Inter` (sans) and `IBM Plex Mono` (mono) are loaded; all KPIs, durations, rates, timestamps, and chart axes use `tabular-nums`.
- [ ] Surfaces are flat with `1px` hairline borders (`border-dp-subtle` / `border-dp-default`), zero gradients, and zero heavy shadows.
- [ ] `uPlot` charts read theme-calibrated tokens, re-render on theme change, disconnect `ResizeObserver`, and call `chart.destroy()` on unmount.

## Verification

```bash
cd web && bun run typecheck && bun run build
grep -rnE "(zinc-|amber-|emerald-|rose-|#facc15|#f97316|#38bdf8|#fb7185)" web/src web/index.html || true
```
