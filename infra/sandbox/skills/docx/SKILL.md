---
name: Word Document (DOCX)
description: Create, edit, or format professional Word documents (.docx) with clean typography, styles, tables, headers/footers, and LibreOffice PDF + $DISPLAY_DIR visual verification before delivery.
---

# Word Document (DOCX) Skill

Use this workflow whenever creating, revising, or formatting a `.docx` deliverable (reports, proposals, memos, resumes, contracts, handbooks). Work under `/mnt/workspace/`.

## 1. Choose the Right Approach
- **New structured document**: Build programmatically with `python-docx` or convert clean Markdown via `pandoc` + a styled reference `.docx`.
- **Editing an existing `.docx`**: Download the attachment via `curl -fsS -G "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" --data-urlencode "source=<oss://...>" -o /mnt/workspace/input.docx`, inspect structure with `python-docx` (or `markitdown`), and preserve existing styles, numbering, and layout.
- **Reading / reviewing an existing `.docx`**: Extract text, tables, comments, and tracked changes cleanly (`python-docx` or `word/document.xml` / `word/comments.xml` via `zipfile`).

## 2. Document Design & CJK/Latin Typography
- **Page setup**: Default to A4 (`210mm x 297mm`) with `2.54cm` margins (tighten to `2.0cm` only for dense tables/resumes).
- **Fonts**: Set BOTH Latin and East Asian font attributes (`w:ascii`, `w:hAnsi`, `w:eastAsia`) on `Normal` and heading styles:
  - Sans: `Noto Sans CJK SC`
  - Serif: `Noto Serif CJK SC`
  - Mono: `DejaVu Sans Mono`
- **Visual hierarchy**: Use real Word styles (`Heading 1–3`, `Normal`, `List Bullet`, `List Number`), set `keep_with_next = True` on headings, use `1.25–1.45` line spacing and explicit paragraph spacing instead of blank paragraphs, and pick one restrained accent color.

## 3. Tables, Charts, Headers & Footers
- Set explicit column widths summing to usable page width, repeat table headers across page breaks (`w:tblHeader`), and prevent mid-row splits (`w:cantSplit`).
- Add headers and `PAGE` / `NUMPAGES` footers for multi-page documents (`different_first_page_header_footer = True`).
- Generate high-DPI (`200–300 DPI`) PNG charts with `matplotlib` (`Noto Sans CJK SC`, `axes.unicode_minus = False`), inspect in `$DISPLAY_DIR/`, then embed at explicit width (`<= 15.5cm`).

## 4. Mandatory Visual QA Loop
1. Convert to PDF with an isolated LibreOffice profile:
   `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to pdf --outdir /mnt/workspace/preview /mnt/workspace/output.docx`
2. Run a deterministic `pymupdf` (`fitz`) check for page count and empty/stub trailing pages (`len(text.strip()) < 20`).
3. Render contact sheets and page PNGs:
   `python3 /opt/aether/skills/slides/thumbnail.py /mnt/workspace/preview/output.pdf /mnt/workspace/preview/pages --cols 2 --max-per-grid 4 --dpi 120`
4. Copy `slide-*.png` (if `<= 4` pages) or `thumbnails*.png` first (if `> 4` pages) into `$DISPLAY_DIR/` (max 4 per Bash call) and check for CJK tofu boxes, orphan headings, table overflow, or clipped headers/footers.
5. Fix defects with targeted script edits, re-render, and re-inspect only affected pages.

## 5. Delivery
- Upload **only the final `.docx`** via `curl -fsS -X POST "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" -F "file=@/mnt/workspace/output.docx"` and embed the returned `source` in OpenUI `File` or `FileList`. Upload alone does not display it.
- Keep scripts, intermediate PDFs, and preview PNGs inside `/mnt/workspace`.
