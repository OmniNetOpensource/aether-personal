---
name: PDF Processing & Reports
description: Read, extract tables/text, merge, split, fill forms, or inspect existing PDFs, and generate polished portrait/long-form PDF reports (for 16:9 slide decks, use the slides skill instead).
---

# PDF Processing & Reports Skill

Use this workflow when manipulating existing PDFs or creating formal multi-page portrait PDF documents (reports, invoices, briefs, manuals, resumes). For 16:9 presentation slide decks, use the `slides` skill instead. Work under `/mnt/workspace/`.

## 1. Reading, Extracting & Manipulating Existing PDFs
Download user attachments first with `curl -fsS -G "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" --data-urlencode "source=<oss://...>" -o /mnt/workspace/input.pdf`, then pick the right preinstalled tool:
- **Fast metadata & page count**: `pdfinfo file.pdf`
- **Plain text extraction (layout-aware)**: `pdftotext -layout file.pdf -` or `pymupdf` (`fitz`)
- **Structured tables**: `pdfplumber` (`page.extract_tables()`)—far more reliable for financial statements and multi-column tables.
- **Scanned / image-only PDFs or complex diagrams**: Detect low/empty text layers first; render target pages with `pdftoppm -png -r 150 -f <start> -l <end> file.pdf /mnt/workspace/pages/p` and copy up to 4 PNGs per Bash call into `$DISPLAY_DIR/` to inspect visually.
- **Lossless merge, split, rotate, page selection, decrypt/encrypt**: `qpdf` or `pikepdf`.
- **Filling PDF form fields**: Inspect fields with `pypdf` (`reader.get_fields()`) or `pymupdf` (`page.widgets()`), fill programmatically, render filled pages to PNG, and copy into `$DISPLAY_DIR/` to verify alignment and CJK glyphs.

## 2. Generating Polished Long-Form PDF Documents
- **Preferred for rich visual reports, briefs, resumes, and CJK layouts**: Author semantic HTML + CSS and print to vector PDF via headless Chrome (`/usr/bin/google-chrome-stable` via `playwright-core` from `/opt/aether/node/node_modules/playwright-core`), with local offline ECharts (`file:///opt/aether/node/node_modules/echarts/dist/echarts.min.js`, `{ renderer: 'svg' }`, `animation: false`) for crisp vector charts.
- **Alternative for strict coordinate forms/invoices**: `reportlab` (register `Noto Sans CJK SC` / `Noto Serif CJK SC` explicitly so Chinese text never renders as boxes).

### Mandatory Print CSS Rules (HTML-to-PDF Reports)
```css
@page {
  size: A4;
  margin: 20mm 18mm 22mm 18mm;
}
```
- `h1, h2, h3 { break-after: avoid; page-break-after: avoid; }`
- `figure, .callout, .kpi-grid, tr { break-inside: avoid; page-break-inside: avoid; }`
- `thead { display: table-header-group; }`
- `-webkit-print-color-adjust: exact; print-color-adjust: exact;`
- Preinstalled CJK stacks: `"Noto Sans CJK SC", "Liberation Sans", sans-serif` / `"Noto Serif CJK SC", Georgia, serif`.
- Use Playwright `page.pdf({ displayHeaderFooter: true, headerTemplate, footerTemplate, printBackground: true, preferCSSPageSize: true })` for running headers and `Page X / Y` footers.

## 3. Mandatory Visual QA Loop
Before delivering any generated or edited PDF:
1. Run a quick `pymupdf` (`fitz`) pre-check to verify total page count and catch unintended blank or stub trailing pages (`len(text.strip()) < 20`).
2. Render pages and labeled contact sheets in one step:
   `python3 /opt/aether/skills/slides/thumbnail.py output.pdf /mnt/workspace/preview --cols 2 --max-per-grid 4 --dpi 120`
3. **Two-stage `$DISPLAY_DIR` inspection** (max 4 images per Bash call):
   - If `<= 4` pages: copy `/mnt/workspace/preview/slide-*.png` into `$DISPLAY_DIR/`.
   - If `> 4` pages: copy `thumbnails*.png` contact sheets into `$DISPLAY_DIR/` first, then copy full-res `slide-XX.png` **only** for the cover, dense tables/charts, or tiles showing defects.
4. Fix any defect with targeted edits, re-render, and re-inspect only affected pages.

## 4. Delivery
- Upload **only the final `.pdf`** via `curl -fsS -X POST "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" -F "file=@/mnt/workspace/output.pdf"` and embed the returned `source` in OpenUI `File` or `FileList`. Upload alone does not display it.
- Keep HTML drafts, scripts, and preview PNGs inside `/mnt/workspace`.
