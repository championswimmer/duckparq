# Landing Page Guidelines (`duckparq.com`)

Scope: `site/index.html`, `site/tokens.css` (synced from `design/tokens.css`), `site/styles.css`, and static assets under `site/`.

> **Token Source**: `site/index.html` loads `/tokens.css` before `/styles.css` and reads `--dp-bg-landing` via `getComputedStyle(document.documentElement)` to keep `<meta name="theme-color">` in sync without hardcoded hex values. `site/styles.css` consumes `var(--dp-radius-*)` and `var(--dp-transition-fast)` directly.

## 1. Layout & Page Geometry

The landing page follows an **editorial, ruled single-column** layout built around alignment, clear typographic hierarchy, and quiet `1px` rules directly on the canvas—never generic rounded cards, decorative accented top borders, or hover cues on static copy:

- **Container**: `max-width: 900px`, centered (`margin: 0 auto`), `padding: 28px 24px 48px`, `min-height: 100vh`, flex column so the footer rests cleanly at the bottom.
- **Mobile (`<= 640px`)**: `padding: 20px 18px 36px`, header spacing tightens, decorative header badge hides, `.features` collapses from 3 columns with vertical dividers to 1 column with horizontal separators, and `.pipeline` stacks into a vertical reading order.

## 2. Section Anatomy

### Header (`.site-header`)

- **Rule**: Separated from the hero by `border-bottom: 1px solid var(--dp-border-subtle)` (`padding-bottom: 20px`, `margin-bottom: 48px`).
- **Left**: Brand lockup (`36×36px` `duckparq-icon.svg` + `1.5rem` two-tone `duckparq` wordmark, `12px` gap).
- **Right**: Quiet inline status indicator (`.badge` with `7px` `.badge-dot` in `--dp-status-ok` + `Red Hat Mono 0.72rem` uppercase label in `--dp-text-muted`, no pill box or border) + `.theme-toggle` (`34×34px` Sun/Moon button, `border-radius: var(--dp-radius-sm)`) + `.btn-outline` (`GitHub` link with `1px solid var(--dp-border-default)` and `border-radius: var(--dp-radius-sm)`).

### Hero (`.hero`)

- Padding: `4px 0 52px`.
- **Eyebrow**: `.eyebrow` (`0.78rem`, `Red Hat Mono`, `600`, uppercase, `letter-spacing: 0.1em`, `--dp-accent-mist-ink`). Keep eyebrows concise and unnumbered (`Observability for side projects`).
- **Headline (`h1`)**: `clamp(2.15rem, 5vw, 3.25rem)`, `font-weight: 800`, `max-width: 19ch`, `line-height: 1.08`, `letter-spacing: -0.035em`, `--dp-text-heading`.
- **Subtitle (`.hero-subtitle`)**: `1.125rem`, `max-width: 62ch`, `line-height: 1.65`, `--dp-text-secondary` with `<strong>` highlighted in `--dp-text-heading`.
- **Actions (`.hero-actions`)**: Primary CTA (`.btn-primary`, `border-radius: var(--dp-radius-sm)`) + monospace secondary note (`.coming-soon-note`) or outline doc link.

### Capabilities Section (`.features`)

- Single editorial grid directly on the page canvas (`grid-template-columns: repeat(3, minmax(0, 1fr))`, `gap: 0`), bounded top and bottom by `1px solid var(--dp-border-subtle)` with open left/right edges.
- Each `.feature-item` (`padding: 28px 24px`, outer columns flush with container edges):
  - Separated on desktop by `border-left: 1px solid var(--dp-border-subtle)` (`border-top` on mobile `<= 640px`).
  - **No** raised surface background, **no** `border-radius`, **no** colored or `2px` top stroke, and **no** `:hover` border/color transitions on static copy.
  - Quiet mono kicker (`.feature-kicker`: `Zero cluster ops`, `Drop-in ingest`, `Cold storage` in `--dp-text-muted`, `0.72rem`, uppercase, `letter-spacing: 0.08em`), `h2` (`1.06rem`, `700`, `--dp-text-heading`), and 2–3 line paragraph (`0.925rem`, `--dp-text-secondary`).

### Pipeline Flow (`.pipeline`)

- Open ruled monospaced strip directly below `.features` (`border-bottom: 1px solid var(--dp-border-subtle); padding: 22px 0; margin-bottom: 48px;`):
  `Pipeline   OTel / Datadog → Go + DuckDB (hot) → Parquet on S3 (cold) → uPlot UI`
- Semantic `<ol class="pipeline-flow">` with stage names in `--dp-text-heading` (`600`), parenthetical tier roles in `--dp-text-muted` (`.pipeline-role`), and directional connectors (`→` on desktop, stacked vertical `↓` on `<= 640px` mobile) in `--dp-accent-mist-ink`.
- **No** outer card box and **no** individual borders around each step.

### Architecture Diagram & Code Snippets (When Expanded)

- **Architecture Diagram**: Embed `assets/architecture/duckparq-architecture-dark.png` and `duckparq-architecture-light.png` via `<picture>` (or `data-theme`-switched `<img>`) inside a crisp frame (`border-radius: var(--dp-radius-md)`, `border: 1px solid var(--dp-border-subtle)`).
- **Quickstart / Install Code Blocks**: Use `--dp-bg-inset` (`#090D14` dark / `#F6F8FB` light), `Red Hat Mono` `0.82rem`, `border-radius: var(--dp-radius-md)`, `1px solid var(--dp-border-subtle)`.

### Footer (`.site-footer`)

- Separated by `1px solid var(--dp-border-subtle)`, `padding-top: 20px`, flex row with `--dp-text-muted` note on the left and links (`MIT License`, `GitHub` in `--dp-accent-mist-ink`) on the right with `text-decoration: underline; text-underline-offset: 3px` on hover.

---

## 3. Dark & Light Mode Mapping for `site/styles.css`

| Element | Dark Mode (`#0F141D` base) | Light Mode (`#F2F5F9` base) |
| :--- | :--- | :--- |
| Page background | `#0F141D` | `#F2F5F9` |
| Control surface (`.btn-outline`, `.theme-toggle`) | `#171E2B` | `#FFFFFF` |
| Inset code well | `#090D14` | `#F6F8FB` |
| Hover surface | `#212B3D` | `#E4EAF1` |
| H1 / H2 / `strong` / pipeline stages | `#F8FAFC` | `#111824` |
| `duck` wordmark / `parq` wordmark | `#E5D4A0` / `#7697B2` | `#262D3A` / `#7697B2` |
| Eyebrow / pipeline arrows / footer link | `#7AB3E0` | `#1F5D8C` |
| Body copy | `#A6B7CC` | `#435268` |
| Hairline section rules & dividers | `#243044` | `#D5DEE8` |
| Primary CTA (`.btn-primary`) | bg `#F0C654`, ink `#0F141D`, hover `#F7D473` | bg `#262D3A`, ink `#F5D372`, hover `#1B212C` |
| Outline button (`.btn-outline`) | bg `#171E2B`, border `#33445E`, ink `#E6EDF5` | bg `#FFFFFF`, border `#BAC7D6`, ink `#1C2534` |
