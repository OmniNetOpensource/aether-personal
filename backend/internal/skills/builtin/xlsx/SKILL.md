---
name: Excel Spreadsheet (XLSX)
description: Create, edit, or audit Excel spreadsheets (.xlsx) with live native formulas, consistent formatting, LibreOffice formula recalculation and error auditing, and visual verification before delivery.
---

# Excel Spreadsheet (XLSX) Skill

Use this workflow whenever building, updating, or auditing an Excel workbook (`.xlsx`) such as financial models, budgets, trackers, KPI dashboards, or cleaned datasets. Call `launch_sandbox` first and work under `/mnt/workspace/`.

## 1. Core Engineering Rule: Live Formulas Only
- **NEVER hardcode calculated values** in Python and paste them into cells. Every total, subtotal, ratio, growth rate, lookup, average, variance, or summary cell MUST be a real Excel formula (`=SUM(...)`, `=SUMIFS(...)`, `=AVERAGE(...)`, `=IFERROR(...)`, `=INDEX(..., MATCH(...))`, etc.).
- Prefer universal Excel functions (`INDEX/MATCH`, `SUMIFS`, `COUNTIFS`, `IFERROR`, `ROUND`) over newer functions that LibreOffice or older Excel builds may prefix with `_xlfn.` (avoid `XLOOKUP`/`LET`/`LAMBDA` unless the user specifically asks for Excel 365 formulas).
- Keep inputs/assumptions clearly separated from formulas (e.g., an `Assumptions` block or dedicated input columns) so changing one assumption automatically updates the whole workbook.
- Wrap divisions and lookups defensively with `IFERROR(..., 0)` or `IF(B5=0, 0, ...)` where zero denominators are realistic, while still letting genuine structural bugs surface during audit.

## 2. Library Choice & Editing Existing Workbooks
- **Modifying an existing `.xlsx`**: Use `openpyxl` (`load_workbook`) so existing formulas, sheets, styles, and structure are preserved. Never open with `data_only=True` and save back—doing so destroys every formula in the workbook. To inspect both formulas and cached values, open two separate handles (`data_only=False` and `data_only=True`).
- **Creating a new `.xlsx`**: Use `openpyxl` (or `xlsxwriter` for complex native charts/conditional formatting).

## 3. Formatting, Layout & Readability Standards
- **Typography**: Use one consistent font across the workbook (`Noto Sans CJK SC` or `Liberation Sans` / `Arial`, `10–11pt` body, `11pt bold` headers, `14–16pt bold` sheet titles).
- **Color coding (financial/analytical convention)**:
  - Hardcoded inputs/assumptions: dark blue text (`#003399`) or subtle pale input fill
  - Same-sheet formulas: dark charcoal/black text (`#1F2937`)
  - Cross-sheet links: dark green text (`#1B5E20`)
  - Headers & totals: restrained header fill + top thin / bottom double border on total rows
- **Number formatting (explicit `number_format`, never raw unformatted floats)**:
  - Currency: `#,##0` or `¥#,##0.00` / `$#,##0.00` (state units in header, e.g. `万元` or `$M`)
  - Percentages: `0.0%`
  - Ratios / multiples: `0.00"x"`
  - Integers / counts: `#,##0`
  - Dates: `yyyy-mm-dd`
- **Column widths & row heights**:
  - Auto-size every column based on the displayed text length (accounting for double-width CJK characters: count non-ASCII chars as ~2.0 width units, plus padding `+4`, capped reasonably with `wrap_text=True` for long notes) so `###` truncation never happens.
  - Set comfortable row heights (`20–24pt` data rows, `26–32pt` headers/wrapped rows).
  - Freeze header panes (`ws.freeze_panes = "A2"` or below title block) and configure landscape page setup (`fitToWidth = 1`, `fitToHeight = 0`) so PDF export and printing never split columns across pages awkwardly.

## 4. Mandatory Formula Recalculation & Error Audit
`openpyxl` does not evaluate formulas—you MUST recalculate and verify them before delivery:
1. Recalculate via headless LibreOffice (converting to `.xlsx` or `.pdf` forces full formula evaluation):
   - To inspect evaluated values in Python:
     `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to xlsx --outdir /mnt/workspace/recalc /mnt/workspace/model.xlsx`
   - Run a short Python audit script on `/mnt/workspace/recalc/model.xlsx` (`load_workbook(..., data_only=True)`) that scans **every cell in every sheet** and fails if ANY cell contains an Excel error string (`#REF!`, `#DIV/0!`, `#VALUE!`, `#NAME?`, `#N/A`, `#NUM!`, `Err:`) or unexpected `None` on a formula cell.
   - Verify key totals/KPIs against an independent pandas/Python sanity check.
2. Render visual preview & run deterministic PDF pre-check:
   - Export PDF: `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to pdf --outdir /mnt/workspace/preview /mnt/workspace/model.xlsx`
   - Run a quick `pymupdf` (`fitz`) check on `/mnt/workspace/preview/model.pdf` to verify total page count, detect unintended blank/near-empty trailing pages (`len(text.strip()) < 20`), and fail if any page text contains `"###"` (numeric column width overflow in LibreOffice).
   - Render preview images and labeled contact sheets in one step:
     `python3 /opt/aether/skills/slides/thumbnail.py /mnt/workspace/preview/model.pdf /mnt/workspace/preview/pages --cols 2 --max-per-grid 4 --dpi 120`
   - **Two-stage `read_image` inspection**:
     - If `<= 4` pages: inspect `/mnt/workspace/preview/pages/slide-*.png` directly in parallel.
     - If `> 4` pages: inspect all `thumbnails*.png` contact sheets first in one parallel turn to macro-scan every sheet for `###` overflows, clipped Chinese labels, overlapping charts, or broken page splits; then call `read_image` on individual full-res `slide-XX.png` **only** for key overview/chart pages or tiles that look tight or defective.
3. Fix any formula or visual issue with targeted `str_replace` edits in the generator script (deliver the clean generated `.xlsx`, or the recalculated `.xlsx` if it preserves all styling cleanly), re-run the checks, and **re-inspect only the affected pages (or their updated contact-sheet tile)** instead of re-reading unchanged pages from scratch.

## 5. Delivery
- Deliver **only the final `.xlsx`** via `upload_file`, accompanied by a concise summary in chat highlighting key findings, sheet structure, and any assumptions used. Embed the returned file source in OpenUI File or FileList. Upload alone does not display it.
