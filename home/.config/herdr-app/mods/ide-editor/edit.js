// What the editor's keys do to a buffer: moving, selecting, typing, the line commands, undo.
// No herdr imports: test with node.
//   buffer: { lines, anchor, head, x, undo, redo, serial, closers, tabSize, hardTabs, lang,
//             lock, laid }
//     lines, laid: code.js's; anchor, head: the selection's ends (the cursor is head)
//     x: the column up and down keep to; lock: set when the text may not change
//     undo, redo: [{ id, kind, edits: [{ from, removed, inserted }], before, after }]
//       an edit put `inserted` where `removed` began at `from`; before, after: the selection
//     closers: where a closing bracket typing added still waits to be typed over
//     lang: what the language says about typing (LANG's shape)
// act() answers { splices, clip }: the runs of lines it replaced, [{ from, drop, texts }] in
// the order made, for whoever colors them; and text for the clipboard, or null.
import { PLAIN, lineOf, same, ordered, clamp, colOf, sideways, vertical, wordLeft, wordRight, textBetween } from "./code.js";

const WORD = /[\w$À-￿]/;
const PAIRS = [["(", ")"], ["[", "]"], ["{", "}"]], QUOTES = [['"', '"'], ["'", "'"], ["`", "`"]];
// A language that says nothing: VS Code's own defaults.
export const LANG = { comment: null, block: null, closing: [...PAIRS, ...QUOTES], surround: [...PAIRS, ...QUOTES], brackets: PAIRS, before: ";:.,=}])> \n\t", increase: null };
// Commands that leave the text alone, so a locked buffer takes them too.
const READS = new Set(["copy", "select-all", "select-line"]);
const MOVES = new Set(["left", "right", "up", "down", "page-up", "page-down", "word-left", "word-right", "line-start", "line-end", "top", "bottom"]);

// tokenize.mjs's `config` as a buffer's `lang`.
export function langOf(config) {
  let increase = null;
  try { if (config?.increase) increase = new RegExp(config.increase); } catch { /* a pattern this engine can't read: no rule */ }
  return {
    comment: config?.comment ?? null, block: config?.block ?? null, increase,
    closing: config?.closing ?? LANG.closing, surround: config?.surround ?? LANG.surround, brackets: config?.brackets ?? LANG.brackets, before: config?.before ?? LANG.before,
  };
}

// The id of the text as it is now: the same again after an undo back to it.
export const stateOf = (b) => (b.undo.length ? b.undo[b.undo.length - 1].id : 0);

// Ends the run of typing that one undo takes back.
export function seal(b) {
  const last = b.undo[b.undo.length - 1];
  if (last) last.kind = "done";
}

// Where text put at a position ends.
function after(pos, text) {
  const at = text.lastIndexOf("\n");
  if (at < 0) return { line: pos.line, col: pos.col + text.length };
  return { line: pos.line + text.split("\n").length - 1, col: text.length - at - 1 };
}

function cut(src, from, to) {
  const out = [];
  let at = 0;
  for (const [text, color, style] of src) {
    const start = Math.max(at, from), end = Math.min(at + text.length, to);
    if (start < end) out.push([text.slice(start - at, end - at), color, style]);
    at += text.length;
  }
  return out;
}

function joined(src) {
  const out = [];
  for (const span of src) {
    const last = out[out.length - 1];
    if (last && last[1] === span[1] && last[2] === span[2]) last[0] += span[0];
    else out.push([...span]);
  }
  return out;
}

// The color new text takes until tokenize.mjs has seen it: that of the text before it.
function styleAt(src, col) {
  let at = 0;
  for (const [text, color, style] of src) {
    at += text.length;
    if (at >= col && text) return [color, style];
  }
  return [PLAIN, 0];
}

// The one way text changes: [from, to) becomes `text`. The lines around keep their colors.
// `srcs`: colors for the new lines, when whole lines are replaced by lines that had some.
export function replace(b, from, to, text, srcs) {
  const { lines, tabSize } = b, first = lines[from.line], last = lines[to.line];
  const removed = textBetween(lines, from, to), parts = text.split("\n");
  const head = cut(first.src, 0, from.col), tail = cut(last.src, to.col, last.raw.length), [color, style] = styleAt(first.src, from.col);
  const made = srcs ? srcs.map((src) => lineOf(src, tabSize)) : parts.map((part, i) => lineOf(joined([
    ...(i ? [] : head), ...(part ? [[part, i ? PLAIN : color, i ? 0 : style]] : []), ...(i === parts.length - 1 ? tail : []),
  ]), tabSize));
  lines.splice(from.line, to.line - from.line + 1, ...made);
  return { end: after(from, text), removed, splice: { from: from.line, drop: to.line - from.line + 1, texts: made.map((line) => line.raw) } };
}

// Files an edit under undo, as part of the last one when it carries the same typing on.
function record(b, kind, edits, before) {
  const last = b.undo[b.undo.length - 1], made = { anchor: b.anchor, head: b.head };
  b.redo.length = 0;
  b.serial++;
  if (last && last.kind === kind && edits.length === 1 && last.edits.length === 1) {
    const had = last.edits[0], e = edits[0], bare = !had.inserted && !e.inserted;
    // Typing: one undo per word and the blanks after it.
    const typed = kind === "type" && !e.removed && same(after(had.from, had.inserted), e.from) && !(WORD.test(e.inserted) && /\s$/.test(had.inserted));
    const back = kind === "back" && bare && same(after(e.from, e.removed), had.from), forward = kind === "delete" && bare && same(e.from, had.from);
    if (typed) had.inserted += e.inserted;
    else if (back) { had.from = e.from; had.removed = e.removed + had.removed; }
    else if (forward) had.removed += e.removed;
    if (typed || back || forward) { last.after = made; last.id = b.serial; return; }
  }
  b.undo.push({ id: b.serial, kind, edits, before, after: made });
}

function replay(b, from, to, forward) {
  const rec = from.pop(), splices = [];
  if (!rec) return splices;
  const edits = forward ? rec.edits : [...rec.edits].reverse();
  for (const e of edits) splices.push(replace(b, e.from, after(e.from, forward ? e.removed : e.inserted), forward ? e.inserted : e.removed).splice);
  rec.kind = "done";
  to.push(rec);
  ({ anchor: b.anchor, head: b.head } = forward ? rec.after : rec.before);
  b.x = null;
  return splices;
}

function move(b, how, extend, page) {
  const { lines } = b, [from, to] = ordered(b.anchor, b.head), empty = same(from, to);
  let head = b.head, x = null;
  if (how === "left") head = !extend && !empty ? from : sideways(lines, head, -1);
  else if (how === "right") head = !extend && !empty ? to : sideways(lines, head, 1);
  else if (how === "up" || how === "down" || how === "page-up" || how === "page-down") {
    if (!b.laid) return;
    ({ pos: head, x } = vertical(b.laid, lines, head, (how.endsWith("up") ? -1 : 1) * (how.startsWith("page") ? Math.max(1, page ?? 1) : 1), b.x));
  } else if (how === "word-left") head = wordLeft(lines, head);
  else if (how === "word-right") head = wordRight(lines, head);
  else if (how === "line-start") head = { line: head.line, col: head.col === lines[head.line].lead ? 0 : lines[head.line].lead };
  else if (how === "line-end") head = { line: head.line, col: lines[head.line].raw.length };
  else if (how === "top") head = { line: 0, col: 0 };
  else head = { line: lines.length - 1, col: lines[lines.length - 1].raw.length };
  b.head = head; b.x = x;
  if (!extend) b.anchor = head;
}

// The lines a line command works on: the selection's, less a last one it only reaches the
// start of.
function block(b) {
  const [from, to] = ordered(b.anchor, b.head);
  return [from.line, to.line > from.line && to.col === 0 ? to.line - 1 : to.line];
}

// Runs a command by name. `arg`: the text for "insert" and "paste", the rows of a page for
// the page moves. Null when the name isn't one, or the buffer is locked against it.
export function act(b, name, arg) {
  const { lines } = b, extend = name.startsWith("select-"), how = extend ? name.slice(7) : name;
  const out = { splices: [], clip: null };
  if (MOVES.has(how)) {
    move(b, how, extend, arg);
    seal(b);
    b.closers = [];
    return out;
  }
  if (b.lock && !READS.has(name)) return null;
  const before = { anchor: b.anchor, head: b.head }, [from, to] = ordered(b.anchor, b.head), empty = same(from, to), edits = [];
  const unit = b.hardTabs ? "\t" : " ".repeat(b.tabSize);
  const end = (line) => ({ line, col: lines[line].raw.length });
  const put = (at, until, text, srcs) => {
    const made = replace(b, at, until, text, srcs);
    out.splices.push(made.splice);
    edits.push({ from: at, removed: made.removed, inserted: text });
    return made.end;
  };
  // Ends a command: the selection it leaves, and its edits as one undo.
  const done = (kind, anchor, head = anchor) => {
    b.anchor = clamp(anchor, lines); b.head = clamp(head, lines); b.x = null;
    if (edits.length) record(b, kind, edits, before);
    return out;
  };
  // Both ends of the selection, each moved by what `fix` says happened on its line.
  const kept = (kind, fix) => done(kind, fix(before.anchor), fix(before.head));
  const waiting = b.closers;
  if (name !== "insert" && name !== "backspace") b.closers = [];

  switch (name) {
    case "select-all":
      b.anchor = { line: 0, col: 0 }; b.head = end(lines.length - 1); b.x = null;
      return out;
    case "select-line":
      b.anchor = { line: from.line, col: 0 }; b.head = to.line < lines.length - 1 ? { line: to.line + 1, col: 0 } : end(to.line); b.x = null;
      return out;
    case "copy":
      // Nothing selected: the cursor's whole line, as VS Code copies it.
      out.clip = empty ? `${lines[from.line].raw}\n` : textBetween(lines, from, to);
      return out;
    case "undo": out.splices = replay(b, b.undo, b.redo, false); return out;
    case "redo": out.splices = replay(b, b.redo, b.undo, true); return out;

    case "insert": {
      const ch = String(arg ?? ""), next = lines[to.line].raw[to.col], prev = lines[from.line].raw[from.col - 1];
      if (!ch) return out;
      const around = empty ? null : b.lang.surround.find((p) => p[0] === ch);
      if (around) {
        put(to, to, around[1]);
        put(from, from, around[0]);
        b.closers = [];
        return kept("wrap", (p) => (p.line === from.line ? { line: p.line, col: p.col + 1 } : p));
      }
      // A closer typing added is typed over, not doubled.
      const owed = empty ? waiting.findIndex((c) => same(c, from)) : -1;
      if (owed >= 0 && next === ch) {
        waiting.splice(owed, 1);
        b.anchor = b.head = { line: from.line, col: from.col + 1 }; b.x = null;
        return out;
      }
      const pair = b.lang.closing.find((p) => p[0] === ch);
      // A quote closes itself only where it starts something: not after a word or its twin.
      if (pair && (next === undefined || b.lang.before.includes(next)) && !(pair[0] === pair[1] && prev !== undefined && (WORD.test(prev) || prev === ch))) {
        put(from, to, ch + pair[1]);
        const at = { line: from.line, col: from.col + 1 };
        b.closers = empty ? waiting.map((c) => (c.line === at.line && c.col >= from.col ? { line: c.line, col: c.col + 2 } : c)) : [];
        b.closers.push(at);
        return done("pair", at);
      }
      const landed = put(from, to, ch);
      b.closers = empty && !ch.includes("\n") ? waiting.map((c) => (c.line === from.line && c.col >= from.col ? { line: c.line, col: c.col + ch.length } : c)) : [];
      return done("type", landed);
    }
    case "paste":
      return arg ? done("paste", put(from, to, String(arg).replace(/\r\n?/g, "\n"))) : out;

    case "newline": {
      const line = lines[from.line], raw = line.raw, indent = raw.slice(0, Math.min(line.lead, from.col));
      const head = raw.slice(0, from.col), opener = b.lang.brackets.find((p) => p[0] === head.trimEnd().slice(-1));
      const closes = opener && lines[to.line].raw.slice(to.col).trimStart().startsWith(opener[1]);
      const deeper = Boolean(opener) || (b.lang.increase?.test(head) ?? false);
      // A line left with nothing but its indentation gives it up.
      const start = empty && line.blank && from.col === raw.length ? { line: from.line, col: 0 } : from;
      // Between a pair: the closer goes on a line of its own.
      if (closes) {
        put(start, to, `\n${indent}${unit}\n${indent}`);
        return done("newline", { line: start.line + 1, col: indent.length + unit.length });
      }
      return done("newline", put(start, to, `\n${indent}${deeper ? unit : ""}`));
    }
    case "line-below": {
      const line = lines[b.head.line];
      return done("newline", put(end(b.head.line), end(b.head.line), `\n${line.raw.slice(0, line.lead)}`));
    }
    case "line-above": {
      const line = lines[b.head.line], indent = line.raw.slice(0, line.lead), at = { line: b.head.line, col: 0 };
      put(at, at, `${indent}\n`);
      return done("newline", { line: at.line, col: indent.length });
    }

    case "backspace": {
      if (!empty) { b.closers = []; put(from, to, ""); return done("cut", from); }
      if (from.col === 0) {
        b.closers = [];
        if (!from.line) return out;
        const at = end(from.line - 1);
        put(at, from, "");
        return done("back", at);
      }
      const line = lines[from.line], raw = line.raw, owed = waiting.findIndex((c) => same(c, from));
      // An opener goes with the closer typing gave it.
      if (owed >= 0 && b.lang.closing.some((p) => p[0] === raw[from.col - 1] && p[1] === raw[from.col])) {
        const at = { line: from.line, col: from.col - 1 };
        put(at, { line: from.line, col: from.col + 1 }, "");
        waiting.splice(owed, 1);
        return done("pair", at);
      }
      let n = 1;
      // In the indentation, spaces go a tab stop at a time.
      if (from.col <= line.lead && !b.hardTabs && raw[from.col - 1] === " ") {
        n = ((from.col - 1) % b.tabSize) + 1;
        while (n > 1 && raw.slice(from.col - n, from.col) !== " ".repeat(n)) n--;
      } else if (from.col > 1 && /[\uDC00-\uDFFF]/.test(raw[from.col - 1]) && /[\uD800-\uDBFF]/.test(raw[from.col - 2])) n = 2;
      const at = { line: from.line, col: from.col - n };
      put(at, from, "");
      b.closers = waiting.map((c) => (c.line === from.line && c.col >= from.col ? { line: c.line, col: c.col - n } : c));
      return done("back", at);
    }
    case "delete": {
      if (!empty) { put(from, to, ""); return done("cut", from); }
      const until = sideways(lines, from, 1);
      if (same(until, from)) return out;
      put(from, until, "");
      return done("delete", from);
    }
    case "delete-word-left": case "delete-word-right": case "delete-line-left": case "delete-line-right": {
      const reach = name === "delete-word-left" ? wordLeft(lines, from) : name === "delete-word-right" ? wordRight(lines, from)
        : name === "delete-line-left" ? (from.col ? { line: from.line, col: 0 } : sideways(lines, from, -1))
        : from.col < lines[from.line].raw.length ? end(from.line) : sideways(lines, from, 1);
      const [a, z] = empty ? ordered(reach, from) : [from, to];
      if (same(a, z)) return out;
      put(a, z, "");
      return done("cut", a);
    }

    case "tab":
      if (from.line === to.line) {
        const col = colOf(lines[from.line], from.col);
        return done("tab", put(from, to, b.hardTabs ? "\t" : " ".repeat(b.tabSize - (col % b.tabSize))));
      }
    // falls through: over several lines Tab indents them
    case "indent": case "outdent": {
      const [a, z] = block(b), by = new Map();
      for (let at = a; at <= z; at++) {
        const raw = lines[at].raw, start = { line: at, col: 0 };
        if (name !== "outdent") { if (!lines[at].blank) { put(start, start, unit); by.set(at, unit.length); } continue; }
        const n = raw[0] === "\t" ? 1 : Math.min(b.tabSize, raw.search(/[^ ]|$/));
        if (n) { put(start, { line: at, col: n }, ""); by.set(at, -n); }
      }
      // A selection that starts at a line's start still does.
      return kept("indent", (p) => (!by.has(p.line) || (p.col === 0 && !empty) ? p : { line: p.line, col: Math.max(0, p.col + by.get(p.line)) }));
    }

    case "comment": {
      const [a, z] = block(b), mark = b.lang.comment;
      if (mark) {
        const all = [];
        for (let at = a; at <= z; at++) if (!lines[at].blank) all.push(at);
        const rows = all.length ? all : [a];
        const on = rows.every((at) => lines[at].raw.startsWith(mark, lines[at].lead)), col = Math.min(...rows.map((at) => lines[at].lead)), by = new Map();
        for (const at of rows) {
          const { raw, lead } = lines[at];
          if (on) {
            const n = mark.length + (raw[lead + mark.length] === " " ? 1 : 0);
            put({ line: at, col: lead }, { line: at, col: lead + n }, "");
            by.set(at, { at: lead, n: -n });
          } else {
            put({ line: at, col }, { line: at, col }, `${mark} `);
            by.set(at, { at: col, n: mark.length + 1 });
          }
        }
        return kept("comment", (p) => {
          const moved = by.get(p.line);
          return !moved || p.col < moved.at ? p : { line: p.line, col: Math.max(moved.at, p.col + moved.n) };
        });
      }
      if (!b.lang.block) return out;
      // No mark for one line: the lines go in one comment, or come out of it.
      const [open, close] = b.lang.block, lead = lines[a].lead, text = lines[z].raw.trimEnd();
      const on = lines[a].raw.startsWith(open, lead) && text.endsWith(close) && (a !== z || text.length >= lead + open.length + close.length);
      if (on) {
        const start = text.length - close.length - (text[text.length - close.length - 1] === " " ? 1 : 0);
        put({ line: z, col: start }, { line: z, col: text.length }, "");
        put({ line: a, col: lead }, { line: a, col: lead + open.length + (lines[a].raw[lead + open.length] === " " ? 1 : 0) }, "");
      } else {
        put(end(z), end(z), ` ${close}`);
        put({ line: a, col: lead }, { line: a, col: lead }, `${open} `);
      }
      return kept("comment", (p) => p);
    }

    case "move-up": case "move-down": case "copy-up": case "copy-down": {
      const [a, z] = block(b), up = name.endsWith("up"), own = lines.slice(a, z + 1).map((line) => line.src);
      const rows = (srcs) => srcs.map((src) => src.map((span) => span[0]).join("")).join("\n");
      if (name.startsWith("copy")) {
        put({ line: a, col: 0 }, end(z), rows([...own, ...own]), [...own, ...own]);
        return kept("lines", (p) => (up ? p : { line: p.line + own.length, col: p.col }));
      }
      if (up ? a === 0 : z === lines.length - 1) return out;
      const other = lines[up ? a - 1 : z + 1].src, srcs = up ? [...own, other] : [other, ...own];
      put({ line: up ? a - 1 : a, col: 0 }, end(up ? z : z + 1), rows(srcs), srcs);
      return kept("lines", (p) => ({ line: p.line + (up ? -1 : 1), col: p.col }));
    }
    case "cut":
      if (!empty) { out.clip = textBetween(lines, from, to); put(from, to, ""); return done("cut", from); }
      out.clip = `${lines[from.line].raw}\n`;
    // falls through: with nothing selected, the cursor's line is what is cut
    case "delete-line": {
      const [a, z] = name === "cut" ? [from.line, from.line] : block(b);
      if (z < lines.length - 1) put({ line: a, col: 0 }, { line: z + 1, col: 0 }, "");
      else if (a > 0) put(end(a - 1), end(z), "");
      else put({ line: 0, col: 0 }, end(z), "");
      return done("lines", { line: Math.min(a, lines.length - 1), col: before.head.col });
    }
    default:
      return null;
  }
}
