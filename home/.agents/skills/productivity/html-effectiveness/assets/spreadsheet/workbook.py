"""The cell model behind an Excel-style workbook: one Sheet model drives both
the .xlsx (live formulas, via openpyxl) and the HTML page (template.html) that
shows the same cells the way Excel would, so the page's formula bar shows
exactly the formula the .xlsx holds. check.py evaluates the .xlsx against the
page's model.

Import it from a build script that declares openpyxl:
    sys.path.insert(0, "<skill>/assets/spreadsheet"); from workbook import ...

Cell styles are space-separated tokens: title, desc, band, head, tot, b (bold),
i (italic), h (heading), in (an input: blue), num (right-aligned), wrap, diff
(Excel's light red fill: a value that disagrees with its counterpart), and one
fill class b-<name> from FILL for bands and headers.
"""
import base64, json, re
from html import escape
from openpyxl import Workbook
from openpyxl.comments import Comment
from openpyxl.styles import Alignment, Border, Font, PatternFill, Side
from openpyxl.utils import get_column_letter as L

MONEY, MONEY_RED, PCT, INT = "money", "money_red", "pct", "int"
EXCEL_FMT = {MONEY: '#,##0.00;(#,##0.00);"-"', MONEY_RED: '#,##0.00;[Red](#,##0.00);"-"',
             PCT: '0.00%;(0.00%);"-"', INT: "0"}
FILL = {"b-gray": "F2F2F2", "b-blue": "DDEBF7", "b-green": "E2EFDA", "b-orange": "FCE4D6", "b-yellow": "FFF2CC", "b-plain": "F2F2F2"}
DIFF_FILL, DIFF_INK = "FFC7CE", "9C0006"


def show(fmt, v):
    """The text Excel shows for v under fmt."""
    if v is None:
        return ""
    if fmt in (MONEY, MONEY_RED):
        if abs(v) < 0.005:
            return "-"
        s = f"{abs(v):,.2f}"
        return f"({s})" if v < 0 else s
    if fmt == PCT:
        return "-" if abs(v) < 1e-9 else (f"({abs(v) * 100:.2f}%)" if v < 0 else f"{v * 100:.2f}%")
    if fmt == INT:
        return f"{v:g}"
    return str(v)


def raw(fmt, v):
    """The text Excel's formula bar shows for an input number."""
    if fmt == PCT:
        return f"{v * 100:g}%"
    return f"{round(v, 2):g}" if isinstance(v, float) else str(v)


class Sheet:
    def __init__(self, name, desc, widths, freeze=None):
        self.name, self.desc, self.widths, self.freeze = name, desc, widths, freeze
        self.cells, self.merges, self.filter, self.heights = {}, [], None, {}

    def put(self, r, c, v=None, f=None, fmt=None, st="", note=None):
        """v: the value (for a formula, the value Python computed for it); f: formula with {r} for the row."""
        cell = {"v": v, "fmt": fmt, "st": st}
        if f:
            cell["f"] = "=" + f.format(r=r)
        if note:
            cell["note"] = note
        self.cells[(r, c)] = cell


FIRST = 5
"""A table sheet's first data row: 1 title, 2 description, 3 bands, 4 headers."""


def table_sheet(name, desc, cols, freeze_cols=1):
    """A sheet laid out as a table: title, description, a band row over runs of columns, a header row with notes, and
    frozen panes below the headers and right of the first freeze_cols columns. cols: (band label, band class, header,
    width, is_number, note) per column; consecutive columns with the same band label share one merged band cell.
    Frozen columns get band cells of their own: a merge across the freeze line would scroll away with the rest."""
    s = Sheet(name, desc, [c[3] for c in cols], freeze=(FIRST, freeze_cols + 1))
    s.put(1, 1, name, st="title")
    s.put(2, 1, desc, st="desc")
    s.merges.append((2, 1, 1, min(len(cols), 10)))
    s.heights = {2: 45, 4: 30}
    fc = freeze_cols + 1
    for i in range(1, min(fc, len(cols) + 1)):
        s.put(3, i, None, st=f"band {cols[i - 1][1]}")
    start = fc
    for i in range(fc, len(cols) + 1):
        if i == len(cols) or cols[i][0] != cols[i - 1][0]:
            label, cls = cols[i - 1][0], cols[i - 1][1]
            s.put(3, start, label.upper() or None, st=f"band {cls}")
            s.merges.append((3, start, 1, i - start + 1))
            for j in range(start + 1, i + 1):
                s.put(3, j, None, st=f"band {cls}")
            start = i + 1
    for i, (_, cls, head, _, is_num, note) in enumerate(cols, 1):
        s.put(4, i, head, st=f"head {cls}" + (" num" if is_num else ""), note=note)
    return s


def total_row(s, last, money_cols, label):
    """The row under the data: a label in column A and a live SUM under each money column. The page shows the value
    Python adds up, which check.py proves equal to Excel's."""
    t = last + 1
    s.put(t, 1, label, st="tot b")
    for c in range(2, len(s.widths) + 1):
        fmt = money_cols.get(c)
        if fmt:
            vals = [s.cells.get((r, c), {}).get("v") for r in range(FIRST, last + 1)]
            s.put(t, c, round(sum(v or 0 for v in vals), 2), f=f"SUM({L(c)}{FIRST}:{L(c)}{last})", fmt=fmt, st="tot b num")
        else:
            s.put(t, c, None, st="tot")
    s.filter = f"A4:{L(len(s.widths))}{last}"
    return t


def write_xlsx(book, path, author):
    thin = Side(style="thin", color="BFBFBF")
    wb = Workbook()
    wb.remove(wb.active)
    for s in book:
        ws = wb.create_sheet(s.name)
        for i, w in enumerate(s.widths, 1):
            ws.column_dimensions[L(i)].width = w
        covered = {(r, c) for r0, c0, rs, cs in s.merges for r in range(r0, r0 + rs) for c in range(c0, c0 + cs) if (r, c) != (r0, c0)}
        for (r, c), cell in s.cells.items():
            st = cell["st"].split()
            x = ws.cell(r, c)
            if (r, c) not in covered:
                x.value = cell["f"] if "f" in cell else cell["v"]
            bold = "b" in st or "head" in st or "band" in st or "tot" in st
            color = DIFF_INK if "diff" in st else "0000FF" if "in" in st else ("595959" if "band" in st or "desc" in st else "000000")
            size = 14 if "title" in st else (12 if "h" in st else 11)
            x.font = Font(name="Calibri", size=size, bold=bold or "title" in st, italic="i" in st or "desc" in st, color=color)
            if cell["fmt"]:
                x.number_format = EXCEL_FMT[cell["fmt"]]
            fill = next((FILL[t] for t in st if t in FILL), "F2F2F2" if "tot" in st else None)
            if fill and ("band" in st or "head" in st or "tot" in st):
                x.fill = PatternFill("solid", fgColor=fill)
            elif "diff" in st:
                x.fill = PatternFill("solid", fgColor=DIFF_FILL)
            if "head" in st:
                x.alignment = Alignment(wrap_text=True, vertical="bottom", horizontal="right" if "num" in st else "left")
                x.border = Border(bottom=Side(style="medium", color="808080"))
            elif "band" in st:
                x.alignment = Alignment(horizontal="center")
            elif "wrap" in st or "desc" in st:
                x.alignment = Alignment(wrap_text=True, vertical="top")
            else:
                x.alignment = Alignment(vertical="top")
            if "tot" in st:
                x.border = Border(top=thin, bottom=Side(style="double", color="808080"))
            if cell.get("note"):
                x.comment = Comment(cell["note"], author)
                x.comment.width, x.comment.height = 260, 90
        for r0, c0, rs, cs in s.merges:
            ws.merge_cells(start_row=r0, start_column=c0, end_row=r0 + rs - 1, end_column=c0 + cs - 1)
        for r, h in s.heights.items():
            ws.row_dimensions[r].height = h
        if s.freeze:
            ws.freeze_panes = f"{L(s.freeze[1])}{s.freeze[0]}"
        if s.filter:
            ws.auto_filter.ref = s.filter
    wb.calculation.fullCalcOnLoad = True
    wb.save(path)


def _page_sheet(s):
    n_rows = max(r for r, _ in s.cells)
    cells = []
    for (r, c), cell in sorted(s.cells.items()):
        v, fmt = cell["v"], cell["fmt"]
        bar = cell.get("f") or ("" if v is None else raw(fmt, v) if fmt else str(v))
        cells.append([r, c, show(fmt, v), bar, v if isinstance(v, (int, float)) and not isinstance(v, bool) else None,
                      cell["st"] + (" neg" if fmt == MONEY_RED and isinstance(v, (int, float)) and v < -0.005 else ""), cell.get("note")])
    return {"name": s.name, "slug": re.sub(r"[^a-z0-9]+", "-", s.name.lower()).strip("-"), "widths": s.widths,
            "rows": n_rows, "freeze": s.freeze, "merges": s.merges, "cells": cells}


def write_page(book, title, page_title, search, template, out_html, out_xlsx, out_model):
    """The page: the template with the cell model and the .xlsx (for its download button) embedded. title is the
    workbook's file name (title bar and download); page_title the browser tab; search the claude:search text."""
    model = {"title": title, "sheets": [_page_sheet(s) for s in book]}
    json.dump(model, open(out_model, "w"))
    html = open(template).read().replace("__PAGE_TITLE__", escape(page_title)).replace("__PAGE_SEARCH__", escape(search))
    html = html.replace("/*__BOOK__*/null", json.dumps(model, separators=(",", ":")).replace("<", "\\u003c"))
    html = html.replace('/*__XLSX__*/""', json.dumps(base64.b64encode(open(out_xlsx, "rb").read()).decode()))
    open(out_html, "w").write(html)
    print("sheets:", ", ".join(f"{s.name} ({len(s.cells)} cells)" for s in book))
