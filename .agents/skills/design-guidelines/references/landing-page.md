# Landing Page Guidelines (`duckparq.com`)

Scope: `site/index.html`, `site/tokens.css` (synced from `design/tokens.css`), `site/styles.css`, and static assets under `site/`.

> **Token Source**: `site/index.html` loads `/tokens.css` before `/styles.css` and reads `--dp-bg-landing` via `getComputedStyle(document.documentElement)` to keep `<meta name="theme-color">` in sync without hardcoded hex values. `site/styles.css` consumes `var(--dp-shadow-card)`, `var(--dp-radius-*)`, and `var(--dp-transition-fast)` directly.

## 1. Layout & Page Geometry

The landing page follows an **editorial single-column** layout designed to read fast without hero bloat or marketing gimmicks:

- **Container**: `max-width: 900px`, centered (`margin: 0 auto`), `padding: 36px 24px 56px`, `min-height: 100vh`, flex column so the footer rests cleanly at the bottom.
- **Mobile (`<= 640px`)**: `padding: 24px 18px 40px`, header bottom padding tightens from `48px` to `32px`, decorative header badge hides, feature grid collapses from 3 columns to `1fr`.

## 2. Section Anatomy

### Header (`.site-header`)

- **Left**: Brand lockup (`36×36px` `duckparq-icon.svg` + `1.5rem` two-tone `duckparq` wordmark, `12px` gap).
- **Right**: Status pill (`.badge` with live `.badge-dot` status indicator + `Early Preview`, `Red Hat Mono 0.72rem uppercase`) + `.theme-toggle` (`34×34px` Sun/Moon button persisting to `localStorage("duckparq-theme")`) + `.btn-outline` (`GitHub` link with `1px solid var(--dp-border-default)`).

### Hero (`.hero`)

- Padding: `20px 0 48px`.
- **Eyebrow**: `.eyebrow` (`0.78rem`, `Red Hat Mono`, `600`, uppercase, `letter-spacing: 0.1em`, `--dp-accent-mist-ink`).
- **Headline (`h1`)**: `clamp(2.15rem, 5vw, 3.25rem)`, `font-weight: 800`, `max-width: 19ch`, `line-height: 1.1`, `letter-spacing: -0.035em`, `--dp-text-heading`.
  - Dark mode: `#F8FAFC` on `#0F141D`.
  - Light mode: `#111824` on `#F2F5F9`.
- **Subtitle (`.hero-subtitle`)**: `1.125rem`, `max-width: 62ch`, `line-height: 1.65`, `--dp-text-secondary` with `<strong>` highlighted in `--dp-text-heading`.
- **Actions (`.hero-actions`)**: Primary CTA (`.btn-primary`) + monospace secondary note (`.coming-soon-note`) or outline doc link.

### Feature Grid (`.features`)

- 3-column CSS grid: `grid-template-columns: repeat(3, minmax(0, 1fr))`, `gap: 18px`, `margin-bottom: 36px`.
- Each `.feature-card`:
  - Flat surface (`--dp-bg-surface`: `#171E2B` dark / `#FFFFFF` light) with `1px solid var(--dp-border-subtle)`, a `2px solid var(--dp-border-strong)` top hairline accent, `border-radius: 12px`, `padding: 22px 20px`.
  - Sequential mono index: `01 // ZERO CLUSTER OPS`, `02 // DROP-IN INGEST`, `03 // COLD STORAGE` (`0.72rem`, `600`, `--dp-accent-mist-ink`).
  - Concise `h2` (`1.08rem`, `font-weight: 700`, `--dp-text-heading`) + 2–3 line paragraph (`0.925rem`, `--dp-text-secondary`).

### Pipeline Strip (`.pipeline`)

- Full-width compact bar summarizing the data flow using `.pipeline-step` chips and `.pipeline-arrow` (`->`) connectors:
  `Pipeline  [OTel / Datadog] -> [Go + DuckDB (hot)] -> [Parquet on S3 (cold)] -> [uPlot UI]`
- Styling: `Red Hat Mono` `0.80rem`, `border-radius: 10px`, `padding: 14px 18px`, `border: 1px solid var(--dp-border-default)`, `.pipeline-step` on `--dp-bg-inset` with `1px solid var(--dp-border-subtle)`, arrows `->` in `--dp-accent-primary-ink`.

### Architecture Diagram & Code Snippets (When Expanded)

- **Architecture Diagram**: Embed `assets/architecture/duckparq-architecture-dark.png` and `duckparq-architecture-light.png` via `<picture>` (or `data-theme`-switched `<img>`) inside a flat bordered frame (`border-radius: 12px`, `border: 1px solid var(--dp-border-subtle)`).
- **Quickstart / Install Code Blocks**: Use `--dp-bg-inset` (`#090D14` dark / `#F6F8FB` light), `Red Hat Mono` `0.82rem`, `border-radius: 10px`, `1px solid var(--dp-border-subtle)`.

### Footer (`.site-footer`)

- Separated by `1px solid var(--dp-border-subtle)`, `padding-top: 24px`, flex row with `--dp-text-muted` note on the left and links (`MIT License`, `GitHub` in `--dp-accent-mist-ink`) on the right with `text-decoration: underline; text-underline-offset: 3px` on hover.

---

## 3. Dark & Light Mode Mapping for `site/styles.css`

| Element | Dark Mode (`#0F141D` base) | Light Mode (`#F2F5F9` base) |
| :--- | :--- | :--- |
| Page background | `#0F141D` | `#F2F5F9` |
| Feature card / Pipeline / Control surface | `#171E2B` | `#FFFFFF` |
| Inset pipeline step / well | `#090D14` | `#F6F8FB` |
| Hover surface | `#212B3D` | `#E4EAF1` |
| H1 / H2 / `strong` | `#F8FAFC` | `#111824` |
| `duck` wordmark / `parq` wordmark | `#E5D4A0` / `#7697B2` | `#262D3A` / `#7697B2` |
| Eyebrow / Index / Footer link | `#7AB3E0` | `#1F5D8C` |
| Body copy | `#A6B7CC` | `#435268` |
| Primary CTA (`.btn-primary`) | bg `#F0C654`, ink `#0F141D`, hover `#F7D473` | bg `#262D3A`, ink `#F5D372`, hover `#1B212C` |
| Outline button (`.btn-outline`) | bg `#171E2B`, border `#33445E`, ink `#E6EDF5` | bg `#FFFFFF`, border `#BAC7D6`, ink `#1C2534` |
| Card border | `#243044` (top `#4F6D91`) | `#D5DEE8` (top `#7D95B0`) |
