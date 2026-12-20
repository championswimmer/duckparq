# duckparq Brand Assets

The `duckparq` visual identity combines two motifs in a minimal, flat, 3-color muted-pastel system designed to remain crisp from `32×32` favicons up to full wordmark lockups:

- **DuckDB**: Unified geometric duck silhouette (`#E5D4A0`) with a negative-space eye cutout (`#262D3A`).
- **Apache Parquet**: Two staggered rows of slanted columnar bars (`#7697B2`) supporting the duck waterline inside a borderless rounded-square badge (`#262D3A`).

## Logo Variants

| Variant | Preview | Vector (SVG) | Raster (PNG) |
| :--- | :---: | :--- | :--- |
| **App Icon / Badge** | <img src="logo/duckparq-icon.svg" alt="duckparq icon" width="72" /> | [`duckparq-icon.svg`](logo/duckparq-icon.svg) | [`64px`](logo/png/duckparq-icon-64.png) · [`128px`](logo/png/duckparq-icon-128.png) · [`256px`](logo/png/duckparq-icon-256.png) · [`512px`](logo/png/duckparq-icon-512.png) |
| **Horizontal Lockup (Light)** | <img src="logo/duckparq-logo-light.svg" alt="duckparq horizontal light logo" width="220" /> | [`duckparq-logo-light.svg`](logo/duckparq-logo-light.svg) | [`1200×320`](logo/png/duckparq-logo-light.png) |
| **Horizontal Lockup (Dark)** | <img src="logo/duckparq-logo-dark.svg" alt="duckparq horizontal dark logo" width="220" /> | [`duckparq-logo-dark.svg`](logo/duckparq-logo-dark.svg) | [`1200×320`](logo/png/duckparq-logo-dark.png) |
| **Stacked Lockup (Light)** | <img src="logo/duckparq-stacked-light.svg" alt="duckparq stacked light logo" width="120" /> | [`duckparq-stacked-light.svg`](logo/duckparq-stacked-light.svg) | [`720×720`](logo/png/duckparq-stacked-light.png) |
| **Stacked Lockup (Dark)** | <img src="logo/duckparq-stacked-dark.svg" alt="duckparq stacked dark logo" width="120" /> | [`duckparq-stacked-dark.svg`](logo/duckparq-stacked-dark.svg) | [`720×720`](logo/png/duckparq-stacked-dark.png) |

## Color Palette

All brand assets strictly use **3 flat colors** with zero gradients:

| Token | Hex | Role |
| :--- | :--- | :--- |
| Muted Slate | `#262D3A` | Borderless badge background, negative-space eye cutout, and light-mode `duck` wordmark |
| Muted Pastel Butter | `#E5D4A0` | Unified duck silhouette and dark-mode `duck` wordmark |
| Muted Pastel Mist Blue | `#7697B2` | Slanted Parquet columnar bars and `parq` wordmark (light & dark modes) |

## Brand Guidelines

- **Minimum Digital Sizes**: Render the standalone icon at **32px** or larger (`64px` recommended for favicons/app tiles) and full lockups at **120px** wide or larger.
- **Clearspace**: Maintain padding around the badge equal to at least 20% of the icon width.
- **Background Usage**:
  - Use `duckparq-logo-light` / `duckparq-stacked-light` on white and light neutral surfaces.
  - Use `duckparq-logo-dark` / `duckparq-stacked-dark` on dark charcoal/slate surfaces.
  - `duckparq-icon` uses a borderless `#262D3A` rounded-square badge that reads cleanly on light backgrounds and pairs naturally with dark UI headers.
- **Don'ts**:
  - Do not use more than the 3 brand colors together, and never add internal gradients, drop shadows, glows, or bevels.
  - Do not stretch, squash, rotate, or alter the aspect ratio or icon-to-wordmark proportions.
  - Do not enclose lockups inside arbitrary boxes or extra borders.

## Architecture Diagrams

Scientific-style HTML+SVG architecture diagrams (`1440×840` canvas, rendered at `2×` HiDPI) with light and dark themes are maintained alongside the brand assets:

| Asset | Purpose |
| :--- | :--- |
| [`duckparq-architecture.html`](architecture/duckparq-architecture.html) | System & data flow HTML + SVG source (`?theme=light` / `?theme=dark`) |
| [`duckparq-architecture-light.png`](architecture/duckparq-architecture-light.png) | `2880×1680` light-mode PNG embedded in `README.md` |
| [`duckparq-architecture-dark.png`](architecture/duckparq-architecture-dark.png) | `2880×1680` dark-mode PNG embedded in `README.md` |
| [`duckparq-storage-architecture.html`](architecture/duckparq-storage-architecture.html) | Storage & data architecture HTML + SVG source (`?theme=light` / `?theme=dark`) |
| [`duckparq-storage-architecture-light.png`](architecture/duckparq-storage-architecture-light.png) | `2880×1680` light-mode storage PNG in `assets/architecture/` (and resized to `1600×933` PNG/WebP in `site/images/`) |
| [`duckparq-storage-architecture-dark.png`](architecture/duckparq-storage-architecture-dark.png) | `2880×1680` dark-mode storage PNG in `assets/architecture/` (and resized to `1600×933` PNG/WebP in `site/images/`) |

### Regenerating Architecture PNGs

Run this loop from the repository root. Both diagrams read [the shared design tokens](../design/tokens.css) and [the icon](logo/duckparq-icon.svg) from the checkout. Chrome needs access to Google Fonts for Schibsted Grotesk and Red Hat Mono.

```bash
for theme in light dark; do
  google-chrome --headless --password-store=basic --disable-gpu \
    --force-device-scale-factor=2 --window-size=1440,840 --hide-scrollbars \
    --virtual-time-budget=3000 \
    --screenshot="assets/architecture/duckparq-architecture-$theme.png" \
    "file://$PWD/assets/architecture/duckparq-architecture.html?theme=$theme"

  google-chrome --headless --password-store=basic --disable-gpu \
    --force-device-scale-factor=2 --window-size=1440,840 --hide-scrollbars \
    --virtual-time-budget=4000 \
    --screenshot="assets/architecture/duckparq-storage-architecture-$theme.png" \
    "file://$PWD/assets/architecture/duckparq-storage-architecture.html?theme=$theme"

  magick "assets/architecture/duckparq-storage-architecture-$theme.png" -resize 1600x933! \
    "site/images/duckparq-storage-architecture-$theme.png"
  cwebp -q 90 "site/images/duckparq-storage-architecture-$theme.png" \
    -o "site/images/duckparq-storage-architecture-$theme.webp"
done
```

## Regenerating PNGs

PNG exports are generated directly from the SVG sources using `rsvg-convert`:

```bash
rsvg-convert -w 64 -h 64 assets/logo/duckparq-icon.svg -o assets/logo/png/duckparq-icon-64.png
rsvg-convert -w 128 -h 128 assets/logo/duckparq-icon.svg -o assets/logo/png/duckparq-icon-128.png
rsvg-convert -w 256 -h 256 assets/logo/duckparq-icon.svg -o assets/logo/png/duckparq-icon-256.png
rsvg-convert -w 512 -h 512 assets/logo/duckparq-icon.svg -o assets/logo/png/duckparq-icon-512.png
rsvg-convert -w 1200 -h 320 assets/logo/duckparq-logo-light.svg -o assets/logo/png/duckparq-logo-light.png
rsvg-convert -w 1200 -h 320 assets/logo/duckparq-logo-dark.svg -o assets/logo/png/duckparq-logo-dark.png
rsvg-convert -w 720 -h 720 assets/logo/duckparq-stacked-light.svg -o assets/logo/png/duckparq-stacked-light.png
rsvg-convert -w 720 -h 720 assets/logo/duckparq-stacked-dark.svg -o assets/logo/png/duckparq-stacked-dark.png
```
