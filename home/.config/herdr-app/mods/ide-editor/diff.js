// A changed file as two sides, the file as it was and as it is, and how their lines face
// each other. No herdr imports: test it with node.
//   pairs: [{ before: line index or null, after: line index or null, changed }], top to
//     bottom. A line that stayed faces itself. In a run of changed lines the first one taken
//     out faces the first one put in, and so on; what is left over faces nothing (null).
//   marks: by line, null for a line that stayed, else the parts of it that changed:
//     [[from, to]], offsets of its text, `to` not included

const TOKEN = /[\w$]+|\s+|[^\w$\s]/gu;
const MAX_TOKENS = 300; // of a line: a longer one is marked whole
const ALIKE = 1 / 3; // two lines that share less of their text than this are marked whole

// { before: [text], after: [text], pairs } from git's diff of a file, from its first "@@"
// on, made with the whole file as context.
export function sidesOf(patch) {
  const before = [], after = [], pairs = [];
  let out = [], put = [];
  const face = () => {
    for (let i = 0; i < Math.max(out.length, put.length); i++) pairs.push({ before: out[i] ?? null, after: put[i] ?? null, changed: true });
    out = []; put = [];
  };
  for (const line of patch) {
    // "@@" begins a hunk and "\" says the file's last line has no end: neither is a line of it.
    const kind = line[0], text = line.slice(1).replace(/\r$/, "");
    if (kind === "-") out.push(before.push(text) - 1);
    else if (kind === "+") put.push(after.push(text) - 1);
    else if (kind === " ") { face(); pairs.push({ before: before.push(text) - 1, after: after.push(text) - 1, changed: false }); }
  }
  face();
  return { before, after, pairs };
}

// The parts of a line that changed, from its tokens and which of them the other line has
// too. A blank between two changed tokens goes with them.
function changedIn(tokens, kept) {
  const out = [];
  let at = 0;
  tokens.forEach((token, i) => {
    const between = kept[i] && !token.trim() && kept[i - 1] === false && kept[i + 1] === false;
    if (!kept[i] || between) {
      if (out.length && out[out.length - 1][1] === at) out[out.length - 1][1] = at + token.length;
      else out.push([at, at + token.length]);
    }
    at += token.length;
  });
  return out;
}

// What differs between two lines that face each other: { before: marks, after: marks }, or
// null when they share too little to say.
function inner(a, b) {
  const x = a.match(TOKEN) ?? [], y = b.match(TOKEN) ?? [];
  if (x.length > MAX_TOKENS || y.length > MAX_TOKENS) return null;
  let top = 0, end = 0;
  while (top < x.length && top < y.length && x[top] === y[top]) top++;
  while (end < x.length - top && end < y.length - top && x[x.length - 1 - end] === y[y.length - 1 - end]) end++;
  // The longest run of tokens both have, in order, between the ends they share.
  const n = x.length - top - end, m = y.length - top - end;
  const most = Array.from({ length: n + 1 }, () => new Uint16Array(m + 1));
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) most[i][j] = x[top + i] === y[top + j] ? most[i + 1][j + 1] + 1 : Math.max(most[i + 1][j], most[i][j + 1]);
  }
  const keptX = x.map((_token, i) => i < top || i >= x.length - end), keptY = y.map((_token, j) => j < top || j >= y.length - end);
  for (let i = 0, j = 0; i < n && j < m;) {
    if (x[top + i] === y[top + j]) { keptX[top + i] = keptY[top + j] = true; i++; j++; }
    else if (most[i + 1][j] >= most[i][j + 1]) i++;
    else j++;
  }
  const inked = (tokens) => tokens.reduce((size, token) => size + (token.trim() ? token.length : 0), 0);
  const shared = inked(x.filter((_token, i) => keptX[i])), longer = Math.max(inked(x), inked(y));
  if (longer && shared / longer < ALIKE) return null;
  return { before: changedIn(x, keptX), after: changedIn(y, keptY) };
}

// { before: [marks], after: [marks] }: each side's marks, by line.
export function marksOf({ before, after, pairs }) {
  const marks = { before: before.map(() => null), after: after.map(() => null) };
  for (const pair of pairs) {
    if (!pair.changed) continue;
    const a = pair.before === null ? null : before[pair.before], b = pair.after === null ? null : after[pair.after];
    const found = a !== null && b !== null ? inner(a, b) : null;
    if (a !== null) marks.before[pair.before] = found?.before ?? [[0, a.length]];
    if (b !== null) marks.after[pair.after] = found?.after ?? [[0, b.length]];
  }
  return marks;
}

// What is drawn, top to bottom: [{ before: row or null, after: row or null }], from each
// side's lines cut into rows (code.js's layout()). A line that wraps into more rows than
// the one it faces, or faces nothing, has null beside it.
export function rowsOf(pairs, was, now) {
  const rows = [];
  const of = (laid, line) => (line === null ? [] : laid.rows.slice(laid.first[line], laid.first[line + 1] ?? laid.rows.length));
  for (const pair of pairs) {
    const a = of(was, pair.before), b = of(now, pair.after);
    for (let i = 0; i < Math.max(a.length, b.length); i++) rows.push({ before: a[i] ?? null, after: b[i] ?? null });
  }
  return rows;
}
