---
version: alpha
name: aether Neutral Zinc
description: Calm OKLCH neutral zinc floating-island identity with restrained 5% luminous brand highlights and in-app light/dark switching for the aether personal agent chat PWA and observability admin console.
---

# aether Design System

## Overview

**aether** is a long-lived personal AI companion built for daily private use rather than public marketing spectacle. The interface pairs a **95% low-noise OKLCH neutral Zinc floating-island chassis** with a **5% warm amber accent** and the signature fluffy golden zongzi brand icon (`/app-icon.png`), transitioning cleanly between crisp daylight white-on-zinc and flat obsidian dark mode (`#111114`).

Two surfaces share this single visual world while adapting their density to the job at hand:

- **Chat PWA** (`@frontend/src/styles/token.css` + Tailwind v4 utilities in TSX): Calm, reading-first, and distraction-free. A soft neutral outer frame (`5px` desktop inset) holds a `20px`-rounded floating island with borderless editorial assistant prose (`16px / 26px`), restrained neutral user bubbles, a frosted top-right utility dock (with built-in light/dark toggle), and a `26px`-rounded floating multimodal composer.
- **Observability & Admin Console** (`@admin/src/styles/token.css` + Tailwind v4 utilities in TSX): Crisp, utilitarian, and information-dense. Structured operational cards sit on a calm zinc canvas with `1px` translucent borders and compact sans/mono typography.

The emotional tone is **calm, sharp, personal, and unhurried** — never cluttered, never pure `#000000` black, and never flooded with decorative gradients.

## Colors

The palette uses **perceptually uniform OKLCH Zinc neutrals** (`#F5F5F5` / `#FFFFFF` / `#171717` in light mode; `#111114` / `#18181D` / `#FAFAFA` in dark mode) with transparent border and fill steps. Appearance defaults to `@media (prefers-color-scheme: dark)` and supports an in-app light/dark toggle (`html[data-theme]`, persisted in `localStorage`).

```yaml
colors:
  primary: "#171717"
  primary-hover: "#27272a"
  on-primary: "#fafafa"
  secondary: "#ff8400"
  on-secondary: "#ffffff"
  light:
    canvas: "#f5f5f5"
    surface: "#ffffff"
    surface-muted: "#f4f4f5"
    code-surface: "#f7f7f8"
    text: "#0a0a0a"
    text-secondary: "#3f3f46"
    text-muted: "#63636c"
    user-bubble: "#f4f4f5"
    user-text: "#0a0a0a"
    error: "#b91c1c"
    error-soft: "#fef2f2"
    warning: "#b45309"
  dark:
    primary: "#111114"
    on-primary: "#fafafa"
    canvas: "#111114"
    surface: "#18181d"
    surface-muted: "#222227"
    code-surface: "#1b1b20"
    text: "#fafafa"
    text-secondary: "#d4d4d8"
    text-muted: "#a1a1aa"
    user-bubble: "#202026"
    user-text: "#fafafa"
    error: "#f87171"
    error-soft: "#3b1c1c"
    warning: "#fbbf24"
```

- **Obsidian Primary & Zinc Floating Island (`{colors.primary}`, `{colors.light.canvas}`, `{colors.light.surface}`)**: In light mode, a soft `#F5F5F5` frame wraps a pure `#FFFFFF` `20px` island, with high-contrast `#171717` primary actions. In dark mode, the chat stream flattens onto `#111114` (`{colors.dark.canvas}`) to avoid muddy stacked gray washes, while elevated cards and popovers step cleanly to `#18181D` / `#222227` and primary actions invert to `#F4F4F5` with `#18181B` ink.
- **5% Brand Energy Accent (`{colors.secondary}`)**: Warm amber-orange (`#FF8400` light / `#FFA13D` dark) anchors active audio waveforms, quote indicator bars, analytics peak bars, and `20%` text selection tints without overwhelming reading surfaces.
- **Neutral Zinc Ink**: Primary body copy uses crisp neutral ink (`{colors.light.text}` / `{colors.dark.text}`), stepping down through secondary (`{colors.light.text-secondary}` / `{colors.dark.text-secondary}`) and muted metadata (`{colors.light.text-muted}` / `{colors.dark.text-muted}`).
- **Semantic Status & Categorical File Badges**: Light-mode file badges pair Tailwind `200`-level tinted surfaces with `600`-level ink; dark-mode badges pair `400`-level tints at `20%` opacity with `300`-level ink. Errors use `{colors.light.error}` / `{colors.dark.error}` on soft surfaces.
- **Extended Tokens**: Transparent borders (`--line`, `--line-strong`), 6-stop eased scroll-fade scrims (`--fade-top`, `--fade-bottom`), OKLCH ambient composer glows, and syntax highlighting tokens live in `@frontend/src/styles/token.css` and `@admin/src/styles/token.css`.

## Typography

aether uses a **clean geometric sans + monospace hierarchy** with a strict **three-weight discipline (`400 / 500 / 600` — avoiding heavy `700` bold)**. `Instrument Sans` and `JetBrains Mono` load via Google Fonts CSS2 in `frontend/index.html` through Cloudflare Fonts with system CJK fallbacks (`PingFang SC`, `Hiragino Sans GB`).

- **Golden Reading Rhythm (`body-chat`)**: `16px / 26px` (`1.625` line-height) at weight `400` for both chat prose and composer input on a standard `16px` (`1rem`) root scale, preventing iOS Safari/PWA input auto-zoom across every `<input>`, `<textarea>`, and `<select>`.
- **UI Chrome & Controls (`body-ui`, `label-md`, `label-sm`)**: `14px–15px / 20px` (`500` medium) for buttons, tabs, and navigation; `13px–13.5px / 18px` for secondary metadata; `12px–12.5px` for timestamps and uppercase code headers.
- **Headings (Loose-Top / Tight-Bottom)**: Markdown `H1–H6` (`24px / 20px / 17px / 16px`) use `600` semibold with generous top padding (`16px–28px`) and tight `4px` bottom padding so headings visually bind to their following paragraphs. Inline `<strong>` uses `500` medium.
- **Code & Technical Data (`code-md`)**: `JetBrains Mono` at `14px / 21px` (`1.5` ratio) for code blocks and inline snippets.

```yaml
typography:
  display-lg:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 32px
    fontWeight: 600
    lineHeight: 1.2
    letterSpacing: -0.02em
  headline-md:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 22px
    fontWeight: 600
    lineHeight: 1.3
    letterSpacing: -0.02em
  body-chat:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 16px
    fontWeight: 400
    lineHeight: 1.625
    letterSpacing: 0em
  body-ui:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 15px
    fontWeight: 400
    lineHeight: 1.45
  body-admin:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 13px
    fontWeight: 400
    lineHeight: 1.5
  label-md:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 15px
    fontWeight: 500
    lineHeight: 1.4
  label-sm:
    fontFamily: "'Instrument Sans', -apple-system, BlinkMacSystemFont, 'PingFang SC', ui-sans-serif, sans-serif"
    fontSize: 13px
    fontWeight: 500
    lineHeight: 1.38
  code-md:
    fontFamily: "'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace"
    fontSize: 14px
    fontWeight: 400
    lineHeight: 1.5
```

## Layout

Spacing follows a **4px base grid** with `2px / 3px / 5px / 6px / 10px` optical adjustments for controls and concentric shells.

- **Chat PWA (`@frontend/src/styles/token.css`)**: Anchored to the live Visual Viewport (`100dvh` + `env(safe-area-inset-*)`). On desktop, a `5px` outer neutral shell frames a `20px`-rounded floating island; on mobile (`< 700px`), the island runs edge-to-edge with `14px` horizontal safe padding. Both the virtualized message feed and floating composer share an aligned **`800px` max reading width**.
- **Admin Console (`@admin/src/styles/token.css`)**: Wide turn-grouped trace console (`<= 1280px`) on the neutral zinc canvas with compact `36px` inputs and crisp `1px` borders.

```yaml
spacing:
  xs: 4px
  sm: 8px
  md: 12px
  lg: 16px
  xl: 24px
  2xl: 32px
  chat-max-width: 800px
  reading-measure: 800px
```

## Elevation & Depth

Depth comes from **tonal surface separation, translucent borders, and whisper-soft OKLCH halos**, never heavy black drop shadows.

1. **Shell & Island Layer**: `#F5F5F5` outer shell framing a `#FFFFFF` island in light mode; unified flat `#111114` surface in dark mode.
2. **Scroll-Edge Layer**: Eased scroll-fade gradients (`--fade-top` at the top edge and `--fade-bottom` backing the composer zone) eliminate harsh linear cutoffs while keeping sticky long-message action strips crisp above the composer.
3. **Floating Layer**: Frosted utility dock (`--dock-bg`, `backdrop-blur-[12px]`), composer (`--composer-shadow` derived in OKLCH from `--text`), popovers (`--popover-shadow`), and modals (`--dialog-shadow`).
4. **Admin Containment**: Flat surface contrast with `1px solid var(--line)` outlines.

## Shapes

Strict **concentric border-radius progression (`R_outer = R_inner + padding`)**:

- `4px`: inline code chips, kbd keycaps
- `6px`: popover menu items, message action buttons
- `8px`: standard `36px` buttons, inputs, tabs triggers, admin controls
- `10px`: code blocks, tables, tabs lists, attachment cards
- `12px–16px`: account popovers (`12px`), modals & settings cards (`16px`), user bubbles (`18px`)
- `20px–26px`: desktop floating island (`20px` inside `5px` shell), floating composer (`26px`)
- `9999px`: frosted top-right utility dock, status pills, circular icon controls

```yaml
rounded:
  xs: 4px
  admin-control: 8px
  sm: 8px
  md: 10px
  lg: 16px
  xl: 24px
  full: 9999px
```

## Motion & Micro-interaction

Motion is **crisp, physical, and unified** around `cubic-bezier(0.22, 1, 0.36, 1)` (fast departure, smooth settle).

- **Allowed ambient loops**: Active connection loading ripple, thinking dots, active Read Aloud waveform/equalizer, and live admin status pulse.
- **Hover-revealed secondary controls**: Code-block copy controls remain hidden at rest (`opacity-0`) and reveal on hover/focus (`opacity-100`), staying visible during active feedback (`已复制`).
- **Reduced motion**: Every page honors `@media (prefers-reduced-motion: reduce)` by disabling loops and transitions while preserving clear static indicators.

| Token | Duration | Delay | Timing Function | Usage |
| :--- | :--- | :--- | :--- | :--- |
| `press-feedback` | `120ms` | `0ms` | `cubic-bezier(0.22, 1, 0.36, 1)` | Active press scale, quote keycap feedback |
| `state-change` | `160ms` | `0ms` | `cubic-bezier(0.32, 0.72, 0, 1)` | Hover, focus halo, border/opacity transitions |
| `surface-enter` | `200ms` | `0ms` | `cubic-bezier(0.22, 1, 0.36, 1)` | Popover, status tab, and drawer entry |

## Voice & Content Strategy

- **Brand Name & Mark**: Always lowercase `aether` paired with the project's original fluffy zongzi icon (`/app-icon.png`). Never reuse external reference product shapes.
- **Tone of Voice**: Direct, calm, and companionable — concise Simplified Chinese UI copy (`发送`、`重试`、`保存`、`复制`).
- **Iconography**: Single-silhouette `16px` line icons (`stroke-width: 1.6` in content/menus, `1.8` in primary dock) centered within a `24×24` safe box — never stacking two dense icons inside `16px`.

## Components

Canonical design tokens live in `@frontend/src/styles/token.css` and `@admin/src/styles/token.css`, mapped directly to Tailwind v4 semantic utilities.

```yaml
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.sm}"
    padding: 12px
  button-primary-hover:
    backgroundColor: "{colors.primary-hover}"
    textColor: "{colors.on-primary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.sm}"
    padding: 12px
  button-primary-dark:
    backgroundColor: "{colors.dark.on-primary}"
    textColor: "{colors.dark.primary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.sm}"
    padding: 12px
  button-secondary:
    backgroundColor: "{colors.light.surface}"
    textColor: "{colors.light.text-secondary}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.sm}"
    padding: 12px
  button-secondary-hover:
    backgroundColor: "{colors.light.surface-muted}"
    textColor: "{colors.light.text}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.sm}"
    padding: 12px
  button-secondary-dark:
    backgroundColor: "{colors.dark.surface-muted}"
    textColor: "{colors.dark.text-secondary}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.sm}"
    padding: 12px
  bubble-assistant-light:
    backgroundColor: "{colors.light.surface}"
    textColor: "{colors.light.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 12px
  bubble-assistant-dark:
    backgroundColor: "{colors.dark.canvas}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 12px
  bubble-user-light:
    backgroundColor: "{colors.light.user-bubble}"
    textColor: "{colors.light.user-text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 12px
  bubble-user-dark:
    backgroundColor: "{colors.dark.user-bubble}"
    textColor: "{colors.dark.user-text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 12px
  composer-light:
    backgroundColor: "{colors.light.surface}"
    textColor: "{colors.light.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.xl}"
    padding: 10px
  composer-dark:
    backgroundColor: "{colors.dark.surface}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.xl}"
    padding: 10px
  code-block-light:
    backgroundColor: "{colors.light.code-surface}"
    textColor: "{colors.light.text}"
    typography: "{typography.code-md}"
    rounded: "{rounded.md}"
    padding: 12px
  code-block-dark:
    backgroundColor: "{colors.dark.code-surface}"
    textColor: "{colors.dark.text}"
    typography: "{typography.code-md}"
    rounded: "{rounded.md}"
    padding: 12px
  admin-canvas-light:
    backgroundColor: "{colors.light.canvas}"
    textColor: "{colors.light.text-muted}"
    typography: "{typography.body-admin}"
    rounded: "{rounded.xs}"
    padding: 16px
  admin-canvas-dark:
    backgroundColor: "{colors.dark.canvas}"
    textColor: "{colors.dark.text-muted}"
    typography: "{typography.body-admin}"
    rounded: "{rounded.xs}"
    padding: 16px
  banner-error-light:
    backgroundColor: "{colors.light.error-soft}"
    textColor: "{colors.light.error}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.md}"
    padding: 12px
  banner-error-dark:
    backgroundColor: "{colors.dark.error-soft}"
    textColor: "{colors.dark.error}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.md}"
    padding: 12px
  notice-neutral-light:
    backgroundColor: "{colors.light.surface-muted}"
    textColor: "{colors.light.text-secondary}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.md}"
    padding: 10px
  notice-neutral-dark:
    backgroundColor: "{colors.dark.surface-muted}"
    textColor: "{colors.dark.text-secondary}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.md}"
    padding: 10px
  badge-warning-light:
    backgroundColor: "{colors.light.surface-muted}"
    textColor: "{colors.light.warning}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.full}"
    padding: 4px
  badge-warning-dark:
    backgroundColor: "{colors.dark.surface-muted}"
    textColor: "{colors.dark.warning}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.full}"
    padding: 4px
  loading-stage:
    backgroundColor: "{colors.light.canvas}"
    textColor: "{colors.light.text-muted}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.xs}"
    padding: 24px
```

- **Top-Left Brand Lockup & Top-Right Frosted Utility Dock**: Top-left floats the `24px` `aether` brand icon (`/app-icon.png`) + lowercase wordmark. Top-right houses Shared Files, Bookmarks, History Search, **In-App Light/Dark Theme Toggle**, divider, and Account popover (`p-1`, `36px` items, synced appearance toggle).
- **Messages & Quote Keycap**: Assistant prose renders borderless on the island canvas (`16px / 26px`) with loose-top/tight-bottom headings, progressive WebSocket streaming, and on-demand ```` ```openui ```` generative UI blocks (`@openuidev/react-lang`) styled natively with Neutral Zinc cards, metrics, charts, tables, steps, and segmented tabs. Bottom actions use uniform `28×28px` (`rounded-[6px]`) icon-only ghost buttons for Read Aloud, Copy, Bookmark (outline muted at rest, filled amber `--gold` when bookmarked), and Share as Image (`14px` line icons, `stroke-width: 1.6`, in-place `Copy → Check` feedback), separated by a `1px × 12px` hairline divider from borderless `13.5px` `500`-weight `展开全文 / 收起` text and a `12px / 16px` muted `tabular-nums` timestamp (`HH:mm` today, `昨天 HH:mm`, `M月D日 HH:mm`, or full `YYYY年M月D日 HH:mm`, hidden while streaming; image-only and file-only replies place the timestamp directly below the content, aligned left). In the live chat feed, tall assistant messages (`> 360px`) keep this bottom action strip sticky flush above the composer (`bg-island` with a `24px` top fade and bottom corner-sealing skirt while stuck, reverting cleanly to borderless at message end), while the `36px` (`40px` touch) scroll-to-bottom button aligns to the right edge of the `800px` reading track (lifting above an expanded inline Read Aloud bar); Read Aloud expands into a `10px`-rounded inline waveform bar, and Share as Image opens a frameless frosted-backdrop preview with a `20px`-rounded floating export card (independent light/dark card toggle, `2px × 24px` amber accent rule, and wrapped code blocks) paired with a floating frosted pill dock (`复制图片` / `保存 PNG` / mobile system share). User messages use soft neutral `18px` bubbles (`#F4F4F5` light / `#202026` dark) with flush-left borderless `13.5px` `展开全文 / 收起` inside the bubble and a right-aligned `12px / 16px` muted `tabular-nums` timestamp directly below the bubble (replacing centered top time separators). The floating quote keycap uses dedicated paired contrast tokens (`--quote-keycap-fg`: `#FAFAFA` on dark obsidian in light mode, `#18181B` on pearl white in dark mode), and dark media scrims always use fixed `--on-scrim` (`#FAFAFA`).
- **Chat images.** Show single images at their original aspect ratio, up to `232px` tall for the user and `468px × 312px` for the assistant. Place the user’s leading photos `6px` above the text bubble. Arrange two to eight photos in reading order in a grid up to `376px` wide with `4px` gaps and `16px` outer corners. Keep drafts and mixed file attachments in their compact trays with a simple, close-only preview.
- **Image viewer.** Sent photos, OpenUI images and shared photos open on the blurred `--lightbox-scrim` with a floating `32px` close button. Fit the entire image between the controls. Use a floating pill below the image for zoom, original size, reset, clockwise rotation and saving the original file. Support wheel, pinch and double-tap zoom. Drag to pan when enlarged. Within a message or gallery, show a count and side arrows, support arrow keys and allow horizontal swipes at fit size. Reset the view on each image change.
- **Floating Composer & Docked Drawers**: `26px`-rounded container (`p-2.5`) aligned to `800px` max width with OKLCH ambient focus glow, `32px` circular attach/microphone/send controls, `Ctrl ↵` keycap hint, in-place voice recording controls (compact `取消` + pulsing amber dot + `tabular-nums` timer replacing the shortcut hint while the microphone button morphs into an amber stop control, then collapses back to the normal bar with only the microphone button showing a loading spinner during transcription — keeping the text input unobstructed above), and docked status/credential/form drawers above. Inline notices in the chat feed or above the composer use borderless, icon-free soft strips (`bg-surface-muted` with `text-ink-secondary`, or `bg-error-soft` with `text-error`, `rounded-md`, `px-3 py-2.5`, `14px / 20px`) rather than boxed alert banners.
- **Auth Card**: Centered `380px` `20px`-rounded card (`p-6`), `56px` `AetherBrandIcon`, `40px` `16px`-font inputs & primary button, and an in-app top-right `34px` theme toggle button.

### OpenUI in chat

Design the whole reply first. Keep the assistant’s judgment in borderless prose at `16px / 26px`. Give each related group one surface. A card can combine metrics, a chart and a short interpretation without repeating the same numbers in prose.

- **Containment.** Use a single `16px` radius, `1px` line border, surface background and card shadow for a standalone panel. Use `20px` padding (`15px` on narrow screens). Inside a Card, remove child panels’ backgrounds, borders, shadows and padding. Separate related sections by `18px`, independent blocks by `12px` by default, and footer facts by a hairline.
- **Hierarchy.** Use `17px / 24px` semibold headings, `15px / 22px` step titles, `14px / 21px` details and `13px / 20px` secondary labels. Use tabular figures and keep units with values. Let long values wrap. Keep metric groups together with thin vertical separators and `19–24px` values.
- **Composition.** Pair a single tabbed card’s heading with its segmented control and allow wrapping. Align timeline times, markers and titles in shared columns. Align bar labels, tracks and values across rows. Keep the first table column left-aligned and the remaining values right-aligned. Scroll wide tables inside their own region. Use horizontal facts for short values and paired endpoints for a route.
- **Emphasis.** Reserve amber for the active step, highlighted bar or selected row. Keep badges neutral with semantic text. Use borderless, icon-free message strips for notes and the existing error surface for failures.
- **Charts.** Use equal intervals for ordered series, a zero baseline for area fills and the same category order for donut segments and their selectable legend. Pair marks with readable values and units. Show both the amount and target for progress.
- **Media.** Preserve the entire image for screenshots and QR codes. Crop only thumbnails and recommendation covers. Center muted `13px / 20px` captions `4px` below the image. In galleries, align the full image to the bottom center of a transparent 3∶2 area up to `378px × 252px`. Reserve the height of the tallest caption so the centered thumbnail strip stays still. Keep thumbnails up to `40px` wide and give the selected one a `1px` amber outline with a `2px` offset. Keep galleries, carousels and expandable details operable with native buttons or disclosure controls. Use a single surface around the carousel.
- **Rich cards.** Pair a visual with a short recommendation, separate quoted context from interpretation, and identify a link by its destination host. Compose overviews and multi-section answers from existing Card children.
- **Review.** Render complete replies with production typography and tokens in both themes at phone and desktop widths. Check standalone and embedded content, long labels, narrow layouts, tab changes and older replies that omit optional fields. Keep the same reading order and avoid nested frames.

## Do's and Don'ts

### Do
- **Do** consume Tailwind v4 semantic `@theme` tokens mapped from `@frontend/src/styles/token.css` and `@admin/src/styles/token.css` directly in TSX.
- **Do** keep typography within the `400 / 500 / 600` three-weight scale, `16px / 26px` chat reading rhythm (`>= 16px` on all form controls to prevent iOS auto-zoom), and loose-top/tight-bottom heading spacing.
- **Do** place theme switching inside the app UI (top-right utility dock, account menu, and login viewport corner) with `localStorage` persistence and `prefers-color-scheme` fallback.
- **Do** follow concentric border-radius (`R_outer = R_inner + padding`) and keep `16px` line icons to a single uncluttered silhouette (`stroke-width: 1.6–1.8`).
- **Do** use uniform `28×28px` icon-only ghost buttons (`14px` icon, `stroke-width: 1.6`) for message actions, borderless `13.5px` text for expand/collapse toggles, and dedicated foreground tokens (`--quote-keycap-fg`, `--on-scrim`) on fixed-dark or inverted surfaces.
- **Do** respect `@media (prefers-reduced-motion: reduce)` and mobile `env(safe-area-inset-*)` / Visual Viewport metrics.

### Don't
- **Don't** mix mismatched heights, radii, or text labels across adjacent message action buttons, or wrap long-message expand/collapse toggles in bulky centered pills or bordered boxes.
- **Don't** bind theme-flipping foreground tokens (`--on-forest`) onto fixed-dark scrims or inverted keycaps (causing black-on-black text in light mode).
- **Don't** flood surfaces with gradients, pure `#000000` black, or stacked semi-transparent gray washes in dark mode.
- **Don't** use `font-bold (700)` across routine UI copy or wrap assistant prose in heavy bordered cards.
- **Don't** stack two complex shapes inside a `16px` icon or copy external reference brand marks.
- **Don't** double-wrap pure media/file attachments or add decorative streaming text animations.
- **Don't** introduce colored alert boxes, tokens absent from `token.css` (such as warm yellow warning surfaces), or ops-style exclamation icons inside the chat stream, and don't mix English and Chinese copy in the same notice.
