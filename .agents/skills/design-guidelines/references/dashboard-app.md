# Dashboard App Guidelines (`app.duckparq.com`)

Scope: `web/index.html`, `web/src/index.css`, `web/src/App.tsx`, `web/src/components/*`, `web/src/pages/*`.

## 1. Structural Container Treatments (When to Use Each)

Use four repeatable container treatments in `web/src/index.css` based on what a region does, rather than wrapping every control group or table in `.dp-card`:

| Treatment | Class / Pattern | Radius & Border | When to Use |
| :--- | :--- | :--- | :--- |
| **1. Ruled Canvas Region** | `.dp-toolbar`, `.dp-stat-strip`, `.dp-section-head`, `.dp-empty`, open `border-y border-dp-subtle` tables & workbenches | None (`0px`), `1px solid var(--dp-border-subtle)` horizontal/vertical rules directly on `--dp-bg-canvas` | Page toolbars & filter rows, multi-metric KPI strips, open result tables, master-detail metric catalog/config, API key management sections, empty states |
| **2. Quiet Single-Boundary Frame** | `.dp-card` | `rounded-md` (`6px`), `1px solid var(--dp-border-subtle)`, `bg-dp-surface` | Independent dashboard widgets (`WidgetRenderer`), dashboard list tiles, standalone framed `TimeSeriesChart`s, copyable `SnippetCard` blocks |
| **3. Active Inspector / Inline Editor** | `.dp-inspector` | `rounded-md` (`6px`), `1px solid var(--dp-border-default)`, `bg-dp-surface`, `bg-dp-inset/50` header band | Active detail panels and inline editors opened from a table or button (`TraceWaterfall`, `LogInspector`, `TagEditor`) |
| **4. Modal / Dialog Sheet** | `.dp-modal-card` | `rounded-lg` (`8px`), `1px solid var(--dp-border-default)`, `bg-dp-surface` | Centered auth/setup cards (`Login`, `Onboarding`, `Backend Unreachable`) and modal overlays (`DashboardEditor`, `WidgetEditor`) |

**Anti-patterns to avoid:**
- Never wrap a filter bar or open results table inside `.dp-card` when horizontal rules (`.dp-toolbar` / `.dp-section-head` / `border-y`) align controls directly with their results.
- Never nest a bordered/rounded `<pre>` or dashed box inside `.dp-card` or `.dp-modal-card`; use flush `bg-dp-inset` sections separated by `border-b border-dp-subtle` or ruled `.dp-empty` regions.
- Keep `<TimeSeriesChart framed={false} />` inside `WidgetRenderer` so dashboard widgets have exactly one outer boundary.

---

## 2. Application Shell (`App.tsx`)

### Top Navigation Bar

- **Container**: Sticky header (`sticky top-0 z-20 border-b border-dp-subtle bg-dp-surface/95 backdrop-blur-sm`), inner `max-w-7xl mx-auto px-4 pt-3 sm:px-6`.
- **Left (Brand)**:
  - `<BrandMark size="sm" />` (`32×32` `favicon.svg` + `duckparq` wordmark).
  - Rectangular mono tag (`rounded border border-dp-subtle bg-dp-inset px-1.5 py-0.5 font-mono text-[10px] uppercase tracking-[0.08em] text-dp-muted`).
- **Navigation Row (`nav`)**:
  - Bottom-rule tabs sitting flush on the nav border (`-mb-px`, `border-b-2`).
  - **Active Tab**: `border-dp-accent font-medium text-dp-heading` (icon in `text-dp-accent-ink`).
  - **Inactive Tab**: `border-transparent text-dp-secondary hover:text-dp-primary`.
  - **Groups**: `Visualize`, `Investigate`, `Config` separated by `border-l border-dp-subtle` dividers; `overflow-x-auto` prevents horizontal clipping on mobile.
- **Global Tag Filters (`TagFilters.tsx`)**: Full-width `border-t border-dp-subtle bg-dp-inset/35` bar with `py-2` and `.dp-input` selects.
- **Right (System & Session Controls)**:
  1. **Health Indicator**: Inline `8px` status dot (`bg-dp-ok` when `health?.status === "ok"`, `bg-dp-muted` when offline) + `Red Hat Mono` `11px` status (`API online · S3 on/stub`) without a pill border.
  2. **Theme Toggle (`ThemeToggle`)**: Compact `Sun` / `Moon` button (`.dp-btn-secondary`) with `aria-label` announcing the target theme.
  3. **Sign Out Button**: `.dp-btn-secondary py-1.5`.

### Workspace Canvas & Banners

- **Canvas**: `min-h-screen bg-dp-canvas text-dp-primary`.
- **Main Container**: `mx-auto max-w-7xl px-4 py-6 sm:px-6`.
- **Env Warning Banner**: `.dp-alert-warn` (`rounded-md border border-dp-warn-border bg-dp-warn-bg px-4 py-3 text-xs text-dp-warn-ink`), variable names in `font-mono font-semibold`.

---

## 3. Page Headers, Dashboards & Overview

### Page Header Pattern

- **Mono Eyebrow**: `.dp-eyebrow` using clean section names without numeric prefixes (`Visualize · Dashboards`, `Investigate · Traces`, `Investigate · Metrics`, `Investigate · Logs`, `Config · Services`, `Config · Connect`).
- **Page Title**: `text-xl font-semibold tracking-tight text-dp-heading`.
- **Right Metadata / Actions**: Mono context text (`font-mono text-[11px] text-dp-muted`) or `.dp-btn-secondary` / `.dp-btn-primary` actions.

### KPI Strips (`Overview.tsx`, `Connect.tsx`)

- Group related summary metrics in a single ruled `.dp-stat-strip` (`grid divide-y divide-dp-subtle border-y border-dp-subtle sm:divide-x sm:divide-y-0`) rather than separate `.dp-card` boxes.
- Value: `mt-2 text-2xl font-semibold tracking-tight tabular-nums text-dp-heading`.

### Dashboards & Widgets (`Dashboards.tsx`, `WidgetRenderer.tsx`, `WidgetEditor.tsx`)

- `DashboardList` uses `.dp-card` (`rounded-md`) per dashboard tile and `.dp-empty` when empty. Tag chips use crisp `rounded` (`4px`), not `rounded-full`.
- `DashboardView` separates title/range controls with `border-b border-dp-subtle pb-4` and renders each widget in a single `.dp-card p-4` with a `border-b border-dp-subtle pb-2.5` header rule.
- `WidgetEditor` unifies the form and live preview inside one `.dp-modal-card` divided cleanly (`lg:border-l`).

---

## 4. Explorer Views (`Traces.tsx`, `Metrics.tsx`, `Logs.tsx`)

- **Toolbars**: Place filters inside `.dp-toolbar` (`border-y border-dp-subtle py-3.5`) using `.dp-input` and `.dp-btn-primary` / `.dp-btn-secondary`.
- **Results Tables**: Render directly on the canvas beneath `.dp-section-head` with `border-b border-dp-subtle` row dividers, `bg-dp-mist-soft` selected row tint, and `focus:ring-2 focus:ring-inset focus:ring-dp-focus-ring`.
- **Metrics Workbench (`Metrics.tsx`)**: Combine catalog (`<aside>`) and metric configuration + chart (`<div>`) in a single ruled `border-y border-dp-subtle` split layout (`lg:border-r`); frame only the active `<TimeSeriesChart />` in `.dp-card` and render the point table inside a ruled `<details className="border-y border-dp-subtle">`.
- **Inspectors (`TraceWaterfall.tsx`, `LogInspector`)**: Use `.dp-inspector` with a `bg-dp-inset/50` header band and rule-separated metadata fields (`border-b border-dp-subtle pb-2`).
  - Root span bar: Gold (`bg-dp-accent`).
  - Child span bar: Steel Blue (`bg-dp-mist-ink`).
  - Error span bar: Muted Crimson (`bg-dp-err`).
  - Span durations & timestamps: `font-mono text-xs tabular-nums`.

---

## 5. Configuration Views (`Services.tsx`, `Connect.tsx`, `IngestAccess.tsx`, `AgentAccess.tsx`)

- **Services**: Open `border-y border-dp-subtle` table with `rounded` tag pills; inline `TagEditor` uses `.dp-inspector` (including suggested starter-axis buttons).
- **Connect**: Bottom-rule `Ingestion` / `MCP` subsection tabs (`border-b border-dp-subtle`, active `border-b-2 border-dp-accent`); `IngestAccess` status summary uses `.dp-stat-strip sm:grid-cols-2`; `IngestAccess` and `AgentAccess` key creation forms and key tables sit directly in ruled sections (`border-y border-dp-subtle` tables, `rounded` status tags); copyable connection blocks use `.dp-card overflow-hidden` (`SnippetCard` pattern) with flush `bg-dp-inset` code wells.

---

## 6. Auth & Onboarding (`Login.tsx`, `Onboarding.tsx`, `App.tsx`)

- **Centered Layout**: `relative flex min-h-screen items-center justify-center bg-dp-canvas px-4 py-12 text-dp-primary` with floating `<ThemeToggle />` at `top-4 right-4`.
- **Sheet**: `.dp-modal-card w-full max-w-md p-6 sm:p-8` (`rounded-lg border border-dp-default bg-dp-surface`).
- **Trust-on-First-Use Notice (`Onboarding.tsx`)**: Ruled callout (`border-y border-dp-subtle py-3`) inside the sheet rather than a nested rounded box.
- **Error Alerts**: `.dp-alert-err` (`rounded-md`).
