# Dashboard App Guidelines (`app.duckparq.com`)

Scope: `web/index.html`, `web/src/index.css`, `web/src/App.tsx`, `web/src/components/*`, `web/src/pages/*`.

## 1. Application Shell (`App.tsx`)

### Top Navigation Bar

- **Container**: Sticky header (`sticky top-0 z-20 border-b border-dp-subtle bg-dp-surface/95 backdrop-blur-sm`), inner `max-w-7xl mx-auto px-4 py-3 sm:px-6`.
- **Left (Brand)**:
  - `<BrandMark size="sm" />` (`32×32` `favicon.svg` + `duckparq` wordmark).
  - Compact mono status tag (e.g., `skeleton` or version) in `rounded-full border border-dp-subtle bg-dp-elevated px-2 py-0.5 font-mono text-[10px] uppercase tracking-[0.08em] text-dp-mist-ink`.
- **Center (Primary Tabs)**:
  - `Overview`, `Traces`, `Metrics`, `Logs` with `lucide-react` 16px icons (`Activity`, `GitBranch`, `LineChart`, `FileText`).
  - **Active Tab**: `border border-dp-nav-active-border bg-dp-nav-active text-dp-nav-active-ink font-medium`.
  - **Inactive Tab**: `border border-transparent text-dp-secondary hover:bg-dp-elevated hover:text-dp-primary`.
  - **Responsive**: On narrow mobile viewports, allow nav to wrap cleanly onto a second row or stay compact with `flex-wrap` so controls never clip horizontally.
- **Right (System & Session Controls)**:
  1. **Health Indicator Pill**: `8px` status dot (`bg-dp-ok` when `health?.status === "ok"`, `bg-dp-muted` when offline) + `Red Hat Mono` `11px` status (`API online · S3 on/stub`).
  2. **Theme Toggle (`ThemeToggle`)**: Compact `Sun` / `Moon` button (`border-dp-default bg-dp-surface hover:bg-dp-elevated`) with `aria-label` announcing the target theme.
  3. **Sign Out Button**: `border border-dp-default bg-dp-elevated/60 px-2.5 py-1 text-xs font-medium text-dp-secondary hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary`.

### Workspace Canvas & Banners

- **Canvas**: `min-h-screen bg-dp-canvas text-dp-primary`.
- **Main Container**: `mx-auto max-w-7xl px-4 py-6 sm:px-6`.
- **Env Warning Banner** (e.g., plaintext `DUCKPARQ_ADMIN_PASSWORD` active):
  - `.dp-alert-warn` (`rounded-xl border border-dp-warn-border bg-dp-warn-bg px-4 py-3 text-xs text-dp-warn-ink`).
  - Highlight variable names with `font-mono font-semibold`.

---

## 2. Page Header & KPI Cards (`Overview.tsx`)

### Page Header Pattern

Every top-level tab starts with a compact header aligning the dashboard with the landing page's scientific-editorial cadence:

- **Mono Eyebrow**: `.dp-eyebrow` (`01 // TELEMETRY OVERVIEW`, `02 // DISTRIBUTED TRACES`, `03 // TIME-SERIES METRICS`, `04 // STRUCTURED LOGS`).
- **Page Title**: `text-xl font-semibold tracking-tight text-dp-heading`.
- **Right Metadata / Actions**: Mono context pill (e.g., `Demo dataset`, time-window selector, or `.dp-btn-secondary` refresh button).

### KPI Stat Cards

- Grid: `grid-cols-1 gap-4 sm:grid-cols-3` (or `sm:grid-cols-2 lg:grid-cols-4`).
- Card surface: `.dp-card p-5` (`rounded-xl border border-dp-subtle bg-dp-surface shadow-dp-card`).
- Anatomy:
  1. Top row: `.dp-label` (`font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-muted`) + `8px` muted-pastel accent dot (`bg-dp-accent`, `bg-dp-mist`, or `bg-dp-ok`).
  2. Value: `mt-2 text-2xl font-semibold tracking-tight tabular-nums text-dp-heading`.
  3. Hint: `mt-1.5 font-mono text-xs text-dp-secondary`.

### Pipeline Strip (Overview)

- Compact horizontal bar at the bottom of Overview echoing `site/` (`Pipeline: OTel / Datadog -> Go + DuckDB (hot) -> Parquet on S3 (cold) -> uPlot UI`) using `bg-dp-surface border-dp-subtle font-mono text-xs`.

---

## 3. Auth, Onboarding & Connection States (`Login.tsx`, `Onboarding.tsx`, `App.tsx`)

- **Centered Layout**: `relative flex min-h-screen items-center justify-center bg-dp-canvas px-4 py-12 text-dp-primary` with floating `<ThemeToggle />` at `top-4 right-4`.
- **Card**: `.dp-modal-card w-full max-w-md p-6 sm:p-8` (`rounded-2xl border border-dp-subtle bg-dp-surface shadow-dp-modal`).
- **Lockup**: `<BrandMark size="md" />` (`36px` icon) + crisp title & subtitle (`text-dp-secondary`).
- **Inputs**: `.dp-input` (`rounded-lg border border-dp-default bg-dp-inset py-2 text-sm text-dp-primary placeholder:text-dp-muted focus:border-dp-focus focus:ring-2 focus:ring-dp-focus-ring focus:outline-none`).
- **Primary Submit CTA**: `.dp-btn-primary w-full px-4 py-2.5`.
- **Onboarding Setup Pill**: `border border-dp-warn-border bg-dp-butter-soft text-dp-warn-ink` (readable in both modes).
- **Validation Checklist**: Satisfied requirements use `text-dp-ok-ink`; unmet requirements use `text-dp-muted`.
- **Error Alerts**: `.dp-alert-err` (`rounded-xl border border-dp-err-border bg-dp-err-bg px-4 py-3 text-xs text-dp-err-ink`, or `rounded-lg px-3 py-2.5` inline).

---

## 4. Explorer Views (`Traces.tsx`, `Metrics.tsx`, `Logs.tsx`)

When building or expanding the signal explorer pages:

- **Endpoint Chips**: Style API paths like `GET /api/v1/traces` inside `.dp-code-chip`.
- **Filter Bar**: Place service dropdowns, time-range pills (`15m`, `1h`, `6h`, `24h`), and search inputs on a `.dp-card p-3` toolbar with `.dp-input` controls.
- **Traces Waterfall**:
  - Root span bar: Gold (`bg-dp-accent`, `#F0C654` dark / `#C88A16` light).
  - Child span bar: Steel Blue (`bg-dp-mist-ink`, `#7AB3E0` dark / `#1F5D8C` light).
  - Error span bar: Muted Crimson (`bg-dp-err`, `#F0645E` dark / `#D13834` light).
  - Span durations & timestamps: `font-mono text-xs tabular-nums`.
- **Logs Stream Table**:
  - Dense `28px–32px` monospace rows on `bg-dp-surface` with `border-b border-dp-subtle` and `hover:bg-dp-elevated/60`.
  - Severity badges: `INFO` (`bg-dp-mist-soft text-dp-mist-ink`), `WARN` (`bg-dp-warn-bg text-dp-warn-ink`), `ERROR` (`bg-dp-err-bg text-dp-err-ink`), `DEBUG` (`bg-dp-inset text-dp-muted`).
- **Empty / Loading / Error States**: Keep copy calm and actionable; always show a retry button (`bg-dp-cta text-dp-cta-ink`) for failed fetches.
