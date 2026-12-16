# /// script
# requires-python = ">=3.10,<3.13"
# dependencies = ["pycel", "openpyxl"]
# ///
"""Evaluate every formula in the workbook with pycel and compare it with the
value the page shows for that cell (model.json), so the two can't drift.

usage: uv run check.py <workbook.xlsx> <model.json>
"""
import json, sys
from openpyxl import load_workbook
from pycel import ExcelCompiler

xlsx, model_path = sys.argv[1:3]
model = json.load(open(model_path))
wb = load_workbook(xlsx)
xc = ExcelCompiler(filename=xlsx)
checked = bad = 0
for s in model["sheets"]:
    ws = wb[s["name"]]
    for r, c, shown, bar, n, st, note in s["cells"]:
        cell = ws.cell(r, c)
        if not (isinstance(cell.value, str) and cell.value.startswith("=")):
            continue
        assert cell.value == bar, (s["name"], cell.coordinate, cell.value, bar)
        got = xc.evaluate(f"'{s['name']}'!{cell.coordinate}")
        checked += 1
        if not isinstance(got, (int, float)) or n is None or abs(got - n) > 0.006:
            bad += 1
            print("MISMATCH", s["name"], cell.coordinate, cell.value, "->", got, "page shows", shown)
print(f"{checked} formulas evaluated, {bad} mismatches")
sys.exit(1 if bad else 0)
