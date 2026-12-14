---
name: Slide Deck (Vector PDF)
description: Create polished 16:9 presentations, pitch decks, or report slide decks delivered as vector PDF using sandbox HTML-to-PDF rendering, DOM overflow checks, and read_image visual QA (for editable .pptx, use pptx).
---

# Slide Deck (Vector PDF) Skill

Use this workflow whenever creating a presentation, slide deck, pitch deck, or report deck delivered as PDF. Call `launch_sandbox` first to use the preinstalled rendering toolchain inside the personal Linux computer.

## Toolchain Paths (in sandbox)
- Render & layout check: `node /opt/aether/skills/slides/render_slides.cjs <input.html> <output.pdf>`
- Thumbnail grid generator: `python3 /opt/aether/skills/slides/thumbnail.py <input.pdf> <preview_dir>`
- Local ECharts bundle (offline, vector SVG): `file:///opt/aether/node/node_modules/echarts/dist/echarts.min.js`

## 1. Plan Before Coding
1. Outline the narrative slide by slide so each slide communicates **one clear takeaway** with a concrete title (assertion/insight rather than vague topic labels).
2. Plan **layout diversity** across consecutive slides. Never repeat the same layout twice in a row. Alternate among:
   - Hero cover (dark or rich editorial surface, bold title, subtitle, metadata strip)
   - Asymmetric split (narrative left + big visual/chart/code right)
   - KPI / metric spotlight (2–4 high-contrast big numbers + brief context)
   - Comparison matrix / two-column contrast / structured table
   - Process timeline / architecture flow (inline SVG or clean numbered cards)
   - Data visualization slide (ECharts with `renderer: 'svg'`, `animation: false`)
   - Closing / takeaways / next steps slide
3. Keep information density disciplined: aim for 25–35% open whitespace, concise bullets (<= 15–20 words per item), and no walls of prose.

## 2. Visual System & Typography
Pick **one** cohesive palette suited to the topic (avoid generic purple-on-white gradients):
- Define CSS variables in `:root` for background, surface, border, primary text, muted text, and 1–2 accents.
- CJK & Latin font stack (preinstalled in sandbox):
  `font-family: "Noto Sans CJK SC", "Noto Sans SC", "Liberation Sans", "DejaVu Sans", sans-serif;`
  For editorial serif titles: `"Noto Serif CJK SC", "Noto Serif SC", Georgia, serif;`
  For code/metrics: `"DejaVu Sans Mono", monospace;`
- Minimum readable sizes on a `1280x720` canvas:
  - Cover title: `44–56px`
  - Slide title (`h1`/`h2`): `28–36px`
  - Card title: `18–22px`
  - Body text: `>= 16px` (preferred `17–19px`, line-height `1.45–1.55`)
  - Footnotes / badges / axis labels: `>= 12–13px`
- Use generous slide padding (`48px 56px`) and strong text-to-background contrast.

## 3. Mandatory HTML / CSS Print Rules
```css
@page {
  size: 1280px 720px;
  margin: 0;
}
* {
  box-sizing: border-box;
  -webkit-print-color-adjust: exact;
  print-color-adjust: exact;
}
html, body {
  margin: 0;
  padding: 0;
}
.slide {
  width: 1280px;
  height: 720px;
  position: relative;
  overflow: hidden;
  break-after: page;
  page-break-after: always;
}
.slide:last-child {
  break-after: auto;
  page-break-after: auto;
}
```
- Mark purely decorative background shapes (glow blobs, corner watermarks) with `data-decorative="true"` so overflow checks focus on real content.
- For ECharts, always initialize with `{ renderer: 'svg' }` and set `animation: false` so every chart prints as crisp vector graphics with no partial-animation frames.

## 4. Render, Overflow Check, and Visual QA Loop
1. Run `node /opt/aether/skills/slides/render_slides.cjs deck.html deck.pdf`.
   - This checks DOM bounding boxes (`scrollHeight > clientHeight`, clipped text, out-of-bounds elements, broken images) and verifies the exported PDF page count equals the `.slide` count.
   - If it reports any overflow or page-count mismatch, fix the HTML/CSS (shorten copy, adjust grid proportions, reduce card count) and re-run until it exits `0`.
2. Run `python3 /opt/aether/skills/slides/thumbnail.py deck.pdf ./preview`.
3. Inspect `./preview/thumbnails.png` (or `./preview/thumbnails-*.png`) using `read_image`.
   - For dense slides, charts, or any tile that looks tight, also inspect `./preview/slide-XX.png` directly with `read_image`.
   - Check: text truncation, awkward wrapping, low contrast, overlapping chart labels, unbalanced whitespace, or repetitive slide layouts.
4. Fix every visual flaw with targeted edits in `deck.html`, re-run `render_slides.cjs` and `thumbnail.py`, and **re-verify only the affected slides (or updated contact-sheet tiles)** with `read_image` instead of re-reading unchanged slides.

## 5. Delivery
- Call `upload_file` **only on the final `.pdf`** (e.g. `/mnt/workspace/slides/deck.pdf`). Embed the returned file source in OpenUI File or FileList. Upload alone does not display it.
- Keep HTML drafts, preview grids, and single-page PNGs inside `/mnt/workspace`; do not send intermediate files or thumbnails to chat unless the user asks for them.
