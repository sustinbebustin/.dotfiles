// The editor's text as it is drawn: lines colored by tokenize.mjs, wrapped into rows, and the
// arithmetic between a position in the text and a place on screen. No herdr imports: test
// with node.
//   line: { raw, src, shown, spans, cols, back, lead, indent, blank }
//     raw: the line's own text; src: its colors, [[text, color, style]] of raw
//     shown: raw with each tab padded to its stop; spans: src cut to shown
//     cols: null, or cols[offset in raw] = column of shown; back: the other way
//       (only a line with tabs has them: elsewhere an offset is its column)
//     lead: the offset its text starts at; indent: the column
//   position: { line, col }, col an offset in raw
//   row: { line, start, end, pad }  columns [start, end) of a line; pad: columns a wrapped
//     row is pushed in by, so it lines up under the line's own indentation

const MIN_COLS = 20;
// Where VS Code lets a long line wrap: after these, or before those.
const AFTER = " \t})]?|/&.,;", BEFORE = "([{+";
// A run of these would draw as one ligature, which VS Code does not use by default.
const LIGATED = /[-=!<>|&:+*/.~#^?]{2,}/g;
const WORD = /[\w$À-￿]/;
export const PLAIN = 1; // tokenize.mjs's color for ordinary text

export function lineOf(src, tabSize) {
  let raw = "";
  for (const span of src) raw += span[0];
  let shown = raw, spans = src, cols = null, back = null;
  if (raw.includes("\t")) {
    spans = []; cols = []; back = []; shown = "";
    for (const [text, color, style] of src) {
      let piece = "";
      for (const c of text.split("")) {
        const at = shown.length + piece.length, width = c === "\t" ? tabSize - (at % tabSize) : 1;
        for (let n = 0; n < width; n++) back.push(cols.length);
        cols.push(at);
        piece += c === "\t" ? " ".repeat(width) : c;
      }
      shown += piece;
      spans.push([piece, color, style]);
    }
    cols.push(shown.length);
    back.push(raw.length);
  }
  const lead = raw.length - raw.trimStart().length;
  return { raw, src, shown, spans, cols, back, lead, indent: cols ? cols[lead] : lead, blank: lead === raw.length, cut: null };
}

export const plainLine = (text, tabSize) => lineOf(text ? [[text, PLAIN, 0]] : [], tabSize);

// The column an offset is drawn at, and the offset nearest a column.
export function colOf(line, offset) {
  const at = Math.max(0, Math.min(line.raw.length, offset));
  return line.cols ? line.cols[at] : at;
}
export function offsetAt(line, col) {
  const at = Math.max(0, Math.min(line.shown.length, col));
  if (!line.back) return at;
  const offset = line.back[at];
  // Inside a tab: whichever of its sides is nearer.
  return offset < line.raw.length && at - line.cols[offset] >= (line.cols[offset + 1] - line.cols[offset]) / 2 && at !== line.cols[offset] ? offset + 1 : offset;
}

// How many indent guides each line shows, by VS Code's rule: a blank line carries on the
// guides of the lines around it.
export function guidesOf(lines, tabSize) {
  const above = [], below = [];
  let last = -1;
  for (let i = 0; i < lines.length; i++) { if (!lines[i].blank) last = lines[i].indent; above.push(last); }
  last = -1;
  for (let i = lines.length - 1; i >= 0; i--) { if (!lines[i].blank) last = lines[i].indent; below[i] = last; }
  return lines.map((line, i) => {
    if (!line.blank) return Math.ceil(line.indent / tabSize);
    const a = above[i], b = below[i];
    if (a < 0 || b < 0) return 0;
    return a === b ? Math.ceil(b / tabSize) : 1 + Math.floor(Math.min(a, b) / tabSize);
  });
}

// { rows, first }: every line cut into rows of at most `cols` columns; first[line] is the
// index of its first row.
export function layout(lines, cols) {
  const wide = Math.max(MIN_COLS, cols), rows = [], first = [];
  for (let at = 0; at < lines.length; at++) {
    const line = lines[at], text = line.shown;
    first.push(rows.length);
    if (text.length <= wide) { rows.push({ line: at, start: 0, end: text.length, pad: 0 }); continue; }
    const pad = Math.min(line.indent, Math.floor(wide / 2));
    let start = 0, room = wide;
    while (text.length - start > room) {
      const limit = start + room, least = Math.max(start + 1, line.indent + 1);
      let end = limit;
      while (end >= least && !(AFTER.includes(text[end - 1]) || BEFORE.includes(text[end]))) end--;
      if (end < least) end = /[\uD800-\uDBFF]/.test(text[limit - 1]) ? limit - 1 : limit; // no good place: cut, but not through a pair
      rows.push({ line: at, start, end, pad: start ? pad : 0 });
      start = end;
      room = wide - pad;
    }
    rows.push({ line: at, start, end: text.length, pad: start ? pad : 0 });
  }
  return { rows, first };
}

export const same = (a, b) => a.line === b.line && a.col === b.col;
export const ordered = (a, b) => (a.line < b.line || (a.line === b.line && a.col <= b.col) ? [a, b] : [b, a]);

export function clamp(pos, lines) {
  const line = Math.max(0, Math.min(lines.length - 1, pos.line));
  return { line, col: Math.max(0, Math.min(lines[line].raw.length, pos.col)) };
}

// The index of the row a position is drawn in. A column at a wrap belongs to the row it starts.
export function rowOf(laid, lines, pos) {
  const col = colOf(lines[pos.line], pos.col);
  let at = laid.first[pos.line];
  while (laid.rows[at + 1]?.line === pos.line && col >= laid.rows[at + 1].start) at++;
  return at;
}

// The position at `x` columns from the text's left edge in row `at` (both may be out of range).
export function hit(laid, lines, at, x) {
  const row = laid.rows[Math.max(0, Math.min(laid.rows.length - 1, at))];
  if (at < 0) return { line: 0, col: 0 };
  if (at >= laid.rows.length) return { line: row.line, col: lines[row.line].raw.length };
  return { line: row.line, col: offsetAt(lines[row.line], Math.max(row.start, Math.min(row.end, row.start + Math.round(x) - row.pad))) };
}

// `rows` rows up (negative) or down from a position, keeping `x`, its distance from the left.
export function vertical(laid, lines, pos, rows, x) {
  const from = rowOf(laid, lines, pos), want = x ?? colOf(lines[pos.line], pos.col) - laid.rows[from].start + laid.rows[from].pad;
  return { pos: hit(laid, lines, from + rows, want), x: want };
}

const pairSplit = (raw, col) => col > 0 && col < raw.length && /[\uDC00-\uDFFF]/.test(raw[col]) && /[\uD800-\uDBFF]/.test(raw[col - 1]);

export function sideways(lines, pos, by) {
  const raw = lines[pos.line].raw, col = pos.col + by;
  if (col < 0) return pos.line ? { line: pos.line - 1, col: lines[pos.line - 1].raw.length } : pos;
  if (col > raw.length) return pos.line < lines.length - 1 ? { line: pos.line + 1, col: 0 } : pos;
  return { line: pos.line, col: pairSplit(raw, col) ? col + by : col };
}

// 0: nothing there, 1: blank, 2: part of a word, 3: anything else.
const kindOf = (c) => (c === undefined ? 0 : /\s/.test(c) ? 1 : WORD.test(c) ? 2 : 3);

// Where a word-wise step lands: past any blanks, then past one run of a kind.
export function wordLeft(lines, pos) {
  const raw = lines[pos.line].raw;
  let col = pos.col;
  if (col === 0) return sideways(lines, pos, -1);
  while (col > 0 && kindOf(raw[col - 1]) === 1) col--;
  const kind = kindOf(raw[col - 1]);
  while (col > 0 && kindOf(raw[col - 1]) === kind) col--;
  return { line: pos.line, col };
}
export function wordRight(lines, pos) {
  const raw = lines[pos.line].raw;
  let col = pos.col;
  if (col === raw.length) return sideways(lines, pos, 1);
  while (col < raw.length && kindOf(raw[col]) === 1) col++;
  const kind = kindOf(raw[col]);
  while (col < raw.length && kindOf(raw[col]) === kind) col++;
  return { line: pos.line, col };
}

// The two ends of the word (or run of blanks, or of marks) a position touches.
export function wordAt(lines, pos) {
  const raw = lines[pos.line].raw;
  if (!raw) return [{ line: pos.line, col: 0 }, { line: pos.line, col: 0 }];
  const at = Math.min(pos.col, raw.length - 1), kind = kindOf(raw[at]);
  let start = at, end = at + 1;
  while (start > 0 && kindOf(raw[start - 1]) === kind) start--;
  while (end < raw.length && kindOf(raw[end]) === kind) end++;
  return [{ line: pos.line, col: start }, { line: pos.line, col: end }];
}

// The text between two positions, lines joined by "\n".
export function textBetween(lines, a, b) {
  const [from, to] = ordered(a, b);
  if (from.line === to.line) return lines[from.line].raw.slice(from.col, to.col);
  const out = [lines[from.line].raw.slice(from.col)];
  for (let at = from.line + 1; at < to.line; at++) out.push(lines[at].raw);
  out.push(lines[to.line].raw.slice(0, to.col));
  return out.join("\n");
}

// What a row draws: [{ text, color, style }], its part of the line's spans. Kept on the
// line, which is never changed once made.
export function pieces(line, row) {
  const key = `${row.start}:${row.end}`;
  line.cut ??= new Map();
  if (line.cut.has(key)) return line.cut.get(key);
  const out = [];
  const add = (text, color, style) => {
    let last = 0;
    for (const found of text.matchAll(LIGATED)) {
      if (found.index > last) out.push({ text: text.slice(last, found.index), color, style });
      for (const c of found[0]) out.push({ text: c, color, style });
      last = found.index + found[0].length;
    }
    if (last < text.length) out.push({ text: text.slice(last), color, style });
  };
  let at = 0;
  for (const [text, color, style] of line.spans) {
    const start = Math.max(at, row.start), end = Math.min(at + text.length, row.end);
    if (start < end) add(text.slice(start - at, end - at), color, style);
    at += text.length;
    if (at >= row.end) break;
  }
  line.cut.set(key, out);
  return out;
}

// Where line `index` is now, after the edits in `later` ([{ from, drop, add }], oldest
// first) were made since it was numbered; null when one of them replaced it.
export function shifted(index, later) {
  let at = index;
  for (const { from, drop, add } of later) {
    if (at < from) continue;
    if (at < from + drop) return null;
    at += add - drop;
  }
  return at;
}
