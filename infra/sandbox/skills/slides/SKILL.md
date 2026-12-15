---
name: Slide Deck (Vector PDF)
description: Create polished 16:9 presentations, pitch decks, or report slide decks delivered as vector PDF using sandbox HTML-to-PDF rendering, DOM overflow checks, and $DISPLAY_DIR visual QA (for editable .pptx, use pptx).
---

# Slide Deck (Vector PDF) Skill

Use this workflow whenever creating a presentation, slide deck, pitch deck, or report deck delivered as vector PDF. Work under `/mnt/workspace/slides/`.

## Toolchain Paths (Preinstalled in Sandbox)
- Render & layout check: `node /opt/aether/skills/slides/render_slides.cjs <input.html> <output.pdf>`
- Thumbnail grid generator: `python3 /opt/aether/skills/slides/thumbnail.py <input.pdf> <preview_dir>`
- Local ECharts bundle (offline, vector SVG): `file:///opt/aether/node/node_modules/echarts/dist/echarts.min.js`

## 1. Plan Before Coding
1. Outline the narrative slide by slide so each slide communicates **one clear takeaway** with an assertion/insight title.
2. Plan **layout diversity** across consecutive slides (never repeat the same layout twice in a row): hero cover, asymmetric split, KPI spotlight, comparison matrix/table, process timeline/architecture diagram, ECharts SVG visualization, closing takeaways.
3. Aim for 25–35% open whitespace, concise bullets (`<= 15–20` words), and zero walls of prose.

## 2. Visual System & Typography
Pick one cohesive palette suited to the topic:
- Define CSS variables in `:root` for background, surface, border, primary text, muted text, and 1–2 accents.
- Preinstalled font stacks:
  - Sans: `"Noto Sans CJK SC", "Noto Sans SC", "Liberation Sans", "DejaVu Sans", sans-serif`
  - Serif: `"Noto Serif CJK SC", "Noto Serif SC", Georgia, serif`
  - Mono: `"DejaVu Sans Mono", monospace`
- Minimum readable sizes on `1280x720`: cover `44–56px`, slide title `28–36px`, card title `18–22px`, body `>= 16px` (`17–19px`, line-height `1.45–1.55`), footnotes `>= 12–13px`.
- Generous slide padding (`48px 56px`) and strong contrast.

## 3. Mandatory HTML / CSS Print Rules
```css
@page { size: 1280px 720px; margin: 0; }
* { box-sizing: border-box; -webkit-print-color-adjust: exact; print-color-adjust: exact; }
html, body { margin: 0; padding: 0; }
.slide { width: 1280px; height: 720px; position: relative; overflow: hidden; break-after: page; page-break-after: always; }
.slide:last-child { break-after: auto; page-break-after: auto; }
```
- Mark decorative background elements with `data-decorative="true"`.
- Always initialize ECharts with `{ renderer: 'svg' }` and `animation: false`.

## 4. Render, Overflow Check, and Visual QA Loop
1. Run `node /opt/aether/skills/slides/render_slides.cjs deck.html deck.pdf`. Fix any DOM overflow or page-count mismatch until exit code is `0`.
2. Run `python3 /opt/aether/skills/slides/thumbnail.py deck.pdf ./preview`.
3. Copy `./preview/thumbnails*.png` (up to 4 per Bash call) into `$DISPLAY_DIR/` to inspect visually.
   - For dense slides, charts, or tight tiles, copy specific `./preview/slide-XX.png` files into `$DISPLAY_DIR/`.
4. Fix every visual flaw with targeted edits in `deck.html`, re-render, and re-verify only the affected slides.

## 5. Delivery
- Upload **only the final `.pdf`** via `curl -fsS -X POST "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" -F "file=@/mnt/workspace/slides/deck.pdf"` and embed the returned `source` in OpenUI `File` or `FileList`. Upload alone does not display it.
- Keep HTML drafts and preview PNGs inside `/mnt/workspace`.
