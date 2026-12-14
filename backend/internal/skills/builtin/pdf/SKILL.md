---
name: PDF Processing & Reports
description: Read, extract tables/text, merge, split, fill forms, or inspect existing PDFs, and generate polished portrait/long-form PDF reports (for 16:9 slide decks, use the slides skill instead).
---

# PDF Processing & Reports Skill

Use this workflow when manipulating existing PDFs or creating formal multi-page portrait PDF documents (reports, invoices, briefs, manuals, resumes). For 16:9 presentation slide decks, use the `slides` skill instead. Call `launch_sandbox` first and work under `/mnt/workspace/`.

## 1. Reading, Extracting & Manipulating Existing PDFs
Pick the right preinstalled tool for the job:
- **Fast metadata & page count**: `pdfinfo file.pdf`
- **Plain text extraction (layout-aware)**: `pdftotext -layout file.pdf -` or `pymupdf` (`fitz`)
- **Structured tables**: `pdfplumber` (`page.extract_tables()`)—far more reliable than raw text extraction for financial statements and multi-column tables.
- **Scanned / image-only PDFs or complex diagrams**: Detect low/empty text layers first; render target pages with `pdftoppm -png -r 150 -f <start> -l <end> file.pdf /mnt/workspace/pages/p` and visually inspect them with `read_image` (do not guess unreadable text).
- **Lossless merge, split, rotate, page selection, decrypt/encrypt**: `qpdf` or `pikepdf` (preserves bookmarks, vector quality, and annotations).
- **Filling PDF form fields**: Inspect fields first with `pypdf` (`reader.get_fields()`) or `pymupdf` (`page.widgets()`), fill field values programmatically, and render the filled PDF to PNG to visually confirm checkboxes, Chinese characters, and alignment with `read_image`.

## 2. Generating Polished Long-Form PDF Documents
Choose the cleanest rendering path:
- **Preferred for rich visual reports, briefs, resumes, and CJK layouts**: Author semantic HTML + CSS and print to vector PDF via headless Chrome (`/usr/bin/google-chrome` via `playwright-core` from `/opt/aether/node/node_modules/playwright-core`), with local offline ECharts (`file:///opt/aether/node/node_modules/echarts/dist/echarts.min.js`, `{ renderer: 'svg' }`, `animation: false`) for crisp vector charts.
- **Alternative for data-driven forms/invoices/strict coordinate layouts**: `reportlab` (register `Noto Sans CJK SC` / `Noto Serif CJK SC` TrueType/OpenType fonts explicitly so Chinese text never renders as boxes).

### Mandatory Print CSS Rules (HTML-to-PDF Reports)
- Set explicit `@page` geometry and margins:
  ```css
  @page {
    size: A4;
    margin: 20mm 18mm 22mm 18mm;
  }
  ```
- Prevent ugly page breaks:
  - `h1, h2, h3 { break-after: avoid; page-break-after: avoid; }`
  - `figure, .callout, .kpi-grid, tr { break-inside: avoid; page-break-inside: avoid; }`
  - Repeat table headers across pages with `thead { display: table-header-group; }`.
- Set `-webkit-print-color-adjust: exact; print-color-adjust: exact;` and preinstalled CJK font stacks (`"Noto Sans CJK SC", "Liberation Sans", sans-serif` / `"Noto Serif CJK SC", Georgia, serif`).
- Use Playwright `page.pdf({ displayHeaderFooter: true, headerTemplate, footerTemplate, printBackground: true, preferCSSPageSize: true })` for clean running headers and `Page X / Y` footers.

## 3. Mandatory Visual QA Loop
Before delivering any generated or edited PDF:
1. Run a quick deterministic pre-check with `pymupdf` (`fitz`) or `pdfinfo output.pdf` to verify total page count and catch unintended blank or stub trailing pages (`len(text.strip()) < 20`).
2. Render pages and labeled contact sheets in one step:
   `python3 /opt/aether/skills/slides/thumbnail.py output.pdf /mnt/workspace/preview --cols 2 --max-per-grid 4 --dpi 120`
3. **Two-stage `read_image` inspection**:
   - If `<= 4` pages: inspect `/mnt/workspace/preview/slide-*.png` directly in parallel.
   - If `> 4` pages: inspect all `thumbnails*.png` contact sheets first in one parallel turn, then drill into full-res `slide-XX.png` **only** for the cover, dense tables/charts, or tiles showing defects (check clipped text, broken table splits, orphan headings, margins, headers/footers, contrast, and CJK rendering).
4. Fix any detected defect with targeted edits, re-render, and **re-inspect only the affected pages (or updated contact-sheet tiles)** instead of re-reading unchanged pages.

## 4. Delivery
- Deliver **only the final `.pdf`** via `upload_file`. Keep HTML drafts, scripts, and preview PNGs inside `/mnt/workspace`. Embed the returned file source in OpenUI File or FileList. Upload alone does not display it.
