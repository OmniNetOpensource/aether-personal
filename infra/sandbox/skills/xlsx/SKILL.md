---
name: Excel Spreadsheet (XLSX)
description: Create, edit, or audit Excel spreadsheets (.xlsx) with live native formulas, consistent formatting, LibreOffice formula recalculation and error auditing, and $DISPLAY_DIR visual verification before delivery.
---

# Excel Spreadsheet (XLSX) Skill

Use this workflow whenever building, updating, or auditing an Excel workbook (`.xlsx`) such as financial models, budgets, trackers, KPI dashboards, or cleaned datasets. Work under `/mnt/workspace/`.

## 1. Core Engineering Rule: Live Formulas Only
- **NEVER hardcode calculated values** in Python. Every total, subtotal, ratio, growth rate, lookup, average, variance, or summary cell MUST be a real Excel formula (`=SUM(...)`, `=SUMIFS(...)`, `=AVERAGE(...)`, `=IFERROR(...)`, `=INDEX(..., MATCH(...))`).
- Prefer universal Excel functions over `_xlfn.` functions (`XLOOKUP`/`LET`/`LAMBDA`) unless explicitly requested.
- Keep inputs/assumptions clearly separated from formulas so changing an assumption updates the entire workbook.
- Guard realistic zero denominators with `IFERROR(..., 0)` or `IF(B5=0, 0, ...)`.

## 2. Library Choice & Editing Existing Workbooks
- **Existing `.xlsx`**: Download via `curl -fsS -G "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" --data-urlencode "source=<oss://...>" -o /mnt/workspace/input.xlsx`, load with `openpyxl` (`data_only=False`) to preserve formulas, and open a second read-only handle (`data_only=True`) only when inspecting cached values.
- **New `.xlsx`**: Use `openpyxl` (or `xlsxwriter` for complex native charts/conditional formatting).

## 3. Formatting, Layout & Readability
- Use one consistent font (`Noto Sans CJK SC` or `Liberation Sans`, `10–11pt` body, `11pt` bold headers, `14–16pt` titles).
- Color coding: dark blue `#003399` for hardcoded inputs, charcoal `#1F2937` for same-sheet formulas, dark green `#1B5E20` for cross-sheet links.
- Explicit `number_format` on every numeric cell (currency, `0.0%`, `0.00"x"`, `#,##0`, `yyyy-mm-dd`).
- Auto-size column widths counting non-ASCII CJK characters as ~2.0 width units plus `+4` padding so `###` truncation never occurs; freeze header panes and set landscape `fitToWidth = 1`, `fitToHeight = 0`.

## 4. Mandatory Formula Recalculation & Visual QA
1. Recalculate via headless LibreOffice:
   `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to xlsx --outdir /mnt/workspace/recalc /mnt/workspace/model.xlsx`
2. Run a Python audit script on `/mnt/workspace/recalc/model.xlsx` (`data_only=True`) scanning every cell in every sheet for Excel errors (`#REF!`, `#DIV/0!`, `#VALUE!`, `#NAME?`, `#N/A`, `#NUM!`, `Err:`) or unexpected `None` on formula cells, and sanity-check key totals against Python calculations.
3. Export PDF and render previews:
   - `soffice -env:UserInstallation=file:///tmp/lo_profile_$$ --headless --convert-to pdf --outdir /mnt/workspace/preview /mnt/workspace/model.xlsx`
   - Run a `pymupdf` (`fitz`) check for page count, empty trailing pages, and any `"###"` overflow text.
   - `python3 /opt/aether/skills/slides/thumbnail.py /mnt/workspace/preview/model.pdf /mnt/workspace/preview/pages --cols 2 --max-per-grid 4 --dpi 120`
   - Copy `slide-*.png` (if `<= 4` pages) or `thumbnails*.png` first (if `> 4` pages) into `$DISPLAY_DIR/` (max 4 per Bash call) to visually verify every sheet.
4. Fix any issue with targeted edits, re-run checks, and re-verify affected pages.

## 5. Delivery
- Upload **only the final `.xlsx`** via `curl -fsS -X POST "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" -F "file=@/mnt/workspace/model.xlsx"` and embed the returned `source` in OpenUI `File` or `FileList`. Upload alone does not display it.
