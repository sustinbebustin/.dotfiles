# Spreadsheets

A workbook page that looks and behaves like a file opened in Excel: title bar, formula bar, column letters, row numbers, gridlines, frozen panes, sheet tabs, cell notes, and a status bar that sums the selection. It ships with the real `.xlsx` behind a Download button. Use it for figures a reader checks row by row, filters, or takes into Excel: a reconciliation, an audit, a ledger, a tracker. The look is Excel's, so the house tokens, cards and serif type don't apply here.

## How it is built

One cell model drives both outputs, so the page's formula bar shows exactly the formula the `.xlsx` holds. Every file lives in `assets/spreadsheet/`:

- `workbook.py`: the `Sheet` model, `table_sheet`, `total_row`, `write_xlsx`, `write_page`. Its docstring lists the cell style tokens.
- `template.html`: the page. `write_page` embeds the model and the `.xlsx` into it. Edit the template only to change the viewer; every workbook-specific string comes from `write_page`'s arguments.
- `check.py`: evaluates every formula in the `.xlsx` with pycel and compares it with the value the page shows.
- `demo.py`: builds `examples/21-spreadsheet-workbook.html`, the worked example. Start a new workbook by copying it.

Write a build script per workbook (`uv run`, inline-declared `openpyxl`) that imports `workbook.py`, fills the sheets from the source data, then calls `write_xlsx` and `write_page`. Keep the script and its inputs next to the output, so the workbook can be rebuilt when the data changes. Generate the page from the script every time; hand edits to the HTML are lost on the next build.

## The cell model

`s.put(r, c, v, f=None, fmt=None, st="", note=None)`:

- `v` is the value; for a formula cell, the value Python computed for it. `f` is the formula without `=`, with `{r}` for the row.
- Take formula column letters from the column list (`{(band, header): L(i)}`), so adding or removing a column can't silently point a formula at the wrong one.
- Inputs are blue (`in`), formulas black. A value that disagrees with its counterpart gets `diff` (Excel's light red).
- `fmt` is `MONEY`, `MONEY_RED` (red negatives), `PCT` (stored as a fraction) or `INT`. Negatives show in parentheses, zero as a dash.
- Totals and summary figures are live formulas (`SUM`, `COUNT`, cross-sheet references), so the `.xlsx` recalculates when someone edits it.

## Sheets

- **Read me** first: what the workbook compares and why, how to read the cells, where each source came from and when it was read, and its limits.
- **Summary**: the counts and totals a reader asks first, each a formula into the detail sheets.
- **Table sheets** from `table_sheet`: row 1 the sheet name, row 2 a one-sentence description of what the rows are, row 3 bands, row 4 headers, data from row 5 (`FIRST`), then `total_row` with a `SUM` under each money column and an autofilter. Panes freeze below the headers and right of the identifying columns.

Bands group columns by source: one band per system being compared, side by side, then a yellow difference band. Fill classes are `b-gray`, `b-blue`, `b-green`, `b-orange`, `b-yellow` and `b-plain`. A header note (the red corner) says where the column's value comes from; on a difference column it says which side is subtracted from which.

## Writing for the reader

The reader is usually accounting or ops, reading without the conversation that produced the data. Name columns and sheets the way they name things. Each row's free-text column says what differs in a sentence ("Unit price: PO $14.50, invoice $15.25."). A reader who lists the rows they don't care about wants those rows gone, not marked: filter them out in the build script and say in the Read me what isn't compared.

## Hosting as an artifact

Declare the `downloads` capability, or the Download .xlsx button stays hidden; opened from disk it downloads directly. Pass `write_page` a `search` string: it fills the page's `claude:search` description. The page embeds every cell and the whole `.xlsx`, so the source data travels with it: keep personal data private until the user decides who may open it.

## Gotchas

- Text in a cell spills into the empty cells to its right and is clipped at the next non-empty one, like Excel. Give long text columns a width and `wrap`.
- HTML collapses leading spaces, so indent a label with words ("of which ...") rather than spaces.
- A merge across the frozen-column line scrolls away with the rest; `table_sheet` gives frozen columns band cells of their own for this reason.
- `check.py` needs Python 3.12 or older (pycel); its inline metadata pins it.

## Verify

1. `uv run assets/spreadsheet/check.py <workbook.xlsx> <model.json>` reports 0 mismatches.
2. In the browser at ~1280px and ~390px: console clean, no horizontal body scroll, every tab opens (each sheet has a `#slug`), clicking a formula cell shows its formula, Copy sheet and Download .xlsx work, frozen panes hold while scrolling both ways.
