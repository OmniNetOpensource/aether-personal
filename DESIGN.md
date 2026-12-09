---
version: alpha
name: aether Forest Study
description: Warm forest-green, parchment-cream, and soft-gold visual identity for the aether personal agent chat PWA and observability admin console.
---

# aether Design System

## Overview

**aether** is a long-lived personal AI companion built for daily private use rather than public marketing spectacle. The interface evokes a **quiet botanical study desk at dusk**: a deep pine-forest desk mat framing warm cream note cards and amber-gold ink highlights, switching effortlessly into a lamp-lit nocturnal pine study when the operating system enters dark mode.

Two surfaces share this single visual world while adapting their density to the job at hand:

- **Chat & Memory PWA** (`@frontend/src/styles/token.css` + Tailwind v4 utilities in TSX): Calm, generous, and reading-first. A full-viewport forest canvas holds warm paper assistant bubbles, soft-gold user bubbles, and a floating rounded composer so a years-long conversation feels restful rather than crowded.
- **Observability & Admin Console** (`@admin/src/styles/token.css` + Tailwind v4 utilities in TSX): Crisp, utilitarian, and information-dense. Structured operational cards sit on a muted parchment ground with restrained borders and compact typography so traces and usage summaries can be scanned at a glance.

The emotional tone is **warm, grounded, attentive, and unhurried** — never neon, never sterile white-and-gray, and never decorative for its own sake.

## Colors

The palette is anchored by deep pine green (`primary`), warm butter-gold (`secondary`), cream paper surfaces, and pine-tinted ink — never pure `#000000` black or clinical `#FFFFFF` white. Light and dark modes switch automatically via `@media (prefers-color-scheme: dark)` without a manual theme toggle, preserving the same forest-and-gold identity across both appearances.

```yaml
colors:
  primary: "#204b32"
  primary-deep: "#173b29"
  primary-hover: "#2f5b3d"
  on-primary: "#fff4d6"
  secondary: "#f6cf83"
  on-secondary: "#173b29"
  light:
    canvas: "#f4f1e5"
    surface: "#fffcf4"
    surface-muted: "#ebe9d9"
    code-surface: "#f7f4e8"
    text: "#263d2d"
    text-secondary: "#4d624c"
    text-muted: "#606b53"
    user-bubble: "#f6cf83"
    user-text: "#1f3325"
    error: "#a34332"
    error-surface: "#fae8df"
    warning: "#806020"
    warning-surface: "#fff0c9"
  dark:
    primary: "#11251c"
    on-primary: "#f1efdf"
    canvas: "#101913"
    surface: "#202e24"
    surface-muted: "#2b3b2e"
    code-surface: "#17231b"
    text: "#ececde"
    text-secondary: "#c5d0bf"
    text-muted: "#a7b79e"
    user-bubble: "#514329"
    user-text: "#f5efe0"
    error: "#ffb49d"
    error-surface: "#452a23"
    warning: "#edce8b"
    warning-surface: "#393323"
```

- **Pine Forest (`{colors.primary}`, `{colors.primary-deep}`, `{colors.primary-hover}`)**: The architectural frame — chat viewport backdrop (enriched with an understated top warm-pine radial glow and soft top/bottom scroll edge fades), loading screen, light-mode primary actions, and focused audio controls. Paired exclusively with warm parchment-cream ink (`{colors.on-primary}`). In dark mode, the forest deepens to `{colors.dark.primary}` with `{colors.dark.on-primary}`, while primary CTA buttons shift to warm gold (`{colors.secondary}`) with deep forest ink (`{colors.on-secondary}`) so actions stand out clearly against dark pine surfaces.
- **Warm Gold (`{colors.secondary}`, `{colors.on-secondary}`)**: The signature human-presence accent — user bubbles in light mode, keyboard focus rings, global text selection and search/quote highlights, quote markers, and dark-mode speech play controls. Always paired with deep forest ink (`{colors.on-secondary}` / `{colors.light.user-text}`), never white text. Inside user bubbles, text selection and quote/search highlights invert to green (`--user-selection-bg` / `--user-selection-fg`: deep pine `{colors.primary}` with `{colors.on-primary}` in light mode, and sage green `#acd5ac` with `{colors.on-secondary}` in dark mode) so selections stay clearly legible against the gold and amber-olive bubble surfaces.
- **Warm Paper & Pine Surfaces**: Light mode stacks cream paper (`{colors.light.surface}`) over warm parchment (`{colors.light.canvas}`) and muted oat (`{colors.light.surface-muted}`); dark mode stacks soft pine-slate (`{colors.dark.surface}`) over deep moss (`{colors.dark.canvas}`) and elevated sage-slate (`{colors.dark.surface-muted}`).
- **Forest-Tinted Ink**: Primary body copy uses deep pine ink (`{colors.light.text}` / `{colors.dark.text}`), stepping down through secondary (`{colors.light.text-secondary}` / `{colors.dark.text-secondary}`) and muted metadata (`{colors.light.text-muted}` / `{colors.dark.text-muted}`).
- **Semantic Status**: Terracotta red (`{colors.light.error}` on `{colors.light.error-surface}`; `{colors.dark.error}` on `{colors.dark.error-surface}`) signals errors and failed requests. Ochre gold (`{colors.light.warning}` on `{colors.light.warning-surface}`; `{colors.dark.warning}` on `{colors.dark.warning-surface}`) signals warnings and in-flight notices.
- **Extended Tokens**: Subtle hairlines (`--line`, `--line-strong`), translucent scrims, speech waveform tones, and categorical file-type badge pairs live in `@frontend/src/styles/token.css` and `@admin/src/styles/token.css`.

## Typography

aether uses a **dual-font hierarchy** tailored to the Forest Study aesthetic: editorial serif prose for reading and writing, paired with crisp native system UI sans-serif for controls and operational tables. The serif fonts (`Newsreader` for Latin + `Noto Serif SC` for Simplified Chinese) are linked via Google Fonts CSS2 in `frontend/index.html` and served through **Cloudflare Fonts** as same-origin `/cf-fonts/` unicode-range subsets with `font-display: swap` and system serif fallbacks.

- **Chat & Memory Reading Stack (`--font-serif`)**: `'Newsreader', 'Noto Serif SC', Georgia, 'Songti SC', serif`. Chat bubbles and the message composer are set at **20px / 32px–34px** (`19px / 1.75` inside the Memories notebook modal) so serif strokes stay generous and restful over long sessions.
- **UI Chrome & Admin Operational Stack (`--font-sans`)**: `system-ui, -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif`. Top-dock controls, bubble action pills, modal chrome, and dense admin trace tables stay in crisp native sans-serif at **12px–15px**.
- **Code & Technical Data (`--font-mono`)**: `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace` for code blocks, inline code, tokens, timestamps, and diagnostic payloads.

```yaml
typography:
  display-lg:
    fontFamily: "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif"
    fontSize: 30px
    fontWeight: 600
    lineHeight: 1.25
    letterSpacing: -0.02em
  headline-md:
    fontFamily: "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif"
    fontSize: 24px
    fontWeight: 600
    lineHeight: 1.3
    letterSpacing: -0.01em
  body-chat:
    fontFamily: "'Newsreader', 'Noto Serif SC', Georgia, 'Songti SC', serif"
    fontSize: 20px
    fontWeight: 400
    lineHeight: 1.6
    letterSpacing: 0.005em
  body-ui:
    fontFamily: "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif"
    fontSize: 15px
    fontWeight: 400
    lineHeight: 1.5
  body-admin:
    fontFamily: "system-ui, -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif"
    fontSize: 13px
    fontWeight: 400
    lineHeight: 1.5
  label-md:
    fontFamily: "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif"
    fontSize: 14px
    fontWeight: 600
    lineHeight: 1.35
  label-sm:
    fontFamily: "system-ui, -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif"
    fontSize: 12px
    fontWeight: 600
    lineHeight: 1.35
  code-md:
    fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace"
    fontSize: 14px
    fontWeight: 400
    lineHeight: 1.6
```

## Layout

Spacing follows a **4px micro-unit and 8px primary rhythm**.

- **Chat PWA (`@frontend/src/styles/token.css`)**: Anchored to the live Visual Viewport (`100dvh` + `env(safe-area-inset-*)`) so mobile keyboards never clip the composer. The message feed scrolls smoothly behind a floating centered composer (max width `1040px`); assistant bubbles shrink-wrap content up to a comfortable `780px` reading measure, and user bubbles cap at `min(82%, 680px)` (`88%` below `700px`). Consecutive messages by the same speaker tighten to `4px`, while speaker switches breathe at `14px`.
- **Memories Dialog**: Clean two-column "Forest Study notebook" hosted inside a wide shared modal (`<= 1040px × 820px` on desktop, full visual viewport on mobile) — filterable file list on a warm muted sidebar with rounded paper-card active selection on the left (toggled on mobile), and a centered tactile paper Markdown card (`<= 780px`) resting on the parchment/moss canvas on the right, without nested tabs, breadcrumbs, or source editors.
- **Admin Console (`@admin/src/styles/token.css`)**: Wide turn-grouped trace console (`<= 1280px`) on the parchment/moss canvas with a minimal sticky account selector and refresh bar above reverse-chronological turns. Each turn pairs a bounded input anchor (`<= 780px`) with side-by-side chronological step cards (horizontally scrollable when 4+ steps, expanding to `<= 780px` for single-step turns).

```yaml
spacing:
  xs: 4px
  sm: 8px
  md: 12px
  lg: 16px
  xl: 24px
  2xl: 32px
  chat-max-width: 1040px
  reading-measure: 780px
```

## Elevation & Depth

Depth comes from **warm tonal layering and forest-tinted shadows**, never harsh black drop shadows or frosted neon glass.

1. **Ground Layer**: Deep forest green (`{colors.primary}` / `{colors.dark.primary}`) in chat, or warm parchment/moss canvas (`{colors.light.canvas}` / `{colors.dark.canvas}`) in admin and memory views.
2. **Surface Layer**: Warm cream paper (`{colors.light.surface}`) or dark pine-slate (`{colors.dark.surface}`) bubbles and cards. Every bubble pairs a delicate translucent border (`--bubble-border`) with a subtle 1px top inner highlight (`--bubble-highlight`) and soft forest-tinted ambient shadow (`rgb(12 36 23 / 8%)` in light mode) so cards feel like tactile stationery resting on a desk.
3. **Floating Layer**: The floating chat composer, modals, and popovers step up one elevation tier (`--composer-shadow`, `--popover-shadow`) and deepen slightly on `:focus-within` to confirm active input focus.
4. **Admin Containment**: Operational panels stay flatter — relying on surface contrast plus crisp `1px solid var(--line)` outlines rather than heavy shadows.

## Shapes

Corner geometry intentionally separates the **conversational** and **operational** surfaces:

- **Chat PWA**: Organic and tactile. Message bubbles use `20px` corners with grouped inner corners tucked asymmetrically to `6px–7px` so multi-bubble turns visually belong together. The floating composer uses `24px`, attachment/code cards use `12px–14px`, and utility buttons, pills, and audio controls use full pills (`9999px`).
- **Admin Console**: Structured and crisp. Inputs and buttons standardize on `7px` (`admin-control`), panels and cards use `8px–12px`, and status indicators use pills or circles.

```yaml
rounded:
  xs: 4px
  admin-control: 7px
  sm: 8px
  md: 12px
  lg: 20px
  xl: 24px
  full: 9999px
```

## Motion & Micro-interaction

Motion is **brief, physical, and purposeful**. Interactive feedback lands within `100ms–160ms` so clicks and hovers feel immediate; entering transient indicators decelerate smoothly (`180ms cubic-bezier(0.22, 1, 0.36, 1)`).

- **Allowed ambient loops**: Only active system-state signals — initial loading mascot bounce/ripple, active thinking dots, active Read Aloud waveform/progress, and live in-flight admin indicators.
- **No decorative motion**: Message replies render cleanly without artificial streaming/typewriter DOM animations.
- **Reduced motion**: Every page honors `@media (prefers-reduced-motion: reduce)` by disabling ambient loops and transitions while preserving clear static state indicators.

| Token | Duration | Delay | Timing Function | Usage |
| :--- | :--- | :--- | :--- | :--- |
| `press-feedback` | `100ms` | `0ms` | `cubic-bezier(0.2, 0.8, 0.2, 1)` | Active press, quote keycap, shadow response |
| `state-change` | `140ms` | `0ms` | `ease` | Hover, focus shadow, border/opacity transitions |
| `surface-enter` | `180ms` | `0ms` | `cubic-bezier(0.22, 1, 0.36, 1)` | Transient thinking or floating indicator entry |

## Voice & Content Strategy

- **Brand Name**: Always lowercase `aether` in chat UI, PWA titles, admin console, login emails, and assistant self-references. Never capitalize as `Aether` in product chrome.
- **Tone of Voice**: Direct, calm, and companionable — like a reliable colleague who respects your time. Avoid marketing hype, exclamation-mark cheerleading, and hollow filler.
- **Language & Copy**: Primary UI copy is natural, concise Simplified Chinese (`发送`、`重试`、`保存`、`复制`). Labels name the concrete action or state rather than vague words like `确定` or `提交`.
- **Empty, Loading, and Error States**: Loading shows the calm mascot with minimal status copy and a clean retry affordance on failure. Error messages state plainly what failed and what the user can do next; sending failures preserve draft input for one-click retry.
- **Technical Formatting**: Keep dates/timestamps unambiguous, code and model IDs in monospace, and token/cost/quota figures aligned for fast scanning.

## Components

Canonical design tokens live in `@frontend/src/styles/token.css` and `@admin/src/styles/token.css`, and components apply them directly via Tailwind v4 semantic utilities in TSX. Every component variant below encodes both light and dark surface pairings and meets WCAG AA text contrast.

```yaml
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.full}"
    padding: 12px
  button-primary-hover:
    backgroundColor: "{colors.primary-hover}"
    textColor: "{colors.on-primary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.full}"
    padding: 12px
  button-primary-dark:
    backgroundColor: "{colors.dark.primary}"
    textColor: "{colors.dark.on-primary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.full}"
    padding: 12px
  button-accent:
    backgroundColor: "{colors.secondary}"
    textColor: "{colors.on-secondary}"
    typography: "{typography.label-md}"
    rounded: "{rounded.full}"
    padding: 12px
  button-secondary:
    backgroundColor: "{colors.light.surface}"
    textColor: "{colors.light.text-secondary}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.admin-control}"
    padding: 12px
  button-secondary-hover:
    backgroundColor: "{colors.light.surface-muted}"
    textColor: "{colors.light.text}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.admin-control}"
    padding: 12px
  button-secondary-dark:
    backgroundColor: "{colors.dark.surface-muted}"
    textColor: "{colors.dark.text-secondary}"
    typography: "{typography.label-sm}"
    rounded: "{rounded.admin-control}"
    padding: 12px
  bubble-assistant-light:
    backgroundColor: "{colors.light.surface}"
    textColor: "{colors.light.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 16px
  bubble-assistant-dark:
    backgroundColor: "{colors.dark.surface}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 16px
  bubble-user-light:
    backgroundColor: "{colors.light.user-bubble}"
    textColor: "{colors.light.user-text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 16px
  bubble-user-dark:
    backgroundColor: "{colors.dark.user-bubble}"
    textColor: "{colors.dark.user-text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.lg}"
    padding: 16px
  composer-light:
    backgroundColor: "{colors.light.surface}"
    textColor: "{colors.light.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.xl}"
    padding: 12px
  composer-dark:
    backgroundColor: "{colors.dark.surface}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body-chat}"
    rounded: "{rounded.xl}"
    padding: 12px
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
    backgroundColor: "{colors.light.error-surface}"
    textColor: "{colors.light.error}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.sm}"
    padding: 12px
  banner-error-dark:
    backgroundColor: "{colors.dark.error-surface}"
    textColor: "{colors.dark.error}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.sm}"
    padding: 12px
  banner-warning-light:
    backgroundColor: "{colors.light.warning-surface}"
    textColor: "{colors.light.warning}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.sm}"
    padding: 12px
  banner-warning-dark:
    backgroundColor: "{colors.dark.warning-surface}"
    textColor: "{colors.dark.warning}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.sm}"
    padding: 12px
  loading-stage:
    backgroundColor: "{colors.primary-deep}"
    textColor: "{colors.on-primary}"
    typography: "{typography.body-ui}"
    rounded: "{rounded.xs}"
    padding: 24px
```

- **Floating Dock & Layered Account Menu**: Top-right chat utilities (Shared Files, History Search, Schedules, Account) group inside a single frosted deep-pine pill dock (`--dock-bg`, `--dock-border`, `--dock-highlight`) alongside the matching Read Aloud status pill. The Account popover separates identity header, icon-labeled navigation items, and a bottom terracotta sign-out action with hairline dividers.
- **Message Bubbles**: Assistant bubbles sit on warm paper (`bubble-assistant-light` / `bubble-assistant-dark`) left-aligned; user bubbles sit on warm gold / amber-olive (`bubble-user-light` / `bubble-user-dark`) right-aligned. Time separators render as compact frosted forest pills. Pure image/file bubbles collapse padding to `6px` so media never looks double-framed.
- **Inline Source Chips**: Markdown links carrying the `"source"` title render inline at the end of cited sentences as borderless, arrow-free full pills (`--source-chip-bg` / `--source-chip-fg`, transitioning to `--source-chip-hover-bg` / `--source-chip-hover-fg` on hover) in both Chat PWA and Admin Console, while ordinary prose links retain underlined accent text.
- **Floating Composer & Docked Drawers**: Rounded `24px` paper vessel over the scrolling feed with an optional horizontal single-row attachment tray above the text input and a clean bottom action bar whose send button switches from forest green (light) to warm gold (dark). Warm docked drawers (`--drawer-surface`, `18px` top corners, collapsible handle bar) slide directly out from behind the composer's top edge without blocking regular chat input: while the agent is actively thinking or running tools, a compact left-aligned bookmark status ear-tab (`14px` top corners, animated three-dot pulse + concise sans-serif status copy) peeks out from behind the composer's top-left edge—or tucks one tier further back in `--surface-muted` whenever docked drawers sit below it—replacing any in-feed thinking bubble; when the agent launches its cloud computer, a compact live picture-in-picture drawer appears (entire card clickable to open the frameless modal viewer and take over control; no redundant action buttons), automatically collapsing into a slim top bar above the credential drawer or generic form drawer (`@frontend/src/components/chat/composer/FormRequestDrawer.tsx`, supporting OTP autofill, confidential masked inputs, and multi-field structured controls) whenever the agent requests website credentials or user form input.
- **Modals, Drawers & Lightboxes**: Built on native `<dialog>` (`@frontend/src/components/ModalDialog.tsx`) and unified via shared Tailwind dialog/button primitives (`DIALOG_SURFACE_CLASS`, `DIALOG_CLOSE_CLASS`, `BTN_PRIMARY_CLASS`, `BTN_SECONDARY_CLASS`), `--dialog-backdrop`, `--dialog-shadow`, `20px` corners, consistent header dividers, icon close buttons, and `12px`-radius `--canvas` inputs with soft focus rings across Collector Tokens, Saved Credentials, History Search, Shared Files, Schedules, Memories, and nested Memories MCP; the live Desktop Viewer expands as a frameless 4:3 rounded viewport over a blurred pine scrim paired with a detached frosted deep-pine floating control island underneath—eliminating double window chrome—and illuminates a warm-gold outer glow ring while the user holds control.
- **Auth & OAuth Cards**: Login (`@frontend/src/components/login/LoginPage.tsx`) and OAuth authorization (`@frontend/src/components/oauth/OAuthAuthorizePage.tsx`) share the same forest-glow backdrop and centered `24px` paper card geometry (`50px` inputs, `12px` corners, unified primary/secondary buttons).
- **Assistant Action Bar & Inline Read Aloud Player**: Subtle dashed divider tucked inside text-bearing assistant bubbles holding compact pill actions (Read Aloud and Copy) left-aligned to the prose edge. Activating Read Aloud expands an embedded paper capsule with animated waveform bars and a forest/gold play toggle while keeping Copy accessible below; Read Aloud floats as a compact deep-forest pill in the top-right when scrolled out of view.
- **Admin Cards & Controls**: `1px solid var(--line)` bordered surfaces on the parchment/moss canvas, `7px`-radius inputs/buttons, and `3px` forest-border focus rings.

## Do's and Don'ts

### Do
- **Do** consume Tailwind v4 semantic `@theme` tokens mapped from `@frontend/src/styles/token.css` and `@admin/src/styles/token.css` directly in TSX instead of adding separate `.css` files or hardcoding raw hex values inside components.
- **Do** design every new view and component for **both light and dark `prefers-color-scheme`** from the start, checking WCAG AA contrast (`>= 4.5:1`) in both modes.
- **Do** keep chat prose in `--font-serif` at `20px` (`body-chat`) with comfortable line height and bounded reading width (`<= 780px`), while keeping UI controls and admin operational controls in crisp `--font-sans`.
- **Do** use warm pine-tinted shadows and top inner highlights in chat, and crisp `1px` borders in admin.
- **Do** respect `@media (prefers-reduced-motion: reduce)` and mobile `env(safe-area-inset-*)` / Visual Viewport metrics.
- **Do** keep `aether` lowercase everywhere in product copy and chrome.

### Don't
- **Don't** introduce cold generic grays, pure black (`#000000`), pure white (`#FFFFFF`), or purple/blue "AI neon" gradients and glows.
- **Don't** add a manual light/dark theme toggle or persisted theme preference; appearance always follows the OS.
- **Don't** load unsubsetted full CJK font binaries or block first paint on external font stylesheets; keep `font-display: swap` and rely on Cloudflare Fonts unicode-range subsets with clean system serif fallbacks.
- **Don't** put white text on warm gold (`{colors.secondary}`); always pair gold with deep pine ink (`{colors.on-secondary}`).
- **Don't** double-wrap media or file attachments inside padded cards inside padded bubbles, and don't add decorative streaming text animations or "Install App" banners inside chat.
- **Don't** mix chat's soft `20px–24px` pill/bubble language haphazardly into dense admin tables, or vice versa.
