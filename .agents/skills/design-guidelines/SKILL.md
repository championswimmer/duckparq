---
name: design-guidelines
description: >-
  Use when designing, styling, or building UI for the duckparq landing page
  (site/) or dashboard app (web/), choosing light/dark color tokens,
  typography, brand lockups, or uPlot chart palettes.
---

# duckparq Design Guidelines

## Core Design Philosophy

`duckparq` uses a **high-contrast, flat, 3-color-anchored** visual language combining distinctive editorial typography with scientific-instrument precision:

- **Ruled & Precision-Instrument Structure**: Hierarchy comes from alignment, crisp typographic scale, generous whitespace, and fine `1px` rules (`--dp-border-subtle`)—not rounded card wrappers around every group of controls, decorative accented top borders, hover cues on static copy, or nested boxes.
- **Four Repeatable Container Treatments**: Use `.dp-toolbar` / `.dp-stat-strip` / `.dp-empty` (ruled canvas regions) for ordinary toolbars, KPI strips, tables, and forms; `.dp-card` (`6px` radius) for independent widgets, dashboard tiles, framed charts, and copyable code snippets; `.dp-inspector` (`6px` radius, `1px` `--dp-border-default`) for active inline inspectors and editors; and `.dp-modal-card` (`8px` radius) for modal/overlay sheets.
- **Anchored to 3 Immutable Logo Colors**: The canonical logo (`#262D3A` Slate, `#E5D4A0` Butter, `#7697B2` Mist Blue) remains immutable. UI surfaces, neutral inks, and interactive gold/steel-blue accents scale contrast from those three anchors so interfaces stay sharp and functional rather than washed out.
- **Dark & Light Parity**: Both Dark Mode (`[data-theme="dark"]`, deep slate-navy canvas `#0F141D` with `#171E2B` cards) and Light Mode (`[data-theme="light"]`, crisp cool-slate canvas `#EEF2F6` / `#F2F5F9` with `#FFFFFF` paper cards) are first-class citizens meeting WCAG AA/AAA contrast (`>= 4.5:1` for body/small text, `>= 3:1` for large text/UI).
- **Functional Accent Discipline**: Primary headings use crisp neutral ink (`#F8FAFC` dark / `#111824` light) so gold (`#F0C654` / `#C88A16`) and steel-blue (`#7AB3E0` / `#1F5D8C`) stay reserved for CTAs, active tabs, eyebrows, and telemetry signals.
- **Telemetry Legibility**: UI copy uses `Schibsted Grotesk` (`400..900` + italics) and numerical telemetry, timestamps, latencies, and chart ticks use `Red Hat Mono` (`400..700` + italics) with `tabular-nums`.

## 3-Color Immutable Brand Anchor

| Token | Hex | Origin & Role |
| :--- | :--- | :--- |
| **Muted Slate** | `#262D3A` | Badge background, negative-space eye cutout, light-mode `duck` wordmark & primary CTA fill |
| **Muted Pastel Butter** | `#E5D4A0` | DuckDB silhouette, dark-mode `duck` wordmark (UI gold accents scale to `#F0C654`/`#C88A16` for crisp contrast) |
| **Muted Pastel Mist Blue** | `#7697B2` | Parquet columnar bars, `parq` wordmark (UI steel-blue accents scale to `#7AB3E0`/`#1F5D8C` for AA+ legibility) |

## Reference Material Index

Read only the specific reference files needed for your task:

1. [Brand Identity & Assets](./references/brand-identity.md) — Dual motif rules, SVG/PNG asset inventory, wordmark lockup specs, minimum sizes, clearspace, and brand voice.
2. [Color System (Dark & Light)](./references/color-system.md) — Complete Dark & Light token tables, WCAG contrast notes, semantic status colors, zero-FOUC theme initialization, and Tailwind v4 `@theme inline` bridge rules.
3. [Typography, Spacing & Elevation](./references/typography-and-spacing.md) — `Schibsted Grotesk` & `Red Hat Mono` font stacks, landing vs. dashboard type scales, `tabular-nums`, `01 // SECTION` mono eyebrows, 4px spacing grid, radii, and flat elevation.
4. [Landing Page Guidelines (duckparq.com)](./references/landing-page.md) — `site/` editorial column layout (`900px`), header/hero/feature-grid/pipeline-strip/footer anatomy, theme toggle, and Light/Dark CSS recipes.
5. [Dashboard App Guidelines (app.duckparq.com)](./references/dashboard-app.md) — `web/` application shell, sticky header, tab bar, KPI stat cards, auth/onboarding cards, explorer filter/table/waterfall/log-row specs, and empty/loading/error states.
6. [Data Visualization & uPlot Theming](./references/data-visualization.md) — 6-series high-contrast dark/light chart palette, uPlot axis/grid/cursor/legend styling, `ResizeObserver` & `destroy()` lifecycle, and live theme-switching behavior.
7. [Canonical CSS Tokens](./resources/tokens.css) — Synced copy of `design/tokens.css` (single source of truth for CSS custom properties across `site/`, `web/`, and docs).

## Single Source of Truth & Verification

All CSS custom properties live in `design/tokens.css` and are synced to `web/src/tokens.css`, `site/tokens.css`, and `.agents/skills/design-guidelines/resources/tokens.css`:

```bash
make tokens-sync   # sync design/tokens.css -> site/, web/src/, and skill resources
make tokens-check  # verify synced token files match & audit for hardcoded colors
cd web && bun run test && bun run typecheck && bun run build
```

## Implementation Checklist

Before finishing any UI or styling change in `site/` or `web/`:

- [ ] Edit `design/tokens.css` (never hand-edit synced copies) and run `make tokens-sync`.
- [ ] Both `[data-theme="dark"]` and `[data-theme="light"]` work cleanly with zero FOUC and persist via `localStorage("duckparq-theme")`.
- [ ] All small text and labels pass WCAG AA contrast (e.g., never place raw `#E5D4A0` text on light/white surfaces; use `--dp-accent-primary-ink` `#8A5B06` or `--dp-text-primary` `#1C2534`).
- [ ] Zero hardcoded hex/rgb/rgba literals or generic Tailwind palette classes (`zinc-*`, `amber-*`, `emerald-*`, `rose-*`) in `site/` or `web/src/` (`make tokens-check` enforces this).
- [ ] `Schibsted Grotesk` (sans) and `Red Hat Mono` (mono) are loaded; all KPIs, durations, rates, timestamps, and chart axes use `tabular-nums`.
- [ ] Reuse shared `.dp-*` component primitives (`.dp-toolbar`, `.dp-stat-strip`, `.dp-section-head`, `.dp-empty`, `.dp-card`, `.dp-inspector`, `.dp-modal-card`, `.dp-input`, `.dp-btn-primary`, `.dp-btn-secondary`, `.dp-eyebrow`, `.dp-label`, `.dp-code-chip`, `.dp-alert-err`, `.dp-alert-warn`) defined in `web/src/index.css`. Never mix decorative `2px` top borders with rounded corners or add hover effects on static content.
- [ ] `uPlot` charts read `--dp-chart-*` CSS tokens at runtime via `web/src/lib/tokens.ts`, re-render on theme change, disconnect `ResizeObserver`, and call `chart.destroy()` on unmount.
