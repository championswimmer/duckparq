# Typography, Spacing & Elevation

## 1. Font Stacks

`duckparq` pairs a digital-first neo-grotesque (**Schibsted Grotesk**, variable `400..900` with true italics and `tnum`) with an open-aperture technical monospace (**Red Hat Mono**, variable `400..700` with true italics):

```css
--dp-font-sans: 'Schibsted Grotesk', -apple-system, BlinkMacSystemFont, 'Segoe UI', Helvetica, Arial, sans-serif;
--dp-font-mono: 'Red Hat Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
```

### Google Fonts Import (`index.html`)

```html
<link rel="preconnect" href="https://fonts.googleapis.com" />
<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin />
<link
  rel="stylesheet"
  href="https://fonts.googleapis.com/css2?family=Red+Hat+Mono:ital,wght@0,400..700;1,400..700&family=Schibsted+Grotesk:ital,wght@0,400..900;1,400..900&display=swap"
/>
```

---

## 2. Type Scales

The landing page (`site/`) uses an editorial, bold scale leveraging `Schibsted Grotesk`'s heavier display weights (`700–800`). The dashboard (`web/`) uses a compact, high-density operational scale so telemetry tables, charts, and trace waterfalls fit comfortably on one screen.

### Landing Page Scale (`duckparq.com`)

| Element | Font | Size | Weight | Line Height | Tracking |
| :--- | :--- | :--- | :--- | :--- | :--- |
| Hero H1 | Sans | `clamp(2.15rem, 5vw, 3.25rem)` | `800` | `1.10` | `-0.035em` |
| Wordmark | Sans | `1.5rem` (`24px`) | `700` | `1.0` | `-0.04em` |
| Hero Lead | Sans | `1.125rem` (`18px`) | `400` (`700` strong) | `1.65` | `0` |
| Card Title (`h2`) | Sans | `1.08rem` (`17.3px`) | `700` | `1.3` | `-0.02em` |
| Card Body | Sans | `0.925rem` (`14.8px`) | `400` | `1.55` | `0` |
| Mono Eyebrow | Mono | `0.78rem` (`12.5px`) | `600` | `1.2` | `0.10em` (uppercase) |
| Badge / Pipeline | Mono | `0.72rem–0.80rem` | `500–600` | `1.4` | `0.08em` (badges) |

### Dashboard App Scale (`app.duckparq.com`)

| Element | Font | Size | Weight | Line Height | Tracking |
| :--- | :--- | :--- | :--- | :--- | :--- |
| Page Title (`h1`) | Sans | `1.25rem` (`20px`) | `600` | `1.25` | `-0.02em` |
| Auth Title (`h1`) | Sans | `1.125rem` (`18px`) | `600` | `1.25` | `-0.02em` |
| KPI Value | Sans | `1.5rem` (`24px`) | `600` | `1.2` | `-0.02em` (`tabular-nums`) |
| Section / Card Title | Sans | `0.875rem–1rem` | `600` | `1.35` | `-0.01em` |
| Body / Nav / Inputs | Sans | `0.875rem` (`14px`) | `400–500` | `1.5` | `0` |
| Subtitle / Helper | Sans | `0.75rem` (`12px`) | `400` | `1.5` | `0` |
| Mono Eyebrow | Mono | `0.6875rem` (`11px`) | `500` | `1.2` | `0.08em` (uppercase) |
| Mono Pill / Tag | Mono | `0.6875rem` (`11px`) | `500` | `1.2` | `0.04em–0.08em` |
| Chart Axis Ticks | Mono | `11px` | `400` | `1.2` | `0` (`tabular-nums`) |

---

## 3. Numeric & Signature Conventions

1. **Mandatory `tabular-nums`**: Apply `font-variant-numeric: tabular-nums` (Tailwind `tabular-nums`) to every KPI figure, latency (`18.4ms`), throughput (`120/s`), timestamp, HTTP status code, log line number, and uPlot legend value so columns never jitter on live updates.
2. **Mono Eyebrows**:
   - Format: concise section or domain label (`Observability for side projects`, `Investigate · Traces`, `Config · Connect`)—avoid artificial `00 //`, `01 //` numbering prefixes.
   - Styling: `font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-mist-ink` (or `--dp-text-muted` for quiet column kickers).

---

## 4. Spacing, Radii & Flat Elevation

### Spacing Rhythm (4px base)

- **Compact controls & icon gaps**: `6px–12px` (`gap-1.5` to `gap-3`).
- **Card internal padding**:
  - Dashboard stat/chart cards: `16px–20px` (`p-4` to `p-5`).
  - Dashboard modal sheets & auth sheets: `20px–32px` (`p-5` to `p-6 sm:p-8`).
  - Landing page ruled capability columns: `28px 24px` (`padding-left: 0` / `padding-right: 0` on outer edges).
- **Section gaps**: `16px–24px` (`gap-4` to `space-y-6`) in the dashboard; `36px–52px` on the landing page.

### Border Radii

| Component | Token | Radius | Tailwind |
| :--- | :--- | :--- | :--- |
| Ruled toolbars, KPI strips, open tables, landing columns | — | `0px` | `rounded-none` |
| Chart progress tracks | `--dp-radius-xs` | `2px` | `rounded-[2px]` |
| Buttons, inputs, code chips, tag badges, status pills | `--dp-radius-sm` | `4px` | `rounded` |
| Quiet widget frames (`.dp-card`), inspectors (`.dp-inspector`), alerts | `--dp-radius-md` | `6px` | `rounded-md` |
| Auth / Onboarding / Editor sheets (`.dp-modal-card`) | `--dp-radius-lg` / `--dp-radius-xl` | `8px` | `rounded-lg` |
| Status indicator dots | `--dp-radius-pill` | `999px` | `rounded-full` |

### Flat Elevation & Border Discipline

- **Rules before boxes**:
  - Use `1px solid var(--dp-border-subtle)` horizontal and vertical rules directly on `--dp-bg-canvas` for toolbars, KPI strips, result tables, and landing-page sections.
  - Reserve `.dp-card` (`1px solid var(--dp-border-subtle)`, `6px` radius) for self-contained widgets, dashboard tiles, framed charts, and code snippets.
  - Active inspectors (`.dp-inspector`) and interactive controls (inputs, secondary buttons, toggles) use uniform `1px solid var(--dp-border-default)` and shift to `var(--dp-border-strong)` on hover.
  - Never add decorative `2px` top edge accents, rounded outer frames around static prose, or hover cues on non-interactive elements.
- **No heavy shadows**:
  - Dark mode cards have **`shadow-none`**—elevation comes solely from `#171E2B` resting on `#0F141D` with crisp `#243044` borders.
  - Light mode `#FFFFFF` cards on `#EEF2F6` / `#F2F5F9` may use a subtle hairline whisper (`0 1px 2px rgba(17, 24, 36, 0.06)`) and auth modals `0 1px 3px rgba(17, 24, 36, 0.08)`, cleared in dark mode via `dark:shadow-none`.
- **No gradients or glows**: Never use `bg-gradient-*`, radial spotlight glows, or colored box-shadow halos.

---

## 5. Motion

- Interactive color/border/background transitions use **`140ms ease`** (`transition duration-150`).
- Respect `@media (prefers-reduced-motion: reduce)` by disabling non-essential animations while keeping loading spinners functional.
