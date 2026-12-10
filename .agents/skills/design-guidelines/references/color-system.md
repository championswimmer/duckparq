# Color System (Dark & Light)

Every color in `duckparq` is derived from the **3 logo colors** so the landing page (`duckparq.com`), dashboard (`app.duckparq.com`), and architecture diagrams feel unified as one product.

## 1. Brand Anchors

| Anchor | Hex | RGB | Primary Purpose |
| :--- | :--- | :--- | :--- |
| **Muted Slate** | `#262D3A` | `38, 45, 58` | Dark-mode surface & landing canvas; light-mode primary ink & primary CTA fill |
| **Muted Pastel Butter** | `#E5D4A0` | `229, 212, 160` | Dark-mode headings, KPIs & primary CTA fill; light-mode parchment tint & warm active washes |
| **Muted Pastel Mist Blue** | `#7697B2` | `118, 151, 178` | `parq` wordmark, borders, muted labels, structural accents & secondary telemetry series |

---

## 2. Dark Mode Palette (`[data-theme="dark"]`)

Dark Mode uses `#262D3A` as the structural card/header surface over a slightly deepened `#1E2430` dashboard canvas (while the landing page uses `#262D3A` directly as its flat editorial canvas).

### Surfaces

| CSS Variable | Hex / Value | Usage |
| :--- | :--- | :--- |
| `--dp-bg-canvas` | `#1E2430` | Dashboard app background behind cards |
| `--dp-bg-landing` | `#262D3A` | Landing page body canvas (exact brand Slate) |
| `--dp-bg-surface` | `#262D3A` | Cards, panels, sticky header, auth modals |
| `--dp-bg-elevated` | `#2E3747` | Hover states, pills, secondary buttons, popovers |
| `--dp-bg-inset` | `#171C26` | Inputs, code blocks, badge wells, filter inputs |

### Typography Ink (on `#262D3A` surface)

| CSS Variable | Hex | Contrast vs `#262D3A` | Usage |
| :--- | :--- | :--- | :--- |
| `--dp-text-heading` | `#E5D4A0` | `9.55:1` (AAA) | Page titles, H1/H2, KPI numbers, card titles |
| `--dp-text-primary` | `#F2EDE0` | `11.9:1` (AAA) | Body copy, table cells, form input values |
| `--dp-text-secondary` | `#B6C5D4` | `7.8:1` (AAA) | Subtitles, inactive nav labels, descriptions |
| `--dp-text-muted` | `#8AA4BC` | `5.3:1` (AA+) | Field hints, timestamps, placeholders, captions |

### Borders & Focus

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-border-subtle` | `rgba(118, 151, 178, 0.22)` | Card borders, header divider, horizontal rules |
| `--dp-border-default` | `rgba(118, 151, 178, 0.34)` | Input borders, outline buttons, control dividers |
| `--dp-border-strong` | `rgba(118, 151, 178, 0.55)` | Hover borders on interactive cards/buttons |
| `--dp-border-focus` | `#E5D4A0` | Keyboard focus border |
| `--dp-focus-ring` | `rgba(229, 212, 160, 0.24)` | `2px` focus ring shadow |

### Accents & Interactive States

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-wordmark-duck` | `#E5D4A0` | `duck` wordmark span |
| `--dp-accent-primary` | `#E5D4A0` | Spinner, active icon highlight |
| `--dp-accent-primary-ink` | `#E5D4A0` | Inline code chips, emphasized tokens |
| `--dp-accent-mist-ink` | `#92B3CE` (`5.8:1` AA+) | Small mono eyebrows (`01 // ...`), text links, badge labels |
| `--dp-butter-soft` | `rgba(229, 212, 160, 0.12)` | Subtle Butter tint behind badges/highlights |
| `--dp-mist-soft` | `rgba(118, 151, 178, 0.14)` | Subtle Mist tint behind pills/hover surfaces |
| `--dp-cta-bg` | `#E5D4A0` | Primary button background |
| `--dp-cta-hover` | `#D9C488` | Primary button hover background |
| `--dp-cta-ink` | `#262D3A` (`9.55:1` AAA) | Primary button text |
| `--dp-nav-active-bg` | `rgba(118, 151, 178, 0.16)` | Active tab pill fill |
| `--dp-nav-active-ink` | `#E5D4A0` | Active tab text & icon |
| `--dp-nav-active-border` | `rgba(229, 212, 160, 0.32)` | Active tab border |

---

## 3. Light Mode Palette (`[data-theme="light"]`)

Light Mode translates the 3 brand colors into a **warm butter-parchment canvas (`#F7F5EF`)** with crisp white paper surfaces (`#FFFFFF`), Muted Slate (`#262D3A`) ink, and darkened Mist/Ochre ink tokens so small text stays crisp and WCAG AA compliant.

> **Critical Light Mode Rule**: Never render raw `#E5D4A0` (Butter) as text or thin strokes on `#FFFFFF` or `#F7F5EF`—its contrast ratio is ~`1.4:1` (illegible). Use `#E5D4A0` in Light Mode **only** for soft background washes, dark-ink badge fills (`#262D3A` on `#E5D4A0`), or CTA text on `#262D3A` buttons. Use `#7A6226` (`--dp-accent-primary-ink`) when Butter-family ink is needed on light backgrounds.

### Surfaces

| CSS Variable | Hex / Value | Usage |
| :--- | :--- | :--- |
| `--dp-bg-canvas` | `#F7F5EF` | Warm butter-tinted parchment dashboard canvas |
| `--dp-bg-landing` | `#F7F5EF` | Light-mode landing page canvas |
| `--dp-bg-surface` | `#FFFFFF` | Crisp paper cards, sticky header, auth modals |
| `--dp-bg-elevated` | `#EFECE3` | Warm stone hover states, pills, secondary buttons |
| `--dp-bg-inset` | `#F1F4F7` | Cool mist-slate inset for inputs, code chips, wells |

### Typography Ink (on `#FFFFFF` / `#F7F5EF`)

| CSS Variable | Hex | Contrast vs `#FFFFFF` / `#F7F5EF` | Usage |
| :--- | :--- | :--- | :--- |
| `--dp-text-heading` | `#262D3A` | `13.8:1` / `12.7:1` (AAA) | Page titles, H1/H2, KPI numbers, card titles |
| `--dp-text-primary` | `#262D3A` | `13.8:1` / `12.7:1` (AAA) | Body copy, table cells, form input values |
| `--dp-text-secondary` | `#4A566B` | `7.4:1` / `6.8:1` (AAA) | Subtitles, inactive nav labels, descriptions |
| `--dp-text-muted` | `#5C7085` | `5.1:1` / `4.7:1` (AA) | Field hints, timestamps, placeholders, captions |

### Borders & Focus

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-border-subtle` | `rgba(38, 45, 58, 0.11)` | Card borders, header divider, horizontal rules |
| `--dp-border-default` | `rgba(38, 45, 58, 0.18)` | Input borders, outline buttons, control dividers |
| `--dp-border-strong` | `rgba(118, 151, 178, 0.65)` | Hover borders on interactive cards/buttons |
| `--dp-border-focus` | `#527694` | Keyboard focus border |
| `--dp-focus-ring` | `rgba(118, 151, 178, 0.28)` | `2px` focus ring shadow |

### Accents & Interactive States

| CSS Variable | Value | Usage |
| :--- | :--- | :--- |
| `--dp-wordmark-duck` | `#262D3A` | `duck` wordmark span |
| `--dp-accent-primary` | `#A68635` | Spinner, active icon highlight |
| `--dp-accent-primary-ink` | `#7A6226` (`5.8:1` AA+) | Inline code chips, emphasized ochre-butter tokens |
| `--dp-accent-mist-ink` | `#4B6E8A` (`5.4:1` AA+) | Small mono eyebrows (`01 // ...`), text links, badge labels |
| `--dp-butter-soft` | `rgba(229, 212, 160, 0.34)` | Warm Butter surface tint on light cards |
| `--dp-mist-soft` | `rgba(118, 151, 178, 0.14)` | Cool Mist surface tint on light cards |
| `--dp-cta-bg` | `#262D3A` | Primary button background (echoes icon badge) |
| `--dp-cta-hover` | `#343E50` | Primary button hover background |
| `--dp-cta-ink` | `#E5D4A0` (`9.55:1` AAA) | Primary button text (Butter on Slate) |
| `--dp-nav-active-bg` | `rgba(229, 212, 160, 0.36)` | Active tab pill fill |
| `--dp-nav-active-ink` | `#262D3A` | Active tab text & icon |
| `--dp-nav-active-border` | `rgba(166, 134, 53, 0.42)` | Active tab border |

---

## 4. Semantic Status Colors (Muted Pastel)

Status tones remain desaturated to harmonize with `#262D3A`, `#E5D4A0`, and `#7697B2`. Never use neon `emerald-400`, `amber-400`, or `rose-500`.

| Status | Token Group | Dark Mode | Light Mode | Usage |
| :--- | :--- | :--- | :--- | :--- |
| **Healthy / OK / 2xx** | `--dp-status-ok`<br>`--dp-status-ok-ink`<br>`--dp-status-ok-bg`<br>`--dp-status-ok-border` | `#88B89D`<br>`#9BC7AE`<br>`rgba(136, 184, 157, 0.12)`<br>`rgba(136, 184, 157, 0.32)` | `#3D8361`<br>`#2B6649`<br>`rgba(61, 131, 97, 0.10)`<br>`rgba(61, 131, 97, 0.28)` | API online dot, password checkmarks, 2xx status |
| **Warning / Slow / 4xx** | `--dp-status-warn-ink`<br>`--dp-status-warn-bg`<br>`--dp-status-warn-border` | `#E5D4A0`<br>`rgba(229, 212, 160, 0.11)`<br>`rgba(229, 212, 160, 0.34)` | `#735B20`<br>`rgba(229, 212, 160, 0.34)`<br>`rgba(166, 134, 53, 0.45)` | Env warnings, 4xx badges, First-Time Setup pill |
| **Error / Critical / 5xx** | `--dp-status-err`<br>`--dp-status-err-ink`<br>`--dp-status-err-bg`<br>`--dp-status-err-border` | `#E08B86`<br>`#ECA4A0`<br>`rgba(224, 139, 134, 0.12)`<br>`rgba(224, 139, 134, 0.34)` | `#B54B45`<br>`#963833`<br>`rgba(181, 75, 69, 0.09)`<br>`rgba(181, 75, 69, 0.28)` | Auth errors, 5xx spans, error rate chart series |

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
    if (meta) meta.setAttribute("content", theme === "light" ? "#F7F5EF" : "#1E2430");
  })();
</script>
```

---

## 6. Tailwind CSS v4 `@theme inline` Bridge

In `web/src/index.css` (Tailwind v4 with `@tailwindcss/vite`), always use **`@theme inline`** when mapping `--color-dp-*` utilities to `var(--dp-*)`:

```css
@import "tailwindcss";
@custom-variant dark (&:where([data-theme="dark"], [data-theme="dark"] *));

@theme inline {
  --font-sans: var(--dp-font-sans);
  --font-mono: var(--dp-font-mono);
  --color-dp-canvas: var(--dp-bg-canvas);
  --color-dp-surface: var(--dp-bg-surface);
  /* ... */
}
```

> **Why `@theme inline`?** Standard `@theme` emits static variable copies at `:root`, which breaks runtime overrides when `[data-theme="light"]` changes the underlying `--dp-*` variables. `@theme inline` inlines `var(--dp-*)` directly into utility classes so theme toggles take effect instantaneously.
