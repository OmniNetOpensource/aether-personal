---
name: PowerPoint Deck (Editable PPTX)
description: Create or edit native editable PowerPoint presentations (.pptx) using python-pptx when the user specifically asks for an editable .pptx file or supplies an existing .pptx deck (for PDF slide decks, use slides).
---

# PowerPoint Deck (Editable PPTX) Skill

Use this workflow when the user specifically wants an **editable `.pptx`** file or asks to revise an existing `.pptx` presentation. If the user asks for a presentation/slide deck without requiring `.pptx` editability, prefer the `slides` skill (HTML-to-vector-PDF) for higher layout precision. Call `launch_sandbox` first and work under `/mnt/workspace/`.

## 1. Editing Existing `.pptx` vs Creating From Scratch
- **Editing an existing `.pptx`**:
  1. Import via `sandbox_import_file` and inspect all slides, layouts, placeholders, text frames, notes, and embedded charts using `python-pptx`.
  2. Preserve the deck's existing slide master, theme colors, fonts, and layout geometry rather than recreating slides from blank boxes.
- **Creating a new `.pptx`**:
  1. Use widescreen 16:9 canvas: `prs.slide_width = Inches(13.333)`, `prs.slide_height = Inches(7.5)`.
  2. Outline the full story slide by slide first—one concrete takeaway per slide, action-oriented titles, and varied layouts across consecutive slides (cover, asymmetric two-column, KPI strip, comparison table, process steps, chart spotlight, closing).
  3. Keep generator scripts modular for multi-slide decks: separate slide content/copy (e.g. a `slides_data.json` file or small per-slide builder functions) from shared styling and rendering helpers so later revisions only touch the affected data or functions via targeted `sandbox_edit_file(command="str_replace")` rather than regenerating a long script from scratch.

## 2. Layout & Typography Rules (`python-pptx`)
- **Margins & grid**: Keep at least `0.6 in` outer padding (`left/right >= 0.6"`, `top >= 0.5"`, `bottom >= 0.45"`). Reserve generous whitespace (`25–35%` open canvas) and avoid wall-of-text bullet lists (`<= 4–5` concise points per content area).
- **Fonts (preinstalled in sandbox so LibreOffice preview matches)**:
  - Headings & body: `Noto Sans CJK SC` (or `Liberation Sans` for English-only)
  - Editorial serif: `Noto Serif CJK SC`
  - Monospace/metrics: `DejaVu Sans Mono`
- **Minimum readable font sizes**:
  - Cover title: `36–44 pt`
  - Slide title: `24–28 pt` bold
  - Section / card heading: `16–18 pt` bold
  - Body text: `>= 14 pt` (preferred `15–16 pt`)
  - Footnotes / captions / source tags: `>= 11 pt`
- **Text fitting & anti-overlap discipline**:
  - Always set `text_frame.word_wrap = True` and explicit `margin_left/right/top/bottom`.
  - Estimate line count conservatively (especially for CJK characters and bold headings) and leave vertical buffer in every bounding box so text never spills outside cards or collides with neighboring shapes.
  - Never place shapes at overlapping coordinates unless one is an explicit background card.
- **Native objects & visuals**:
  - Use native PowerPoint tables (`add_table`), native rounded cards (`MSO_SHAPE.ROUNDED_RECTANGLE`), and native charts (`add_chart`)—or embed crisp `250–300 DPI` transparent-background `matplotlib` PNG charts (with `Noto Sans CJK SC` configured) when custom visual styling is needed.
  - Pick one cohesive 3–4 color palette (canvas, elevated card surface, primary ink, 1–2 accents) with strong text contrast.

## 3. Mandatory Render & Visual QA Loop
Never deliver a `.pptx` blindly from Python coordinates—always render and inspect every slide:
1. Convert to PDF via isolated headless LibreOffice:
   `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to pdf --outdir /mnt/workspace/preview /mnt/workspace/deck.pptx`
2. Build PNG slides and a labeled thumbnail contact sheet:
   `python3 /opt/aether/skills/slides/thumbnail.py /mnt/workspace/preview/deck.pdf /mnt/workspace/preview/slides`
3. Inspect `/mnt/workspace/preview/slides/thumbnails.png` (and individual `slide-XX.png` for dense/chart slides) using `read_image`.
   - Look specifically for text overflowing cards, overlapping boxes, misaligned columns, cramped tables, tiny fonts, or broken CJK characters.
4. Fix every visual or copy issue with targeted edits to the affected data file or slide builder via `sandbox_edit_file(command="str_replace")` (never rewrite an entire multi-hundred-line generator script from scratch), re-export `.pptx` → PDF → PNG, and **re-verify only the affected slides (or updated contact-sheet tiles)** with `read_image` instead of re-reading unchanged slides.

## 4. Delivery
- Call `upload_file` **only on the final `.pptx`** (unless the user also asked for a PDF copy). Embed the returned file source in OpenUI File or FileList. Upload alone does not display it.
- Keep generator scripts, intermediate PDFs, and preview PNGs inside `/mnt/workspace`.
