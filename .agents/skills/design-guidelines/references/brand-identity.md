# Brand Identity & Assets

## 1. Dual-Motif Concept

The `duckparq` visual identity combines two technical motifs in a flat, geometric, 3-color system that stays crisp from `32×32` favicons up to full marketing headers:

1. **DuckDB**: Unified geometric duck silhouette in Muted Pastel Butter (`#E5D4A0`) with a negative-space eye cutout in Muted Slate (`#262D3A`).
2. **Apache Parquet**: Two staggered rows of slanted columnar bars in Muted Pastel Mist Blue (`#7697B2`) supporting the duck waterline inside a borderless rounded-square badge (`#262D3A`, `rx="108"` on a `512×512` viewBox).

## 2. Asset Inventory

All canonical brand assets live in `assets/logo/`, with runtime copies synced to `site/` and `web/public/`.

| Asset | Purpose | Locations |
| :--- | :--- | :--- |
| **App Icon / Badge** | Standalone icon, favicon, header mark | `assets/logo/duckparq-icon.svg`, `site/duckparq-icon.svg`, `site/favicon.svg`, `web/public/favicon.svg` |
| **App Icon PNGs** | Raster tiles (`64`, `128`, `256`, `512`) | `assets/logo/png/duckparq-icon-{64,128,256,512}.png`, `web/public/favicon-64.png` |
| **Horizontal Lockup (Dark)** | Full logo for dark backgrounds (`duck` `#E5D4A0`, `parq` `#7697B2`) | `assets/logo/duckparq-logo-dark.svg`, `assets/logo/png/duckparq-logo-dark.png`, `site/duckparq-logo-dark.svg` |
| **Horizontal Lockup (Light)** | Full logo for light backgrounds (`duck` `#262D3A`, `parq` `#7697B2`) | `assets/logo/duckparq-logo-light.svg`, `assets/logo/png/duckparq-logo-light.png` |
| **Stacked Lockup (Dark)** | Vertical badge + wordmark on dark surfaces (`720×720`) | `assets/logo/duckparq-stacked-dark.svg`, `assets/logo/png/duckparq-stacked-dark.png` |
| **Stacked Lockup (Light)** | Vertical badge + wordmark on light surfaces (`720×720`) | `assets/logo/duckparq-stacked-light.svg`, `assets/logo/png/duckparq-stacked-light.png` |
| **Architecture Diagram** | Scientific-paper system diagram (`1440×840`, light & dark) | `assets/architecture/duckparq-architecture.html`, `duckparq-architecture-{light,dark}.png` |

> Whenever the icon SVG changes, regenerate PNGs using `rsvg-convert` per `assets/README.md` and copy the updated SVG/64px PNG to `site/` and `web/public/`.

## 3. Wordmark Lockup Rules (HTML / React)

When rendering the lockup in HTML/React rather than embedding the static SVG lockup:

- **Icon + Wordmark gap**: `10px` (`gap-2.5`) at `32px` icon size (dashboard header); `12px` (`gap-3`) at `36px` icon size (landing page & auth cards).
- **Wordmark Typography**:
  - Font: `var(--dp-font-sans)` (`Schibsted Grotesk`)
  - Weight: `700` (`font-bold`)
  - Tracking: `-0.04em` (`tracking-[-0.04em]`)
  - Line height: `1` (`leading-none`)
- **Two-Tone Coloring**:
  - **Dark Mode**: `duck` = `#E5D4A0` (`--dp-wordmark-duck`), `parq` = `#7697B2` (`--dp-brand-mist`).
  - **Light Mode**: `duck` = `#262D3A` (`--dp-wordmark-duck`), `parq` = `#7697B2` (`--dp-brand-mist`).

```tsx
<div className="inline-flex items-center gap-2.5">
  <img src="/favicon.svg" alt="" className="h-8 w-8 shrink-0" width={32} height={32} />
  <span className="text-base font-bold tracking-[-0.04em] leading-none">
    <span className="text-dp-wordmark-duck">duck</span>
    <span className="text-dp-mist">parq</span>
  </span>
</div>
```

## 4. Minimum Sizes, Clearspace & Don'ts

- **Minimum Digital Sizes**:
  - Standalone icon (`duckparq-icon.svg`): `>= 32×32px` in UI (`>= 16×16px` only for browser tab favicons; `64px` for app tiles).
  - Horizontal lockup: `>= 120px` wide.
- **Clearspace**: Maintain clear padding around the icon badge of at least **20% of the icon width** (e.g., `>= 6.4px` around a `32px` icon).
- **Strict Don'ts**:
  - Never introduce gradients, drop shadows, outer glows, bevels, or 3D effects to the logo or UI surfaces.
  - Never wrap `duckparq-icon.svg` inside an extra bordered pill or box—the `#262D3A` rounded square *is* the container and reads cleanly on both `#F2F5F9`/`#FFFFFF` light surfaces and `#0F141D`/`#171E2B` dark surfaces.
  - Never stretch, squash, rotate, or recolor the duck silhouette or Parquet bars outside the 3 canonical brand colors (`#262D3A`, `#E5D4A0`, `#7697B2`). UI surface and functional text accents scale contrast around these anchors while keeping the logo immutable.

## 5. Visual Tone & Editorial Voice

`duckparq` feels like a **calm, precision developer instrument**—not a flashy SaaS marketing site or a neon-drenched NOC screen:

- **Concise & pragmatic**: Short, direct sentences explaining architecture honestly (`Buffered / Hot Tier`, `OTLP + DD`, `Parquet on S3`).
- **Scientific indexing**: Use `Red Hat Mono` section prefixes (`01 // TELEMETRY OVERVIEW`, `02 // DISTRIBUTED TRACES`, `03 // TIME-SERIES METRICS`) and ASCII pipeline arrows (`->`) to reinforce the engineering identity established in `site/` and `assets/architecture/duckparq-architecture.html`.
