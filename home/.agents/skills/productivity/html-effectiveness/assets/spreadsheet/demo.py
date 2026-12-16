# /// script
# requires-python = ">=3.10"
# dependencies = ["openpyxl"]
# ///
"""Build examples/21-spreadsheet-workbook.html (and its .xlsx) from illustrative
purchase-order and invoice figures: the worked example of the spreadsheet form.

usage: uv run demo.py <out.html> <out.xlsx> <model.json>
"""
import os, sys

here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, here)
from workbook import FIRST, INT, MONEY, MONEY_RED, PCT, Sheet, table_sheet, total_row, write_page, write_xlsx  # noqa: E402

out_html, out_xlsx, out_model = sys.argv[1:4]

# Illustrative rows: (vendor, invoice, po qty, po unit $, invoiced qty, invoiced unit $, note)
ROWS = [
    ("Alder Supply", "INV-1041", 120, 14.50, 120, 15.25, "Price rose after the PO was cut."),
    ("Birch & Co", "INV-2213", 40, 210.00, 44, 210.00, "4 extra units shipped; receiving confirmed 40."),
    ("Cedar Freight", "INV-0377", 1, 1850.00, 1, 1650.00, "Fuel surcharge waived."),
    ("Dogwood Tools", "INV-5520", 75, 32.00, 70, 32.00, "Backordered 5; second invoice expected."),
    ("Elm Packaging", "INV-0912", 300, 2.40, 300, 2.55, None),
]

# (band label, band class, header, width, is number, note)
COLS = [
    ("", "b-gray", "Vendor", 18, False, None),
    ("", "b-gray", "Invoice", 11, False, None),
    ("Purchase order", "b-blue", "Qty", 8, True, "Quantity on the purchase order."),
    ("Purchase order", "b-blue", "Unit $", 10, True, None),
    ("Purchase order", "b-blue", "Total $", 12, True, "Qty x unit price."),
    ("Invoice", "b-orange", "Qty", 8, True, None),
    ("Invoice", "b-orange", "Unit $", 10, True, None),
    ("Invoice", "b-orange", "Total $", 12, True, "Qty x unit price as billed."),
    ("Difference", "b-yellow", "Over / (under) $", 13, True, "Invoice total minus PO total: positive means billed more than ordered."),
    ("Difference", "b-yellow", "% of PO", 9, True, None),
    ("", "b-plain", "Note", 40, False, None),
]

s = table_sheet("Invoices vs POs", "Every invoice whose total differs from its purchase order. Blue numbers are inputs; black are "
                "formulas. Red cells disagree with the order.", COLS)
for k, (vendor, inv, pq, pu, iq, iu, note) in enumerate(ROWS):
    r = FIRST + k
    po, billed = round(pq * pu, 2), round(iq * iu, 2)
    s.put(r, 1, vendor)
    s.put(r, 2, inv)
    s.put(r, 3, pq, fmt=INT, st="num in")
    s.put(r, 4, pu, fmt=MONEY, st="num in")
    s.put(r, 5, po, f="C{r}*D{r}", fmt=MONEY, st="num")
    s.put(r, 6, iq, fmt=INT, st="num in" + (" diff" if iq != pq else ""))
    s.put(r, 7, iu, fmt=MONEY, st="num in" + (" diff" if iu != pu else ""))
    s.put(r, 8, billed, f="F{r}*G{r}", fmt=MONEY, st="num")
    s.put(r, 9, round(billed - po, 2), f="H{r}-E{r}", fmt=MONEY_RED, st="num")
    s.put(r, 10, (billed - po) / po, f="I{r}/E{r}", fmt=PCT, st="num")
    s.put(r, 11, note, st="wrap")
last = FIRST + len(ROWS) - 1
tot = total_row(s, last, {5: MONEY, 8: MONEY, 9: MONEY_RED}, f"Total ({len(ROWS)} invoices)")

summary = Sheet("Summary", "", [34, 14])
summary.put(1, 1, "Summary", st="title")
summary.put(3, 1, "Measure", st="head b-gray")
summary.put(3, 2, "Value", st="head b-gray num")
po_total, billed_total = s.cells[(tot, 5)]["v"], s.cells[(tot, 8)]["v"]
for r, (label, v, f, fmt) in enumerate([
    ("Invoices that differ", len(ROWS), f"COUNT('Invoices vs POs'!E{FIRST}:E{last})", INT),
    ("Ordered $", po_total, f"'Invoices vs POs'!E{tot}", MONEY),
    ("Billed $", billed_total, f"'Invoices vs POs'!H{tot}", MONEY),
    ("Over / (under) $", round(billed_total - po_total, 2), "B6-B5", MONEY_RED),
], 4):
    summary.put(r, 1, label)
    summary.put(r, 2, v, f=f, fmt=fmt, st="num")

readme = Sheet("Read me", "", [120])
for r, (text, st) in enumerate([
    ("Invoices vs purchase orders (illustrative figures)", "title"),
    ("What this is", "b h"),
    ("A worked example of the spreadsheet form: five invoices whose totals differ from their purchase orders.", "wrap"),
    ("Reading the cells", "b h"),
    ("Blue numbers are inputs; black numbers are formulas (click one to see it in the formula bar). Red cells disagree with the "
     "purchase order. Headers with a red corner carry a note. Negatives are in parentheses; a dash is zero.", "wrap"),
], 1):
    readme.put(r, 1, text, st=st)

book = [readme, summary, s]
write_xlsx(book, out_xlsx, "Example")
write_page(book, "Invoices vs POs.xlsx", "Invoices vs purchase orders",
           "An Excel-style workbook page comparing invoices with their purchase orders: sheet tabs, formula bar, frozen panes, "
           "notes and a status bar sum. Illustrative figures.",
           os.path.join(here, "template.html"), out_html, out_xlsx, out_model)
