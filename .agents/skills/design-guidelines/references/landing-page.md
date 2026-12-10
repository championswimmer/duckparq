# Landing Page Guidelines (`duckparq.com`)

Scope: `site/index.html`, `site/styles.css`, and static assets under `site/`.

## 1. Layout & Page Geometry

The landing page follows an **editorial single-column** layout designed to read fast without hero bloat or marketing gimmicks:

- **Container**: `max-width: 900px`, centered (`margin: 0 auto`), `padding: 36px 24px 56px`, `min-height: 100vh`, flex column so the footer rests cleanly at the bottom.
- **Mobile (`<= 640px`)**: `padding: 24px 18px 40px`, header bottom padding tightens from `48px` to `32px`, decorative header badge hides, feature grid collapses from 3 columns to `1fr`.

## 2. Section Anatomy

### Header (`.site-header`)

- **Left**: Brand lockup (`36×36px` `duckparq-icon.svg` + `1.5rem` two-tone `duckparq` wordmark, `12px` gap).
- **Right**: Status pill (`.badge`, e.g., `Early Preview`, `font-mono 0.72rem uppercase`) + optional theme toggle + `.btn-outline` (`GitHub` link with `1px solid var(--dp-border-default)`).

### Hero (`.hero`)

- Padding: `20px 0 48px`.
- **Eyebrow**: `.eyebrow` (`0.78rem`, `IBM Plex Mono`, uppercase, `letter-spacing: 0.1em`, Mist ink).
- **Headline (`h1`)**: `clamp(2.1rem, 5vw, 3.25rem)`, `max-width: 19ch`, `line-height: 1.12`, `letter-spacing: -0.03em`.
  - Dark mode: `#E5D4A0` (Butter) on `#262D3A` (Slate).
  - Light mode: `#262D3A` (Slate) on `#F7F5EF` (Parchment).
- **Subtitle (`.hero-subtitle`)**: `1.125rem`, `max-width: 62ch`, `line-height: 1.65`, secondary ink with `<strong>` highlighted in heading ink.
- **Actions (`.hero-actions`)**: Primary CTA (`.btn-primary`) + monospace secondary note (`.coming-soon-note`) or outline doc link.

### Feature Grid (`.features`)

- 3-column CSS grid: `grid-template-columns: repeat(3, minmax(0, 1fr))`, `gap: 18px`, `margin-bottom: 36px`.
- Each `.feature-card`:
  - Flat surface (`#2E3747` or `color-mix(in srgb, var(--mist) 6%, var(--slate))` in dark; `#FFFFFF` in light) with `1px solid var(--dp-border-subtle)`, `border-radius: 12px`, `padding: 22px 20px`.
  - Sequential mono index: `01 // ZERO CLUSTER OPS`, `02 // DROP-IN INGEST`, `03 // COLD STORAGE` (`0.72rem`, Mist ink).
  - Concise `h2` (`1.05rem`, `font-weight: 600`) + 2–3 line paragraph (`0.925rem`).

### Pipeline Strip (`.pipeline`)

- Full-width compact bar summarizing the data flow:
  `Pipeline  OTel / Datadog -> Go + DuckDB (hot) -> Parquet on S3 (cold) -> uPlot UI`
- Styling: `IBM Plex Mono` `0.82rem`, `border-radius: 10px`, `padding: 16px 20px`, `border: 1px solid var(--dp-border-subtle)`, arrows `->` in Mist ink.

### Architecture Diagram & Code Snippets (When Expanded)

- **Architecture Diagram**: Embed `assets/architecture/duckparq-architecture-dark.png` and `duckparq-architecture-light.png` via `<picture>` (or `data-theme`-switched `<img>`) inside a flat bordered frame (`border-radius: 12px`, `border: 1px solid var(--dp-border-subtle)`).
- **Quickstart / Install Code Blocks**: Use `--dp-bg-inset` (`#171C26` dark / `#F1F4F7` light), `IBM Plex Mono` `0.82rem`, `border-radius: 10px`, `1px solid var(--dp-border-subtle)`.

### Footer (`.site-footer`)

- Separated by `1px solid var(--dp-border-subtle)`, `padding-top: 24px`, flex row with muted note on the left and links (`MIT License`, `GitHub`) on the right with `text-decoration: underline; text-underline-offset: 3px` on hover.

---

## 3. Dark & Light Mode Mapping for `site/styles.css`

When adding light-mode support (`@media (prefers-color-scheme: light)` or `[data-theme="light"]`) to `site/styles.css`:

| Element | Dark Mode (`#262D3A` base) | Light Mode (`#F7F5EF` base) |
| :--- | :--- | :--- |
| Page background | `#262D3A` | `#F7F5EF` |
| Feature card / Pipeline surface | `color-mix(in srgb, #7697B2 6%, #262D3A)` | `#FFFFFF` |
| Pill / Outline hover surface | `color-mix(in srgb, #7697B2 12%, #262D3A)` | `#EFECE3` |
| H1 / H2 / `duck` wordmark | `#E5D4A0` | `#262D3A` |
| `parq` wordmark | `#7697B2` | `#7697B2` |
| Eyebrow / Pipeline label / Footer text | `#92B3CE` / `#7697B2` | `#4B6E8A` |
| Body copy | `#B6C5D4` (or `#7697B2`/`#E5D4A0` mix) | `#4A566B` |
| Primary CTA (`.btn-primary`) | bg `#E5D4A0`, ink `#262D3A`, hover `#D9C488` | bg `#262D3A`, ink `#E5D4A0`, hover `#343E50` |
| Outline button (`.btn-outline`) | border `#7697B2`, ink `#E5D4A0`, hover border `#E5D4A0` | border `rgba(38,45,58,0.22)`, ink `#262D3A`, hover border `#527694` |
| Card border | `rgba(118, 151, 178, 0.28)` | `rgba(38, 45, 58, 0.12)` |
