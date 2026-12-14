---
name: Word Document (DOCX)
description: Create, edit, or format professional Word documents (.docx) with clean typography, styles, tables, headers/footers, and LibreOffice PDF + read_image visual verification before delivery.
---

# Word Document (DOCX) Skill

Use this workflow whenever creating, revising, or formatting a `.docx` deliverable (reports, proposals, memos, resumes, contracts, handbooks). Call `launch_sandbox` first and work under `/mnt/workspace/`.

## 1. Choose the Right Approach
- **New structured document**: Build programmatically with `python-docx` (full control over styles, tables, page setup, headers/footers, embedded charts/images) or convert clean Markdown via `pandoc` + a styled reference `.docx` when appropriate.
- **Editing an existing `.docx`**: Import the attachment via `sandbox_import_file` first, inspect structure with `python-docx` (or `markitdown` for a quick text overview), and preserve existing styles, numbering, and layout instead of rebuilding from scratch unless asked.
- **Reading / reviewing an existing `.docx`**: Extract text, tables, comments, and tracked changes cleanly (`python-docx` or inspecting `word/document.xml` / `word/comments.xml` via `zipfile`) so nothing in tables, headers, footers, or footnotes is missed.

## 2. Document Design & CJK/Latin Typography
- **Page setup**: Default to A4 (`210mm x 297mm`) with comfortable margins (`2.54cm` top/bottom, `2.54cm` left/right; tighten to `2.0cm` only for dense tables/resumes).
- **Fonts**: Always set BOTH Latin and East Asian font attributes (`w:ascii`, `w:hAnsi`, `w:eastAsia`) on the Normal style and headings so LibreOffice and Microsoft Word render CJK text cleanly without falling back to mismatched glyphs:
  - Clean modern sans: `Noto Sans CJK SC` (or `Liberation Sans` + `Noto Sans CJK SC`)
  - Formal editorial serif: `Noto Serif CJK SC`
  - Monospace/code: `DejaVu Sans Mono`
- **Visual hierarchy**:
  - Use real Word styles (`Heading 1`, `Heading 2`, `Heading 3`, `Normal`, `List Bullet`, `List Number`)—never simulate headings with bold normal paragraphs, so navigation panes and TOCs work properly.
  - Set `keep_with_next = True` on all headings so no heading is orphaned at the bottom of a page.
  - Keep generous line spacing (`1.25`–`1.45`) and paragraph spacing (`space_before`/`space_after`) instead of inserting empty blank paragraphs.
  - Pick one restrained accent color (e.g., deep navy `#1B365D` or forest green `#1F4E3D`) plus dark charcoal body text (`#222222`), muted gray captions (`#666666`), and subtle borders (`#D9DEE5`).

## 3. Tables, Callouts, Headers & Footers
- **Tables**:
  - Set explicit column widths summing to usable page width; avoid auto-squished columns.
  - Repeat header rows across page breaks (`w:tblHeader`) and prevent mid-row splitting (`w:cantSplit`).
  - Use subtle horizontal rules, tinted header fill, cell padding (`top/bottom 80–120 dxa`, `left/right 120–160 dxa`), and right-aligned numbers (`tabular` consistency).
- **Headers & footers**: Add document title/section in header and page numbers (`PAGE` / `NUMPAGES` field codes) in footer for multi-page documents; suppress on cover page via `different_first_page_header_footer = True`.
- **Charts & visuals**: Generate high-DPI (`200–300 DPI`) PNG charts with `matplotlib` (configure CJK font `Noto Sans CJK SC` and `axes.unicode_minus = False`), inspect charts first, then embed at explicit width (`<= 15.5cm`) with captions kept together (`keep_with_next`).

## 4. Mandatory Visual QA Loop
Never deliver a `.docx` without visually inspecting the rendered pages:
1. Convert to PDF using an isolated LibreOffice profile:
   `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to pdf --outdir /mnt/workspace/preview /mnt/workspace/output.docx`
2. Run a quick deterministic PDF pre-check with `pymupdf` (`fitz`) to confirm total page count and catch unintended blank or stub trailing pages (`len(text.strip()) < 20`).
3. Render preview images and labeled contact sheets in one step:
   `python3 /opt/aether/skills/slides/thumbnail.py /mnt/workspace/preview/output.pdf /mnt/workspace/preview/pages --cols 2 --max-per-grid 4 --dpi 120`
4. **Two-stage `read_image` inspection**:
   - If `<= 4` pages: inspect `slide-*.png` directly in parallel.
   - If `> 4` pages: inspect all `thumbnails*.png` contact sheets first in one parallel turn, then drill into full-res `slide-XX.png` **only** for covers, dense tables/charts, or tiles showing defects.
   - Check specifically for:
     - Missing CJK glyphs / tofu boxes (`□□□`) or ugly fallback fonts
     - Orphan headings, awkward page breaks, or tables overflowing page margins
     - Clipped headers/footers, crushed table columns, or excessive empty trailing pages
5. Fix every layout defect with targeted edits in the generator script, re-render, and **re-inspect only the affected pages (or updated contact-sheet tiles)** until clean.

## 5. Delivery
- Deliver **only the final `.docx`** via `upload_file` (unless the user also asked for a PDF copy). Embed the returned file source in OpenUI File or FileList. Upload alone does not display it.
- Keep scripts, intermediate PDFs, and preview PNGs inside `/mnt/workspace`.
