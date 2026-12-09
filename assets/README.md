# duckparq Brand Assets

The `duckparq` visual identity combines four ideas in a flat, high-contrast badge designed to remain legible down to `64×64` and `32×32` icons:

- **DuckDB**: Bold geometric yellow duck silhouette (`#FFE600`) with rounded-pill orange bill (`#FF6900`).
- **Apache Parquet**: Staggered diagonal columnar bars (`#50ABF1`, `#7DD3FC`, `#2E86DE`) forming the pond surface.
- **Datadog**: Friendly mascot housed in a crisp rounded-square badge framed in purple (`#7C3AED` / `#632CA6`) with clean horizontal and stacked wordmark lockups (`duckparq`).
- **"Duck in a Park"**: Rolling green hills and a minimal 2-lobe park tree framing the duck floating on the Parquet pond.

## Logo Variants

| Variant | Preview | Vector (SVG) | Raster (PNG) |
| :--- | :---: | :--- | :--- |
| **App Icon / Badge** | <img src="logo/duckparq-icon.svg" alt="duckparq icon" width="72" /> | [`duckparq-icon.svg`](logo/duckparq-icon.svg) | [`64px`](logo/png/duckparq-icon-64.png) · [`128px`](logo/png/duckparq-icon-128.png) · [`256px`](logo/png/duckparq-icon-256.png) · [`512px`](logo/png/duckparq-icon-512.png) |
| **Horizontal Lockup (Light)** | <img src="logo/duckparq-logo-light.svg" alt="duckparq horizontal light logo" width="220" /> | [`duckparq-logo-light.svg`](logo/duckparq-logo-light.svg) | [`1200×320`](logo/png/duckparq-logo-light.png) |
| **Horizontal Lockup (Dark)** | <img src="logo/duckparq-logo-dark.svg" alt="duckparq horizontal dark logo" width="220" /> | [`duckparq-logo-dark.svg`](logo/duckparq-logo-dark.svg) | [`1200×320`](logo/png/duckparq-logo-dark.png) |
| **Stacked Lockup (Light)** | <img src="logo/duckparq-stacked-light.svg" alt="duckparq stacked light logo" width="120" /> | [`duckparq-stacked-light.svg`](logo/duckparq-stacked-light.svg) | [`720×720`](logo/png/duckparq-stacked-light.png) |
| **Stacked Lockup (Dark)** | <img src="logo/duckparq-stacked-dark.svg" alt="duckparq stacked dark logo" width="120" /> | [`duckparq-stacked-dark.svg`](logo/duckparq-stacked-dark.svg) | [`720×720`](logo/png/duckparq-stacked-dark.png) |

## Color Palette

| Token | Hex | Role | Inspiration |
| :--- | :--- | :--- | :--- |
| Duck Yellow | `#FFE600` | Hero duck silhouette | DuckDB |
| DuckLabs Orange | `#FF6900` | Duck bill | DuckDB / DuckLabs |
| Wing Amber | `#F59E0B` | Wing accent | DuckDB |
| Parquet Sky Blue | `#50ABF1` | Columnar pond bars (`#7DD3FC` / `#2E86DE` accents) | Apache Parquet |
| Datadog Purple | `#632CA6` | Light-mode `parq` wordmark | Datadog |
| Violet Ring / Dark Accent | `#7C3AED` / `#A78BFA` | Badge border (`#7C3AED`) & dark-mode `parq` wordmark (`#A78BFA`) | Datadog |
| Park Meadow Green | `#22C55E` | Rolling park hills & tree crown (`#16A34A` / `#15803D` / `#0F4C2E`) | "Duck in a park" |
| Deep Park Slate | `#19122B` | Badge interior, eye, & light-mode `duck` wordmark (`#0F172A` pond base) | DuckDB / Datadog |

## Brand Guidelines

- **Minimum Digital Sizes**: Render the standalone icon at **32px** or larger (`64px` recommended for favicons/app tiles) and full lockups at **120px** wide or larger.
- **Clearspace**: Maintain padding around the badge equal to at least 20% of the icon width.
- **Background Usage**:
  - Use `duckparq-logo-light` / `duckparq-stacked-light` on white and light neutral surfaces.
  - Use `duckparq-logo-dark` / `duckparq-stacked-dark` on dark charcoal/slate surfaces.
  - `duckparq-icon` uses a `#19122B` interior with a `#7C3AED` border so it maintains clear edge separation on both light and dark backgrounds.
- **Don'ts**:
  - Do not stretch, squash, rotate, or alter the aspect ratio.
  - Do not apply drop shadows, glows, bevels, or gradients.
  - Do not recolor elements outside the brand palette or change the proportions between the icon and wordmark.
  - Do not enclose lockups inside arbitrary boxes or extra borders.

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
