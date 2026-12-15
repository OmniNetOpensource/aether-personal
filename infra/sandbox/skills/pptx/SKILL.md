---
name: PowerPoint Deck (Editable PPTX)
description: Create or edit native editable PowerPoint presentations (.pptx) using python-pptx when the user specifically asks for an editable .pptx file or supplies an existing .pptx deck (for PDF slide decks, use slides).
---

# PowerPoint Deck (Editable PPTX) Skill

Use this workflow when the user specifically wants an **editable `.pptx`** file or asks to revise an existing `.pptx`. For PDF slide decks without editability requirements, prefer the `slides` skill. Work under `/mnt/workspace/`.

## 1. Editing Existing `.pptx` vs Creating From Scratch
- **Editing an existing `.pptx`**: Download via `curl -fsS -G "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" --data-urlencode "source=<oss://...>" -o /mnt/workspace/input.pptx`, inspect slides/layouts/placeholders with `python-pptx`, and preserve the existing slide master, theme colors, fonts, and geometry.
- **Creating a new `.pptx`**:
  1. Widescreen 16:9 canvas: `prs.slide_width = Inches(13.333)`, `prs.slide_height = Inches(7.5)`.
  2. Outline slide by slide with varied layouts across consecutive slides and one clear takeaway per slide.
  3. Separate slide content (e.g. `slides_data.json` or per-slide functions) from shared helpers so revisions only touch affected slides.

## 2. Layout & Typography Rules (`python-pptx`)
- Keep `>= 0.6"` outer padding and 25–35% open whitespace; avoid walls of bullets (`<= 4–5` concise points per content area).
- Use preinstalled fonts (`Noto Sans CJK SC`, `Noto Serif CJK SC`, `DejaVu Sans Mono`).
- Minimum readable sizes: cover `36–44 pt`, slide title `24–28 pt` bold, card heading `16–18 pt` bold, body `>= 14 pt` (`15–16 pt`), footnotes `>= 11 pt`.
- Always set `text_frame.word_wrap = True` and explicit margins; leave vertical buffer for CJK wrapping and avoid overlapping shapes.
- Use native tables, rounded cards, native charts, or crisp `250–300 DPI` transparent-background `matplotlib` PNGs.

## 3. Mandatory Render & Visual QA Loop
1. Convert to PDF via isolated headless LibreOffice:
   `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to pdf --outdir /mnt/workspace/preview /mnt/workspace/deck.pptx`
2. Build PNG slides and labeled contact sheet:
   `python3 /opt/aether/skills/slides/thumbnail.py /mnt/workspace/preview/deck.pdf /mnt/workspace/preview/slides`
3. Copy `thumbnails*.png` (and specific `slide-XX.png` for dense/chart slides, up to 4 per Bash call) into `$DISPLAY_DIR/` and check for overflow, overlapping boxes, misaligned columns, or broken CJK glyphs.
4. Fix defects with targeted edits, re-export `.pptx` → PDF → PNG, and re-verify only affected slides.

## 4. Delivery
- Upload **only the final `.pptx`** via `curl -fsS -X POST "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" -F "file=@/mnt/workspace/deck.pptx"` and embed the returned `source` in OpenUI `File` or `FileList`. Upload alone does not display it.
- Keep generator scripts, intermediate PDFs, and preview PNGs inside `/mnt/workspace`.
