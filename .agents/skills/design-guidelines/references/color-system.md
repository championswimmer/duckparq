# Color System (Dark & Light)

Every color in `duckparq` traces back to the **3 immutable logo colors** (`#262D3A` Slate, `#E5D4A0` Butter, `#7697B2` Mist Blue) while stepping surface separation, hairline borders, and accent inks up for crisp functional contrast across both `site/` and `web/`.

## 1. Immutable Brand Anchors

| Anchor | Hex | RGB | Primary Purpose |
| :--- | :--- | :--- | :--- |
| **Muted Slate** | `#262D3A` | `38, 45, 58` | Logo badge fill, negative-space eye cutout, light-mode `duck` wordmark & primary CTA fill |
| **Muted Pastel Butter** | `#E5D4A0` | `229, 212, 160` | Unified duck silhouette & dark-mode `duck` wordmark |
| **Muted Pastel Mist Blue** | `#7697B2` | `118, 151, 178` | Parquet columnar bars & `parq` wordmark |

---

## 2. Dark Mode Palette (`[data-theme="dark"]`)

Dark Mode anchors on a deep slate-navy canvas (`#0F141D`) with crisp elevated panels (`#171E2B`), inset code/input wells (`#090D14`), solid hairline borders, high-contrast neutral headings (`#F8FAFC`), and warm gold (`#F0C654`) + steel-blue (`#7AB3E0`) functional signals.

### Surfaces

| CSS Variable | Hex / Value | Usage |
| :--- | :--- | :--- |
| `--dp-bg-canvas` | `#0F141D` | Dashboard app background behind cards |
| `--dp-bg-landing` | `#0F141D` | Landing page body canvas |
| `--dp-bg-surface` | `#171E2B` | Cards, panels, sticky header, auth modals |
| `--dp-bg-elevated` | `#212B3D` | Hover states, pills, secondary buttons, popovers |
| `--dp-bg-inset` | `#090D14` | Inputs, code blocks, badge wells, filter inputs |

### Typography Ink (on `#171E2B` surface)

| CSS Variable | Hex | Contrast vs `#171E2B` | Usage |
| :--- | :--- | :--- | :--- |
| `--dp-text-heading` | `#F8FAFC` | `15.97:1` (AAA) | Page titles, H1/H2, KPI numbers, card titles |
| `--dp-text-primary` | `#E6EDF5` | `14.16:1` (AAA) | Body copy, table cells, form input values |
| `--dp-text-secondary` | `#A6B7CC` | `8.17:1` (AAA) | Subtitles, inactive nav labels, descriptions |
| `--dp-text-muted` | `#849BB5` | `5.84:1` (AA+) | Field hints, timestamps, placeholders, captions |

### Borders & Focus

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-border-subtle` | `#243044` | Card borders, header divider, horizontal rules |
| `--dp-border-default` | `#33445E` | Input borders, outline buttons, control dividers |
| `--dp-border-strong` | `#4F6D91` | Hover borders on interactive cards/buttons |
| `--dp-border-focus` | `#F0C654` | Keyboard focus border |
| `--dp-focus-ring` | `rgba(240, 198, 84, 0.28)` | `2px` focus ring shadow |

### Accents & Interactive States

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-wordmark-duck` | `#E5D4A0` (`11.34:1` AAA) | `duck` wordmark span |
| `--dp-accent-primary` | `#F0C654` | Spinner, active icon highlight, root span bar |
| `--dp-accent-primary-ink` | `#F5D372` (`11.49:1` AAA) | Inline code chips, emphasized gold tokens |
| `--dp-accent-mist-ink` | `#7AB3E0` (`7.44:1` AAA) | Small mono eyebrows (`01 // ...`), text links, badge labels, child span bars |
| `--dp-butter-soft` | `rgba(240, 198, 84, 0.14)` | Subtle gold tint behind badges/highlights |
| `--dp-mist-soft` | `rgba(122, 179, 224, 0.15)` | Subtle steel-blue tint behind selected rows/pills |
| `--dp-cta-bg` | `#F0C654` | Primary button background |
| `--dp-cta-hover` | `#F7D473` | Primary button hover background |
| `--dp-cta-ink` | `#0F141D` (`11.34:1` AAA) | Primary button text |
| `--dp-nav-active-bg` | `rgba(240, 198, 84, 0.14)` | Active tab pill fill |
| `--dp-nav-active-ink` | `#F5D372` | Active tab text & icon |
| `--dp-nav-active-border` | `rgba(240, 198, 84, 0.42)` | Active tab border |

---

## 3. Light Mode Palette (`[data-theme="light"]`)

Light Mode uses a **cool slate-tinted canvas (`#EEF2F6` dashboard / `#F2F5F9` landing)** with crisp `#FFFFFF` paper cards, deep ink (`#111824` / `#1C2534`), and rich darkened ochre (`#8A5B06`) and steel-blue (`#1F5D8C`) accents so small text and controls remain crisp and WCAG AA+ compliant.

> **Critical Light Mode Rule**: Never render raw `#E5D4A0` (Butter) as text or thin strokes on `#FFFFFF` or `#F2F5F9`—its contrast ratio is ~`1.4:1` (illegible). Use `#E5D4A0` in Light Mode **only** for soft background washes or CTA text (`#F5D372`) on `#262D3A` buttons. Use `#8A5B06` (`--dp-accent-primary-ink`) when gold-family ink is needed on light backgrounds.

### Surfaces

| CSS Variable | Hex / Value | Usage |
| :--- | :--- | :--- |
| `--dp-bg-canvas` | `#EEF2F6` | Cool slate-tinted dashboard canvas |
| `--dp-bg-landing` | `#F2F5F9` | Light-mode landing page canvas |
| `--dp-bg-surface` | `#FFFFFF` | Crisp paper cards, sticky header, auth modals |
| `--dp-bg-elevated` | `#E4EAF1` | Slate hover states, pills, secondary buttons |
| `--dp-bg-inset` | `#F6F8FB` | Cool mist inset for inputs, code chips, wells |

### Typography Ink (on `#FFFFFF` / `#EEF2F6`)

| CSS Variable | Hex | Contrast vs `#FFFFFF` / `#EEF2F6` | Usage |
| :--- | :--- | :--- | :--- |
| `--dp-text-heading` | `#111824` | `17.80:1` / `15.79:1` (AAA) | Page titles, H1/H2, KPI numbers, card titles |
| `--dp-text-primary` | `#1C2534` | `15.40:1` / `13.66:1` (AAA) | Body copy, table cells, form input values |
| `--dp-text-secondary` | `#435268` | `7.94:1` / `7.06:1` (AAA) | Subtitles, inactive nav labels, descriptions |
| `--dp-text-muted` | `#556780` | `5.77:1` / `5.13:1` (AA+) | Field hints, timestamps, placeholders, captions |

### Borders & Focus

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-border-subtle` | `#D5DEE8` | Card borders, header divider, horizontal rules |
| `--dp-border-default` | `#BAC7D6` | Input borders, outline buttons, control dividers |
| `--dp-border-strong` | `#7D95B0` | Hover borders on interactive cards/buttons |
| `--dp-border-focus` | `#1D5C8C` | Keyboard focus border |
| `--dp-focus-ring` | `rgba(29, 92, 140, 0.22)` | `2px` focus ring shadow |

### Accents & Interactive States

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-wordmark-duck` | `#262D3A` (`13.83:1` AAA) | `duck` wordmark span |
| `--dp-accent-primary` | `#C88A16` | Spinner, active icon highlight, root span bar |
| `--dp-accent-primary-ink` | `#8A5B06` (`5.87:1` AA+) | Inline code chips, emphasized ochre-gold tokens |
| `--dp-accent-mist-ink` | `#1F5D8C` (`6.99:1` AA+) | Small mono eyebrows (`01 // ...`), text links, badge labels, child span bars |
| `--dp-butter-soft` | `rgba(229, 184, 75, 0.22)` | Warm gold surface tint on light cards |
| `--dp-mist-soft` | `rgba(31, 93, 140, 0.10)` | Cool steel-blue surface tint on light cards |
| `--dp-cta-bg` | `#262D3A` | Primary button background (echoes icon badge) |
| `--dp-cta-hover` | `#1B212C` | Primary button hover background |
| `--dp-cta-ink` | `#F5D372` (`9.51:1` AAA) | Primary button text (Gold on Slate) |
| `--dp-nav-active-bg` | `rgba(240, 198, 84, 0.26)` | Active tab pill fill |
| `--dp-nav-active-ink` | `#111824` | Active tab text & icon |
| `--dp-nav-active-border` | `rgba(184, 125, 20, 0.50)` | Active tab border |

---

## 4. Semantic Status Colors

Status tones provide clear operational signal contrast while remaining cohesive with the slate/blue/gold system. Never use neon `emerald-400`, `amber-400`, or `rose-500`.

| Status | Token Group | Dark Mode | Light Mode | Usage |
| :--- | :--- | :--- | :--- | :--- |
| **Healthy / OK / 2xx** | `--dp-status-ok`<br>`--dp-status-ok-ink`<br>`--dp-status-ok-bg`<br>`--dp-status-ok-border` | `#34C77B`<br>`#6EE0A2`<br>`rgba(52, 199, 123, 0.12)`<br>`rgba(52, 199, 123, 0.36)` | `#168A53`<br>`#0F6B3F`<br>`rgba(22, 138, 83, 0.10)`<br>`rgba(22, 138, 83, 0.34)` | API online dot, password checkmarks, 2xx status |
| **Warning / Slow / 4xx** | `--dp-status-warn`<br>`--dp-status-warn-ink`<br>`--dp-status-warn-bg`<br>`--dp-status-warn-border` | `#F0C654`<br>`#F5D372`<br>`rgba(240, 198, 84, 0.12)`<br>`rgba(240, 198, 84, 0.40)` | `#C88A16`<br>`#825505`<br>`rgba(240, 198, 84, 0.22)`<br>`rgba(184, 125, 20, 0.48)` | Env warnings, 4xx badges, First-Time Setup pill |
| **Error / Critical / 5xx** | `--dp-status-err`<br>`--dp-status-err-ink`<br>`--dp-status-err-bg`<br>`--dp-status-err-border` | `#F0645E`<br>`#FF948F`<br>`rgba(240, 100, 94, 0.13)`<br>`rgba(240, 100, 94, 0.40)` | `#D13834`<br>`#A62320`<br>`rgba(209, 56, 52, 0.09)`<br>`rgba(209, 56, 52, 0.34)` | Auth errors, 5xx spans, error rate chart series |

### Shared Elevation, Radii & Motion Tokens

| Token Group | Dark Mode | Light Mode | Usage |
| :--- | :--- | :--- | :--- |
| `--dp-shadow-card` / `--dp-shadow-modal` | `none` / `none` | `0 1px 2px rgba(17, 24, 36, 0.06)` / `0 1px 3px rgba(17, 24, 36, 0.08)` | Hairline light-mode card & modal elevation (`shadow-dp-card` / `shadow-dp-modal`) |
| `--dp-radius-{xs,sm,md,lg,xl,pill}` | `2px`, `4px`, `6px`, `8px`, `8px`, `999px` | `2px`, `4px`, `6px`, `8px`, `8px`, `999px` | Shared corner radii across `site/` and `web/` |
| `--dp-transition-fast` | `140ms ease` | `140ms ease` | Hover & border transitions |

---

## 5. Theme Switching & Zero-FOUC Initialization

Both `site/` and `web/` use the `data-theme` attribute on `<html>` (`"dark"` or `"light"`), persisted under `localStorage.getItem("duckparq-theme")`.

1. **Resolution order**:
   1. Explicit user preference stored in `localStorage("duckparq-theme")` (`"dark"` or `"light"`).
   2. OS preference via `window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark"`.
   3. Default fallback: `"dark"`.
2. **Inline `<head>` script** (runs synchronously before first paint to prevent flash of wrong theme):

```html
<script>
  (function () {
    var theme = "dark";
    try {
      var saved = localStorage.getItem("duckparq-theme");
      if (saved === "light" || saved === "dark") {
        theme = saved;
      } else if (
        window.matchMedia &&
        window.matchMedia("(prefers-color-scheme: light)").matches
      ) {
        theme = "light";
      }
    } catch (e) {}
    document.documentElement.dataset.theme = theme;
    document.documentElement.classList.toggle("dark", theme === "dark");
    var meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", theme === "light" ? "#EEF2F6" : "#0F141D");
  })();
</script>
```

---

## 6. Tailwind CSS v4 `@theme inline` Bridge

In `web/src/index.css` (Tailwind v4 with `@tailwindcss/vite`), import `./tokens.css` (synced from `design/tokens.css`) and use **`@theme inline`** when mapping `--color-dp-*` and `--shadow-dp-*` utilities to `var(--dp-*)`:

```css
@import "tailwindcss";
@import "./tokens.css";
@custom-variant dark (&:where([data-theme="dark"], [data-theme="dark"] *));

@theme inline {
  --font-sans: var(--dp-font-sans);
  --font-mono: var(--dp-font-mono);
  --color-dp-canvas: var(--dp-bg-canvas);
  --color-dp-surface: var(--dp-bg-surface);
  --shadow-dp-card: var(--dp-shadow-card);
  --shadow-dp-modal: var(--dp-shadow-modal);
  /* ... */
}
```

Shared `@layer components` primitives in `web/src/index.css` (`.dp-toolbar`, `.dp-stat-strip`, `.dp-section-head`, `.dp-empty`, `.dp-card`, `.dp-inspector`, `.dp-modal-card`, `.dp-input`, `.dp-btn-primary`, `.dp-btn-secondary`, `.dp-eyebrow`, `.dp-label`, `.dp-code-chip`, `.dp-alert-err`, `.dp-alert-warn`) build on these tokens so pages do not duplicate class strings or raw shadow values.

> **Why `@theme inline`?** Standard `@theme` emits static variable copies at `:root`, which breaks runtime overrides when `[data-theme="light"]` changes the underlying `--dp-*` variables. `@theme inline` inlines `var(--dp-*)` directly into utility classes so theme toggles take effect instantaneously.
