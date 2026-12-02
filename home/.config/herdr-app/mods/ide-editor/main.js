// The IDE column's editor area: tabs opened from ide-explorer (files) and ide-changes (diffs),
// or by shared "ide.reveal" (a file, maybe at a line: ide-panel, ide-search, ide-quick-open).
// A file is one editor, drawn and edited here: code.js lays its lines out, edit.js is what the
// keys do, and tokenize.mjs colors it the way Cursor does. tokenize.mjs runs beside Herdr
// under node and is told of each edit, so only the lines an edit changed are colored again;
// until it answers, new text takes the color of the text before it. Without Cursor or node
// the editor works the same, in one color. Its font is Cursor's too: "editor.fontFamily",
// "editor.fontSize" and "editor.lineHeight", as shared "ide.settings" carries them.
// cmd-s saves, and "files.autoSave" in shared "ide.settings" (ide-title's) saves by itself. A
// save goes through only while the file on disk is still the one that was read; otherwise
// the view asks which version to keep.
// A diff is the file as its last commit has it beside the file as it is, both whole, lines
// facing each other (diff.js): what was taken out is marked on the left, what was put in on
// the right, and the lines one side has more of face empty rows. It is read-only, and so is
// a deleted file, which shows as its last commit has it.
// The area splits into groups, side by side or stacked, each with its own tabs (groups.js).
// A file open in two groups is one text with a cursor and a scroll position in each. A tab,
// or a file dragged out of ide-explorer (shared "ide.drag"), let go over a group opens in it:
// among its tabs where it is let go over them, or near one of the group's edges in a new
// group on that side. The border between two groups drags.
// Commands, from keys.json and the other IDE mods: "focus", "save", "close" (the active
// tab), "next" and "prev" (cycle the tabs), "split-right" and "split-down" (the active tab
// in a new group), "group-left", "group-right", "group-up" and "group-down" (the keyboard to
// the group on that side), and every name edit.js's act() takes, which is what the editor's
// own keys run (KEYS). "insert:<text>" types text. All of them act on the group with the
// keyboard.
import net from "net";
import * as fs from "fs/promises";
import { Buffer } from "buffer";
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, Scrollbar, VirtualListScrollHandle, v_virtual_list } from "gpui-base";
import { exec, readTextFile, writeTextFile, watchFolder, appHome, theme, settings, window, layout as shownLayout, shared, setShared, keys, nextCommand, run, checking } from "herdr";
import { loadIcons, FileIcon } from "./icons.js";
import { lineOf, plainLine, colOf, guidesOf, layout, same, ordered, clamp, rowOf, hit, wordAt, pieces, shifted } from "./code.js";
import { LANG, langOf, stateOf, seal, act } from "./edit.js";
import { sanitize, restore, stored, withTab, beside, divide, shut, place, zone, moved, withSizes } from "./groups.js";
import { sidesOf, marksOf, rowsOf } from "./diff.js";

const LIMIT = 400000; // characters shown per file; a longer file is cut short and read-only
const REMOTE_EDIT_LIMIT = 200000; // a save to another machine travels as one program argument
const MAX_DIFF = 2 * LIMIT; // characters of git's diff of a file, which holds both sides
const WHOLE = 1000000; // lines of context that make a diff hold the whole file
const TABS = 35; // the tab bar's height
const DRAG_PX = 5; // a press on a tab that moves this far is a drag
const DRAG_FRESH_MS = 60000; // an older "ide.drag" is one whose end was missed
const SPARE = 2; // scroll handles kept ready
const SIDES = ["left", "right", "up", "down"];
// What the cursor and the scroll position are made of: a file open in two groups has these
// once for each, and everything else once.
const PANE = ["anchor", "head", "x", "scroll", "goto", "metrics", "drawn", "laid"];
const SETTLE_MS = 300, LOCAL_POLL_MS = 15000, REMOTE_POLL_MS = 5000;
const REVEAL_FRESH_MS = 5000; // an older "ide.reveal" was for an editor that is gone
const DIAL_MS = 4000; // tokenize.mjs gets this long to start
const GREET_MS = 1000, HELLO = '{"hello":"ide-editor tokenizer"}\n'; // what it says first, and how long it gets to
const RETRY_MS = 60000; // after it could not start, the next try
const IDLE_MS = 600000; // with no file open this long, its connection is let go
const HOLD_MS = 300; // a file just opened waits this long for its colors before it shows without
const AHEAD = 100; // lines past the cursor that have to be colored for it to show
const RESYNCS = 3;
const COLS_UNMEASURED = 160, RULER = 50, SCROLLBAR = 14;
const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const FONT = { fontFamily: "Menlo", fontSize: 12, lineHeight: 18 }; // VS Code's editor font on macOS
// The editor's keys, each a command of edit.js. Modifiers in this order: ctrl, alt, cmd, shift.
// Three more are in keys.json ("mod:ide-editor"), since Herdr binds them for itself
// elsewhere: cmd-/ ("comment"), cmd-] ("indent") and cmd-[ ("outdent").
const KEYS = {
  left: "left", right: "right", up: "up", down: "down",
  "shift-left": "select-left", "shift-right": "select-right", "shift-up": "select-up", "shift-down": "select-down",
  "alt-left": "word-left", "alt-right": "word-right", "alt-shift-left": "select-word-left", "alt-shift-right": "select-word-right",
  "cmd-left": "line-start", "cmd-right": "line-end", "cmd-shift-left": "select-line-start", "cmd-shift-right": "select-line-end",
  home: "line-start", end: "line-end", "shift-home": "select-line-start", "shift-end": "select-line-end", "ctrl-a": "line-start", "ctrl-e": "line-end",
  "cmd-up": "top", "cmd-down": "bottom", "cmd-shift-up": "select-top", "cmd-shift-down": "select-bottom",
  pageup: "page-up", pagedown: "page-down", "shift-pageup": "select-page-up", "shift-pagedown": "select-page-down",
  enter: "newline", "shift-enter": "newline", "cmd-enter": "line-below", tab: "tab", "shift-tab": "outdent",
  backspace: "backspace", "shift-backspace": "backspace", delete: "delete", "ctrl-h": "backspace", "ctrl-d": "delete",
  "alt-backspace": "delete-word-left", "alt-delete": "delete-word-right", "cmd-backspace": "delete-line-left", "cmd-delete": "delete-line-right", "ctrl-k": "delete-line-right",
  "alt-up": "move-up", "alt-down": "move-down", "alt-shift-up": "copy-up", "alt-shift-down": "copy-down", "cmd-shift-k": "delete-line",
  "cmd-a": "select-all", "cmd-l": "select-line", "cmd-c": "copy", "cmd-x": "cut", "cmd-v": "paste", "cmd-z": "undo", "cmd-shift-z": "redo",
  escape: "collapse",
};
// Reads write nothing under .git, so the folder watch doesn't see its own diff.
const READ = ["--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "diff.autoRefreshIndex=false"];
const LOCKS = {
  cut: "Read-only: only the start of this large file is shown.",
  far: "Read-only: this file is too large to save to another machine.",
  changes: "Read-only: this file mixes line endings, which saving from here would change.",
  deleted: "Read-only: this file was deleted. This is how its last commit has it.",
};
const HALVES = ["before", "after"]; // a diff's two sides, left and right
const GONE = "This file is no longer on disk.";

// The tabs of the editor group that has, or last had, the keyboard, shared by ide-explorer,
// ide-changes and ide-editor: what the other mods open into, and read.
//   "ide.open": { [workspaceKey]: { tabs: [Tab], active: Tab id or null } }
//   Tab: { id, kind: "file", path }             path from the workspace root; id is the path
//        { id, kind: "diff", repo, path }        repo: its absolute folder; path: from there
//        either with preview: true while it is the one tab the next preview replaces
// The other groups and how they are laid out, written only here, absent with one group:
//   "ide.groups": { [workspaceKey]: { tree, at, rest: { [group id]: { tabs, active } } } }
//   tree: groups.js's layout; at: the id of the group "ide.open" holds
// A file to show, asked for by ide-panel, ide-search, ide-quick-open and ide-explorer:
//   "ide.reveal": { key: workspaceKey, path, at: when it was asked (ms), line, column, keep, focus, side }
//   line, column: where to put the cursor (left out: where it was); keep: false opens a
//   preview tab; focus: false leaves the keyboard where it is (both default to true);
//   side: true opens it in the group to the right, a new one when there is none.
// A file being dragged out of ide-explorer, written there, null once it is let go:
//   "ide.drag": { key: workspaceKey, path, at: when it began (ms) }
const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);
const viewKey = (key, id) => `${key}\n${id}`;

const readOpen = (key) => sanitize(shared("ide.open")?.[key]);

// Every group of a workspace's editor, as groups.js's state.
const readGroups = (key) => restore(shared("ide.groups")?.[key], readOpen(key));

function writeGroups(key, state) {
  const open = shared("ide.open") ?? {}, had = shared("ide.groups") ?? {}, all = { ...had }, entry = stored(state), here = state.groups[state.at];
  // A workspace whose tabs were forgotten (ide-explorer keeps the last few) loses its groups.
  for (const old of Object.keys(all)) if (old !== key && !(old in open)) delete all[old];
  if (entry) all[key] = entry;
  else delete all[key];
  if (JSON.stringify(all) !== JSON.stringify(had)) setShared("ide.groups", all);
  if (JSON.stringify(here) !== JSON.stringify(open[key])) setShared("ide.open", { ...open, [key]: here });
}

// A preview tab that was edited, double-clicked or revealed stays.
function keep(key, gid, id) {
  const state = readGroups(key), group = state.groups[gid];
  if (!group?.tabs.some((tab) => tab.id === id && tab.preview)) return;
  writeGroups(key, { ...state, groups: { ...state.groups, [gid]: { ...group, tabs: group.tabs.map((tab) => (tab.id === id ? { ...tab, preview: false } : tab)) } } });
}

// A position in a file's other view, after edits (edit.js's splices) made in this one.
function carried(pos, splices, lines) {
  let line = pos.line;
  for (const { from, drop, texts } of splices) {
    if (line >= from + drop) line += texts.length - drop;
    else if (line >= from) line = Math.min(line, from + Math.max(0, texts.length - 1));
  }
  return clamp({ line, col: pos.col }, lines);
}

function find(node, id) {
  if (node?.id === id) return node;
  for (const child of node?.children ?? []) {
    const found = find(child, id);
    if (found) return found;
  }
  return null;
}

const base = (path) => path.split("/").pop();
// Where a tab's file is on its machine.
const pathOf = (ws, tab) => `${tab.kind === "file" ? ws.root : tab.repo}/${tab.path}`;

const HINTS = [
  ["Command palette", "app.palette"],
  ["Go to a file", "mod.open:ide-quick-open"],
  ["Search in files", "ide-activity.search"],
  ["Show the explorer", "ide-activity.explorer"],
  ["Show source control", "ide-activity.changes"],
  ["Show the bottom panel", "layout.toggle:panel"],
  ["Close the IDE", "layout.toggle:ide"],
];

// The key caps of an action's first single-stroke binding, or null when it has none.
function caps(action) {
  const mac = window()?.platform === "macos";
  const names = { cmd: mac ? "⌘" : "Ctrl", ctrl: mac ? "⌃" : "Ctrl", shift: mac ? "⇧" : "Shift", alt: mac ? "⌥" : "Alt", option: mac ? "⌥" : "Alt" };
  const bound = keys().find((k) => k.action === action && !k.keys.includes(" "));
  if (!bound) return null;
  const parts = bound.keys.endsWith("--") ? [...bound.keys.slice(0, -2).split("-"), "-"] : bound.keys.split("-");
  return parts.map((p) => names[p.toLowerCase()] ?? p.toUpperCase());
}

// What a row draws of a line (code.js's pieces), each run of one color an element.
const drawn = (colors, t) => ({ text, color, style }) => {
  let el = div().flex_none().h_full().flex().items_center().whitespace_nowrap().text_color(colors[color] ?? t.foreground).child(text);
  if (style & 1) el = el.italic();
  if (style & 2) el = el.font_bold();
  if (style & 4) el = el.underline();
  if (style & 8) el = el.line_through();
  return el;
};

// How the file is already indented, as VS Code guesses it: tabs, or the step in spaces that
// its lines most often move by.
function indentOf(text) {
  let tabbed = 0, spaced = 0, before = 0;
  const steps = new Map();
  for (const line of text.split("\n", 2000)) {
    if (!line.trim()) continue;
    const width = line[0] === "\t" ? 0 : line.length - line.trimStart().length;
    if (line[0] === "\t") tabbed++;
    else if (width) spaced++;
    const step = Math.abs(width - before);
    if (step) steps.set(step, (steps.get(step) ?? 0) + 1);
    before = width;
  }
  if (tabbed > spaced) return { tabSize: 4, hardTabs: true };
  return { tabSize: [2, 4, 8].reduce((best, n) => ((steps.get(n) ?? 0) > (steps.get(best) ?? 0) ? n : best), 2), hardTabs: false };
}

// A file's text as the editor holds it: its lines, how they end, and why it can't be edited.
function parse(ws, text) {
  const shown = text.length > LIMIT ? text.slice(0, LIMIT) : text, eol = shown.includes("\r\n") ? "\r\n" : "\n", rows = shown.split(/\r?\n/);
  const lock = text.length > LIMIT ? LOCKS.cut : rows.join(eol) !== shown ? LOCKS.changes : ws.on && text.length > REMOTE_EDIT_LIMIT ? LOCKS.far : null;
  return { rows, eol, lock };
}

// What a tab shows now: { ok: true, text, lock } for a file (all of it; lock: why it can't
// be edited, when that isn't for its text), { ok: true, patch } for a diff (git's, from its
// first "@@" on, with the whole file in it), or { ok: false, problem, missing } when there is
// nothing to show.
async function read(tab, ws) {
  if (tab.kind === "file") {
    const text = await readTextFile(pathOf(ws, tab), { on: ws.on });
    if (text === null) return { ok: false, problem: GONE, missing: true };
    if (text.includes("\0")) return { ok: false, problem: "This is a binary file: there is no text to show.", missing: false };
    return { ok: true, text, lock: null };
  }
  const diff = (against) => exec("git", [...READ, "diff", ...against, "--no-ext-diff", "--no-textconv", "--no-color", `--unified=${WHOLE}`, "--", tab.path], { cwd: tab.repo, on: ws.on });
  let r = await diff(["HEAD"]);
  if (r.code !== 0) r = await diff(["--cached"]); // a repo without a commit has no HEAD
  if (r.code !== 0) return { ok: false, problem: `git diff failed in ${tab.repo}: ${r.stderr.trim() || "no output"}`, missing: false };
  if (r.stdout.length > MAX_DIFF) return { ok: false, problem: "This file is too large to compare here. Open it from the explorer to read it as it is now.", missing: false };
  const all = r.stdout.replace(/\n$/, "").split("\n"), first = all.findIndex((line) => line.startsWith("@@"));
  if (first < 0) return { ok: false, problem: r.stdout.includes("Binary files") ? "A binary file changed: there is no text diff." : "This file has no uncommitted changes left.", missing: false };
  const patch = all.slice(first);
  // A deleted file has one side: it shows as a file, the way its last commit has it.
  if (all.slice(0, first).some((line) => line.startsWith("deleted file mode"))) return { ok: true, text: sidesOf(patch).before.join("\n"), lock: LOCKS.deleted };
  return { ok: true, patch };
}

// Replaces a file only if it still reads `expected` (null: it must not exist). Here Herdr
// checks and swaps in one step. On another machine herdr-core writes without a check, so the
// file is read first; it keeps the file's mode and writes through a symlink.
async function write(path, text, expected, on) {
  if (!on) return writeTextFile(path, text, expected);
  if (await readTextFile(path, { on }) !== expected) throw new Error("the file changed on its machine");
  const r = await exec("sh", ["-c", 'printf %s "$3" | hc file write --on "$1" "$2"', "ide-editor", on, path, text]);
  if (r.code !== 0) throw new Error(r.stderr.trim() || `hc file write exited with ${r.code}`);
  return null;
}

export default class IdeEditor extends View {
  init(_props, cx) {
    this.ws = null;
    this.key = null;
    this.handle = cx.focus_handle();
    // viewKey -> a file's editor, which is edit.js's buffer and more:
    //   { kind: "code", key, ws, tab, id, name, lines, anchor, head, x, undo, redo, serial,
    //     closers, tabSize, hardTabs, lang, lock, laid,
    //     eol, guides, scroll, goto, metrics, drawn, doc, sync, held, painted,
    //     disk, saved, dirty, editedAt, saving, conflict, failed, asking, leaving }
    //   id: what tokenize.mjs knows it by (its viewKey); name: its path on its machine
    //   eol: how its lines end on disk; guides: code.js's; goto: "center" or "near" when the
    //   cursor has to be scrolled to once drawn; metrics, drawn: the last render's
    //   { height, gutter, cell, zoom, cols } and row count
    //   doc: tokenize.mjs's { colors, ui }; sync: { opened, later, tries } once it was told
    //   of the file: the number of that open, the edits since that it has not answered
    //   ([{ n, from, drop, add }]), and how often it had to be told again in a row
    //   held: just opened, not shown until its colors are there (painted: how many lines')
    //   disk: the file as last read or written; saved: the buffer's state then (stateOf)
    //   conflict: { disk } when the file changed under unsaved edits (null: it was deleted)
    //   failed: why the last save didn't happen; asking: the close question is up
    //   leaving: { refocus, group } when the tab closes there as soon as it is saved
    //   bound, panes: the group whose cursor and scroll position (PANE) the view holds now
    //   (null: the first to draw it), and those of the other groups that show the file
    // or a diff:
    //   { kind: "diff", key, ws, tab, text, sides: { before, after }, pairs, marks,
    //     scroll, goto, metrics, drawn, laid, bound, panes }
    //   text: git's diff, as read; pairs, marks: diff.js's; laid: { cols, rows } (rowsOf)
    //   a side is what tokenize.mjs colors of it, with the fields of a file's editor that
    //   takes: { id, name, lines, tabSize, guides, doc, sync, held, painted, head }
    //   head: its first changed line, which has to be colored for the diff to show
    // A file with unsaved edits keeps its view while another workspace is shown.
    this.views = new Map();
    this.problems = new Map(); // viewKey -> why it has no view
    this.loading = new Set();
    this.shown = new Map(); // group id -> the tab it showed when last drawn
    this.wide = new Map(); // group id -> its width
    this.jump = null; // { id, group, line, column, focus }: a reveal waiting for its file's view
    this.revealed = null;
    this.dueAt = 0;
    this.cell = null; // the width of one character of the code font, once a ruler is drawn
    this.drag = null; // { view, group }: where the mouse is selecting text
    this.lift = null; // { group, tab, x, y, moved }: a tab pressed, dragged once it has moved
    // Where a dragged tab or file would land: { group, where, what }, where being groups.js's
    // zone, or "tab" with { index, x, y }: among the group's tabs, as of the pointer at (x, y)
    this.target = null;
    this.sash = null; // { key, path, index, row, from, start, sizes }: a border between groups being dragged
    this.spans = new Map(); // a split's path -> its length along its direction
    this.spare = []; // scroll handles made ahead (bind)
    this.stocking = false;
    // tokenize.mjs: `link` is set while a task keeps a connection to it up, `socket` while
    // there is one; `sent`: the writes so far, in order; `asked`: the last message's number
    this.link = null;
    this.socket = null;
    this.sent = Promise.resolve();
    this.asked = 0;
    this.colorless = false; // it could not be started: files show at once, in one color
    this.usedAt = 0;
    this.warmed = false;
    if (checking()) return;
    loadIcons(cx);
    cx.timer.every(500, (cx) => this.tick(cx));
    cx.spawn(async (cx) => { for (;;) { this.command(await nextCommand(), cx); cx.notify(); } });
  }

  view(id) {
    return this.views.get(viewKey(this.key, id));
  }

  files() {
    return [...this.views.values()].filter((view) => view.kind === "code");
  }

  // Everything tokenize.mjs colors: each file's editor, and both sides of each diff.
  texts() {
    return [...this.views.values()].flatMap((view) => (view.kind === "code" ? [view] : HALVES.map((half) => view.sides[half])));
  }

  // The one of them it knows by `id`.
  colored(id) {
    const view = this.views.get(id), cut = id.lastIndexOf("\n");
    return view?.kind === "code" ? view : this.views.get(id.slice(0, cut))?.sides?.[id.slice(cut + 1)] ?? null;
  }

  drop(k) {
    const view = this.views.get(k);
    if (!view) return;
    view.gone = true;
    view.scroll.release();
    for (const pane of view.panes.values()) pane.scroll.release();
    this.views.delete(k);
    if (this.drag?.view === view) this.drag = null;
    for (const text of view.kind === "code" ? [view] : HALVES.map((half) => view.sides[half])) if (text.sync) this.send({ op: "close", doc: text.id });
  }

  // Gives a view the cursor and the scroll position it has in a group, and puts aside the
  // ones it held. A group new to it starts where the last one was.
  // False when the group is new to the view and has to wait a frame: its scroll handle can't
  // be made while `rendering`, and none was made ahead (stock).
  bind(view, gid, rendering = false) {
    if (view.bound === gid) return true;
    if (view.bound !== null) {
      let pane = view.panes.get(gid);
      if (!pane) {
        const scroll = this.spare.pop() ?? (rendering ? null : VirtualListScrollHandle.new());
        if (!scroll) return false;
        pane = { x: null, scroll, goto: "center", metrics: null, drawn: 0, laid: null };
      }
      view.panes.set(view.bound, Object.fromEntries(PANE.map((field) => [field, view[field]])));
      Object.assign(view, pane);
      view.panes.delete(gid);
    }
    view.bound = gid;
    return true;
  }

  // Makes scroll handles ahead, from a task, for the groups a render finds new to a file.
  stock(cx) {
    if (this.stocking || this.spare.length >= SPARE) return;
    this.stocking = true;
    cx.spawn(async (cx) => {
      await cx.sleep(1); // a task runs inside the call that spawned it, the render, until it first waits
      this.stocking = false;
      while (this.spare.length < SPARE) this.spare.push(VirtualListScrollHandle.new());
      cx.notify();
    });
  }

  // Forgets a view's cursors in the groups that no longer show its file.
  prune(view, groups) {
    for (const [gid, pane] of view.panes) if (!groups.includes(gid)) { pane.scroll.release(); view.panes.delete(gid); }
    if (view.bound === null || groups.includes(view.bound)) return;
    const [next] = view.panes.keys();
    // With no other group showing it, whichever draws it next takes it as it is: a tab
    // moved to another group keeps its place.
    view.bound = null;
    if (next === undefined) return;
    view.scroll.release();
    Object.assign(view, view.panes.get(next));
    view.panes.delete(next);
    view.bound = next;
  }

  enter(ws, key, cx) {
    this.watch?.cancel();
    // Unsaved edits outlive the switch: autosave writes them now, and without it they wait.
    for (const view of this.views.values()) if (this.auto(view).autoSave !== "off") this.save(view, cx, false);
    this.ws = ws; this.key = key;
    this.shown.clear(); this.jump = null; this.dueAt = 0;
    this.lift = null; this.target = null; this.sash = null;
    this.problems.clear();
    if (ws && !ws.on && !checking()) this.follow(ws, cx);
  }

  // watchFolder is local; a file on another machine is only polled.
  follow(ws, cx) {
    cx.spawn(async (cx) => {
      try {
        while (this.ws === ws) {
          this.watch = watchFolder(ws.root);
          const paths = await this.watch;
          if (this.ws !== ws) return;
          if (paths.length) this.dueAt = Math.min(this.dueAt, Date.now() + SETTLE_MS);
          else await cx.sleep(1000); // a reclaimed watch resolves empty: don't spin on it
        }
      } catch {
        // The watch was refused (64 folders are already watched): the poll still rereads.
      }
    });
  }

  tick(cx) {
    const files = this.files();
    for (const view of files) this.autoSave(view, cx);
    if (this.views.size) this.usedAt = Date.now();
    else if (this.link && Date.now() - this.usedAt > IDLE_MS) this.hang();
    if (!this.ws || window()?.active === false || find(shownLayout(), "ide")?.hidden || Date.now() < this.dueAt) return;
    this.dueAt = Date.now() + (this.ws.on ? REMOTE_POLL_MS : LOCAL_POLL_MS);
    // The tab each group shows; load() takes one read of a file at a time.
    for (const group of Object.values(readGroups(this.key).groups)) {
      const tab = group.tabs.find((had) => had.id === group.active);
      if (tab) this.load(tab, cx);
    }
  }

  // Reads a tab into its view: made the first time, changed only when the disk differs.
  load(tab, cx) {
    const ws = this.ws, key = this.key, k = viewKey(key, tab.id);
    if (!ws || this.loading.has(k) || checking()) return;
    this.loading.add(k);
    cx.spawn(async (cx) => {
      try {
        const got = await read(tab, ws), view = this.views.get(k);
        if (this.ws !== ws) return;
        if (!got.ok) {
          // Unsaved edits stay: the view asks what to do about the missing file.
          if (view?.dirty && got.missing) view.conflict = { disk: null };
          else { this.drop(k); this.problems.set(k, got.problem); }
          return;
        }
        this.problems.delete(k);
        if (got.patch) {
          const text = got.patch.join("\n");
          if (view?.kind === "diff" && view.text === text) return;
          if (view?.kind === "code") this.drop(k); // deleted when it was read last, and back
          this.compare(k, tab, ws, key, got.patch, text, cx);
        } else if (view?.kind !== "code") {
          this.drop(k); // a diff, of a file that is deleted now
          this.open(k, tab, ws, key, got.text, got.lock, cx);
        } else if (got.text === view.disk) view.conflict = null; // the disk is back to what was read
        else if (view.dirty || view.saving) view.conflict = { disk: got.text };
        else this.refill(view, got.text);
        this.land();
      } catch (e) {
        if (this.ws !== ws || this.views.get(k)?.dirty) return;
        this.drop(k);
        this.problems.set(k, `Cannot read this (too large, unreadable, or its machine is unreachable): ${e}`);
      } finally {
        this.loading.delete(k);
        // The folder was left and come back to during the read, whose answer was dropped
        // for it: the next render reads the tab again.
        if (this.ws !== ws && this.key === key) this.shown.clear();
        cx.notify();
      }
    });
  }

  // Makes a file's editor. It shows once its colors are there, or after HOLD_MS without.
  // `locked`: why it can't be edited, when that isn't for its text.
  open(k, tab, ws, key, text, locked, cx) {
    const { rows, eol, lock } = parse(ws, text), { tabSize, hardTabs } = indentOf(text);
    const lines = rows.map((row) => plainLine(row, tabSize)), start = { line: 0, col: 0 };
    const view = {
      kind: "code", key, ws, tab, id: k, name: pathOf(ws, tab), lines, anchor: start, head: start, x: null, undo: [], redo: [], serial: 0, closers: [], tabSize, hardTabs, lang: LANG, lock: locked ?? lock, laid: null,
      eol, guides: guidesOf(lines, tabSize), scroll: VirtualListScrollHandle.new(), goto: null, metrics: null, drawn: 0, doc: { colors: [], ui: {} }, sync: null, held: !this.colorless, painted: 0,
      disk: text, saved: 0, dirty: false, editedAt: 0, saving: false, conflict: null, failed: null, asking: false, leaving: null,
      bound: null, panes: new Map(),
    };
    this.views.set(k, view);
    this.usedAt = Date.now();
    if (this.socket) this.tell(view);
    else this.colors(cx);
    if (view.held) cx.spawn(async (cx) => { await cx.sleep(HOLD_MS); if (view.held) { view.held = false; cx.notify(); } });
    return view;
  }

  // Makes a diff's view, or shows the change as it is now in the one it has: its place on
  // screen stays, and so do the colors of the lines it had.
  compare(k, tab, ws, key, patch, text, cx) {
    const found = sidesOf(patch), marks = marksOf(found), had = this.views.get(k) ?? null;
    // One tab size for both sides, so that the lines that stayed look the same in each.
    const { tabSize } = indentOf((found.after.length ? found.after : found.before).join("\n"));
    const sides = Object.fromEntries(HALVES.map((half) => [half, this.side(`${k}\n${half}`, pathOf(ws, tab), found[half], tabSize, Math.max(0, marks[half].findIndex(Boolean)), had?.sides[half] ?? null)]));
    this.usedAt = Date.now();
    if (!this.socket) this.colors(cx);
    if (had) {
      Object.assign(had, { text, sides, pairs: found.pairs, marks, laid: null });
      for (const pane of had.panes.values()) pane.laid = null;
      return;
    }
    const view = { kind: "diff", key, ws, tab, text, sides, pairs: found.pairs, marks, scroll: VirtualListScrollHandle.new(), goto: "center", metrics: null, drawn: 0, laid: null, bound: null, panes: new Map() };
    this.views.set(k, view);
    cx.spawn(async (cx) => {
      await cx.sleep(HOLD_MS);
      for (const half of HALVES) view.sides[half].held = false;
      cx.notify();
    });
  }

  // One side of a diff. `first`: its first changed line. `had`: the side it takes the place
  // of, whose lines keep their colors where the text is the same; without one it is held
  // back until its colors are there, as a file is.
  side(id, name, rows, tabSize, first, had) {
    const known = new Map(had?.tabSize === tabSize ? had.lines.map((line) => [line.raw, line]) : []);
    const lines = rows.map((row) => known.get(row) ?? plainLine(row, tabSize));
    const side = { id, name, lines, tabSize, guides: guidesOf(lines, tabSize), doc: had?.doc ?? { colors: [], ui: {} }, sync: null, held: !had && !this.colorless, painted: 0, head: { line: first, col: 0 } };
    if (this.socket) this.tell(side);
    return side;
  }

  // Shows what is on disk now in a file's editor: the cursor stays, and so do the lines
  // that did not change, colors and all.
  refill(view, text) {
    const { rows, eol, lock } = parse(view.ws, text), old = view.lines, most = Math.min(old.length, rows.length);
    let top = 0, end = 0;
    while (top < most && old[top].raw === rows[top]) top++;
    while (end < most - top && old[old.length - 1 - end].raw === rows[rows.length - 1 - end]) end++;
    const made = rows.slice(top, rows.length - end).map((row) => plainLine(row, view.tabSize)), drop = old.length - top - end;
    old.splice(top, drop, ...made);
    Object.assign(view, {
      eol, lock, disk: text, undo: [], redo: [], saved: 0, closers: [], x: null, laid: null, guides: guidesOf(old, view.tabSize),
      anchor: clamp(view.anchor, old), head: clamp(view.head, old), dirty: false, conflict: null, failed: null, asking: false, leaving: null,
    });
    for (const pane of view.panes.values()) Object.assign(pane, { anchor: clamp(pane.anchor, old), head: clamp(pane.head, old), x: null, laid: null });
    if (drop || made.length) this.recolor(view, [{ from: top, drop, texts: made.map((line) => line.raw) }]);
  }

  // Keeps a connection to tokenize.mjs up, starting it when it isn't running.
  colors(cx) {
    if (this.link || checking()) return;
    const link = (this.link = {});
    cx.spawn(async (cx) => {
      while (this.link === link) {
        if (!this.views.size && Date.now() - this.usedAt > IDLE_MS) { this.link = null; return; }
        const socket = await this.dial(cx);
        if (this.link !== link) { socket?.close(); return; }
        this.colorless = !socket;
        if (!socket) {
          for (const text of this.texts()) text.held = false;
          cx.notify();
          await cx.sleep(RETRY_MS);
          continue;
        }
        this.socket = socket; this.sent = Promise.resolve();
        this.send({ op: "warm" });
        for (const text of this.texts()) this.tell(text);
        await this.listen(socket, link, cx).catch(() => {}); // an answer that isn't JSON ends it too
        if (this.link !== link) return;
        this.socket = null;
        socket.close();
        await cx.sleep(500);
      }
    });
  }

  // Where tokenize.mjs writes its port and token.
  note() {
    return `${appHome()}/data/ide-editor/tokenizer.json`;
  }

  // A connection to tokenize.mjs, or null when it can't be started (no node).
  async dial(cx) {
    let started = false;
    for (let waited = 0; waited < DIAL_MS; waited += 100) {
      try {
        const { port, token } = JSON.parse(await fs.readFile(this.note(), "utf8"));
        const socket = await net.connect("127.0.0.1", port);
        // It greets first: whatever else has that port now is not sent the token.
        const greeting = await Promise.race([socket.read(), cx.sleep(GREET_MS).then(() => null)]);
        if (greeting && Buffer.from(greeting).toString("utf8") === HELLO) {
          await socket.write(`${JSON.stringify({ token })}\n`);
          return socket;
        }
        socket.close();
      } catch {
        // Not running, or its note is from one that is gone: start it, and look again.
      }
      if (!started) {
        started = true;
        await fs.unlink(this.note()).catch(() => {}); // a note nothing answers at would turn the new one away
        try {
          await exec("sh", ["-c", 'node "$1" --serve "$2" >/dev/null 2>&1 &', "ide-editor", `${appHome()}/mods/ide-editor/tokenize.mjs`, this.note()]);
        } catch {
          return null;
        }
      }
      await cx.sleep(100);
    }
    return null;
  }

  // Lets the connection go; tokenize.mjs leaves by itself a minute later.
  hang() {
    const socket = this.socket;
    this.link = null; this.socket = null;
    socket?.close();
  }

  // Reads tokenize.mjs's answers, a line of JSON each, until the connection ends.
  async listen(socket, link, cx) {
    let parts = [];
    for (;;) {
      const chunk = await socket.read();
      if (!chunk || this.link !== link) return;
      let from = 0;
      for (let at; (at = chunk.indexOf(10, from)) >= 0; from = at + 1) {
        parts.push(chunk.subarray(from, at));
        const all = new Uint8Array(parts.reduce((size, part) => size + part.length, 0));
        let filled = 0;
        for (const part of parts) { all.set(part, filled); filled += part.length; }
        parts = [];
        this.answer(JSON.parse(Buffer.from(all).toString("utf8")));
      }
      if (from < chunk.length) parts.push(chunk.subarray(from));
      cx.notify();
    }
  }

  send(message) {
    const socket = this.socket, data = `${JSON.stringify(message)}\n`;
    if (!socket) return;
    // A write that fails ends the connection: colors() opens the next and tells it everything.
    this.sent = this.sent.then(() => socket.write(data)).catch(() => { if (this.socket === socket) socket.close(); });
  }

  // Tells tokenize.mjs of a file, or of a side of a diff, as it is now.
  tell(view) {
    // A diff's empty side has no line to color, where an empty file has one.
    if (!view.lines.length) { view.held = false; return; }
    const n = ++this.asked;
    view.sync = { opened: n, later: [], tries: (view.sync?.tries ?? -1) + 1 };
    this.send({ op: "open", doc: view.id, n, name: view.name, text: view.lines.map((line) => line.raw).join("\n") });
  }

  // Tells it of edits (edit.js's splices), which it answers with the lines' new colors.
  recolor(view, splices) {
    if (!this.socket || !view.sync) return;
    splices.forEach((splice, i) => {
      const n = ++this.asked, last = i === splices.length - 1;
      view.sync.later.push({ n, from: splice.from, drop: splice.drop, add: splice.texts.length });
      this.send({ op: "edit", doc: view.id, n, from: splice.from, drop: splice.drop, lines: splice.texts, ...(last ? { count: view.lines.length } : {}) });
    });
  }

  // Colors from tokenize.mjs, for the lines as they were at message `n`: edits made since
  // have moved them, and the ones an edit replaced are left for that edit's own answer.
  answer(m) {
    const view = this.colored(m.doc);
    if (!view?.sync || m.n < view.sync.opened) return;
    const again = () => { if (view.sync.tries < RESYNCS) this.tell(view); else view.held = false; };
    if (m.lost) return again();
    if (m.problem || !Array.isArray(m.lines)) { view.held = false; return; }
    const later = (view.sync.later = view.sync.later.filter((edit) => edit.n > m.n));
    if (m.all) {
      view.doc = { colors: m.colors ?? [], ui: m.ui ?? {} };
      view.lang = langOf(m.config);
    }
    for (let i = 0; i < m.lines.length; i++) {
      const at = shifted(m.first + i, later);
      if (at === null) continue;
      const line = lineOf(m.lines[i], view.tabSize);
      if (view.lines[at]?.raw !== line.raw) return again(); // out of step: start over
      view.lines[at] = line;
    }
    view.sync.tries = 0;
    if (m.n === view.sync.opened) view.painted = Math.max(view.painted, m.first + m.lines.length);
    if (view.painted >= Math.min(view.lines.length, view.head.line + AHEAD)) view.held = false;
  }

  // The sizes a file's editor is drawn with, and its lines cut into rows to fit them.
  lay(view) {
    const { size, height, cell } = this.font(), zoom = settings().zoom ?? 1;
    const gutter = Math.ceil((Math.max(2, String(view.lines.length).length) + 3) * cell), wide = this.wide.get(view.bound);
    const cols = wide ? Math.floor((wide - gutter - 16) / cell) : COLS_UNMEASURED;
    if (view.laid?.cols !== cols) view.laid = { cols, ...layout(view.lines, cols) };
    view.metrics = { height, gutter, cell, zoom, cols };
    return view.metrics;
  }

  // The font code is drawn in: "editor.fontFamily", "editor.fontSize" and "editor.lineHeight"
  // as shared "ide.settings" carries them, VS Code's own until it does. `cell` is the width
  // of one character: measured once a ruler is drawn, a guess before.
  font() {
    const found = shared("ide.settings"), set = found?.key === this.key ? found : FONT;
    const size = set.fontSize ?? FONT.fontSize;
    return { family: set.fontFamily ?? FONT.fontFamily, size, height: set.lineHeight ?? FONT.lineHeight, cell: this.cell ?? size * 0.6 };
  }

  // Scrolls so the cursor shows, by as little as it takes (which is what the list's "top"
  // does). A row the list has not been drawn with yet waits for the next render.
  seek(view) {
    const m = this.lay(view), row = rowOf(view.laid, view.lines, view.head);
    const top = row * m.height, seen = Math.abs(view.scroll.offset().y), tall = view.scroll.viewport_size().height;
    if (tall > 0 && top >= seen && top + m.height <= seen + tall) return;
    if (row < view.drawn) view.scroll.scroll_to_item(row, "top");
    else view.goto = "near";
  }

  // Runs one of the editor's commands (edit.js's, by name). False when it isn't one.
  perform(view, name, cx, text) {
    let arg = text;
    if (name === "collapse") { view.anchor = view.head; return true; }
    if (name === "paste") arg = cx.read_from_clipboard();
    if (name.endsWith("page-up") || name.endsWith("page-down")) arg = Math.floor(view.scroll.viewport_size().height / (view.metrics?.height ?? 20)) - 1;
    this.lay(view); // up and down go by the rows as they are drawn
    const out = act(view, name, arg);
    if (!out) return false;
    if (out.clip !== null) cx.write_to_clipboard(out.clip);
    if (out.splices.length) {
      view.guides = guidesOf(view.lines, view.tabSize);
      view.laid = null;
      view.dirty = stateOf(view) !== view.saved;
      if (view.dirty) { view.editedAt = Date.now(); view.failed = null; keep(view.key, view.bound, view.tab.id); }
      // The file's other views keep their cursors on the text they were on.
      for (const pane of view.panes.values()) Object.assign(pane, { anchor: carried(pane.anchor, out.splices, view.lines), head: carried(pane.head, out.splices, view.lines), x: null, laid: null });
      this.recolor(view, out.splices);
    }
    this.seek(view);
    return true;
  }

  // The position under the mouse in a file's editor, or null before its first frame.
  under(view, e) {
    const m = view.metrics, at = e.local_position;
    if (!m || !at || !view.laid) return null;
    const y = at.y / m.zoom + Math.abs(view.scroll.offset().y), x = (at.x / m.zoom - m.gutter) / m.cell;
    return hit(view.laid, view.lines, Math.floor(y / m.height), x);
  }

  // A click puts the cursor, a second one takes the word, a third the line; shift extends.
  press(gid, view, e, cx) {
    this.handle.focus();
    this.bind(view, gid);
    const pos = this.under(view, e);
    // A press on the scrollbar, which lies over the right edge, is the scrollbar's.
    if (!pos || e.local_position.x / view.metrics.zoom > (this.wide.get(gid) ?? 0) - SCROLLBAR) return;
    seal(view);
    view.closers = []; view.x = null;
    if (e.click_count === 2) [view.anchor, view.head] = wordAt(view.lines, pos);
    else if (e.click_count > 2) {
      view.anchor = { line: pos.line, col: 0 };
      view.head = pos.line < view.lines.length - 1 ? { line: pos.line + 1, col: 0 } : { line: pos.line, col: view.lines[pos.line].raw.length };
    } else {
      view.head = pos;
      if (!e.modifiers.shift) view.anchor = pos;
      this.drag = { view, group: gid };
    }
    cx.notify();
  }

  // The window's mouse moves, while the button that started a selection is still down.
  pull(gid, view, e, cx) {
    if (this.drag?.view !== view || this.drag.group !== gid) return;
    if (e.pressed_button !== "left") { this.drag = null; return; }
    this.bind(view, gid);
    const pos = this.under(view, e);
    if (!pos || same(pos, view.head)) return;
    view.head = pos;
    this.seek(view);
    cx.notify();
  }

  // "files.autoSave" for a view's workspace; off while its settings aren't the ones published.
  auto(view) {
    const found = shared("ide.settings");
    return found?.key === view.key ? found : { autoSave: "off", autoSaveDelay: 1000 };
  }

  autoSave(view, cx) {
    if (!view.dirty || view.saving || view.conflict || view.failed || view.asking) return;
    const { autoSave, autoSaveDelay } = this.auto(view);
    const here = this.handle.is_focused() && view.key === this.key && view.tab.id === readOpen(this.key).active;
    const due = autoSave === "afterDelay" ? Date.now() - view.editedAt >= autoSaveDelay
      : autoSave === "onFocusChange" ? !here
      : autoSave === "onWindowChange" ? window()?.active === false
      : false;
    if (due) this.save(view, cx, false);
  }

  // `overwrite`: the disk version of a conflict is replaced with the editor's.
  save(view, cx, overwrite) {
    if (view.kind !== "code" || view.lock || view.saving || !view.dirty) return;
    if (view.conflict && !overwrite) return;
    seal(view);
    const text = view.lines.map((line) => line.raw).join(view.eol), state = stateOf(view), expected = view.conflict ? view.conflict.disk : view.disk;
    const path = view.name;
    view.saving = true; view.failed = null;
    cx.spawn(async (cx) => {
      try {
        await write(path, text, expected, view.ws.on);
        view.disk = text; view.conflict = null; view.saved = state;
        view.dirty = stateOf(view) !== state; // typed on while it was written
        if (view.leaving && !view.dirty && view.key === this.key) this.close(view.leaving.group, view.tab.id, view.leaving.refocus, cx);
      } catch (e) {
        view.leaving = null;
        // Most refusals mean the file moved on: look, and ask which version to keep.
        const now = await readTextFile(path, { on: view.ws.on }).catch(() => expected);
        if (now !== expected) view.conflict = { disk: now };
        else view.failed = String(e?.message ?? e);
      } finally {
        view.saving = false;
        cx.notify();
      }
    });
  }

  // Drops the edits for what is on disk now.
  useDisk(view, cx) {
    const k = view.id, disk = view.conflict?.disk;
    view.asking = false; view.leaving = null;
    if (disk === null) { view.dirty = false; this.drop(k); this.problems.set(k, GONE); }
    else if (disk !== undefined) this.refill(view, disk);
    cx.notify();
  }

  // Finishes a pending reveal once its file is in a view: the cursor, then the keyboard.
  land() {
    const view = this.jump && this.view(this.jump.id);
    if (view?.kind !== "code") return;
    const { group, line, column, focus } = this.jump;
    this.jump = null;
    this.bind(view, group);
    if (line !== null) {
      view.anchor = view.head = clamp({ line: line - 1, col: column - 1 }, view.lines);
      view.x = null; view.goto = "center";
      seal(view);
    }
    if (focus) this.handle.focus();
  }

  reveal({ path, line = null, column = 1, keep: stays = true, focus = true, side = false }) {
    const tab = { id: path, kind: "file", path };
    let state = readGroups(this.key);
    if (side && state.groups[state.at].tabs.length) {
      // The group to the right of the one with the keyboard, made when there is none. An
      // empty group has no side to open to: the file opens in it.
      const next = beside(state.tree, state.at, "right");
      state = next ? { ...state, at: next } : divide(state, state.at, "right", tab);
    }
    state = { ...state, groups: { ...state.groups, [state.at]: withTab(state.groups[state.at], tab, stays) } };
    this.jump = { id: path, group: state.at, line, column, focus };
    writeGroups(this.key, state);
    this.land();
  }

  // Gives a group the keyboard, which makes its tabs the ones in shared "ide.open".
  go(gid) {
    const state = readGroups(this.key);
    if (state.at !== gid && state.groups[gid]) writeGroups(this.key, { ...state, at: gid });
    this.handle.focus();
  }

  show(gid, id) {
    const state = readGroups(this.key), group = state.groups[gid];
    if (group) writeGroups(this.key, { ...state, at: gid, groups: { ...state.groups, [gid]: { ...group, active: id } } });
    this.handle.focus();
  }

  // `refocus`: the keyboard was here, so it stays for the next tab, or leaves with the last one.
  close(gid, id, refocus, cx) {
    const state = readGroups(this.key), group = state.groups[gid], view = this.view(id);
    if (!group?.tabs.some((tab) => tab.id === id)) return;
    // A file that stays open in another group takes its edits there.
    const elsewhere = Object.entries(state.groups).some(([other, had]) => other !== gid && had.tabs.some((tab) => tab.id === id));
    if (view?.dirty && !elsewhere) {
      // With autosave the edits are written on the way out; without it, or when the save
      // already needs an answer, the tab shows and asks.
      if (this.auto(view).autoSave !== "off" && !view.conflict && !view.failed) {
        view.leaving = { refocus, group: gid };
        this.save(view, cx, false);
      } else {
        view.asking = !view.conflict;
        view.leaving = null;
        writeGroups(this.key, { ...state, groups: { ...state.groups, [gid]: { ...group, active: id } } });
      }
      return;
    }
    const next = shut(state, gid, id);
    if (!elsewhere) this.drop(viewKey(this.key, id));
    writeGroups(this.key, next);
    if (!refocus) return;
    if (next.groups[next.at].tabs.length) this.handle.focus();
    else run("pane.go", { direction: "left" });
  }

  command(name, cx) {
    if (!this.key) return;
    const state = readGroups(this.key), gid = state.at, open = state.groups[gid], at = open.tabs.findIndex((tab) => tab.id === open.active);
    const view = open.active ? this.view(open.active) : null, colon = name.indexOf(":"), side = SIDES.find((s) => name.endsWith(`-${s}`));
    if (view) this.bind(view, gid);
    if (name === "focus") this.handle.focus();
    else if (name === "save" && view) this.save(view, cx, false);
    else if (name === "close" && open.active) this.close(gid, open.active, this.handle.is_focused(), cx);
    else if ((name === "next" || name === "prev") && open.tabs.length > 1) this.show(gid, open.tabs[(at + (name === "next" ? 1 : open.tabs.length - 1)) % open.tabs.length].id);
    else if (name === `split-${side}`) {
      if (at >= 0) writeGroups(this.key, divide(state, gid, side, open.tabs[at]));
      this.handle.focus();
    } else if (name === `group-${side}`) {
      const to = beside(state.tree, gid, side);
      if (to) this.go(to);
    } else if (view?.kind === "code" && colon > 0) this.perform(view, name.slice(0, colon), cx, name.slice(colon + 1));
    else if (view?.kind === "code") this.perform(view, name, cx);
  }

  // A key, while the editor has the keyboard: one of KEYS, or a character to type.
  typed(e, cx) {
    const state = this.key ? readGroups(this.key) : null, active = state?.groups[state.at].active;
    const view = active ? this.view(active) : null, m = e.modifiers;
    if (view?.kind !== "code" || view.held) return;
    this.bind(view, state.at);
    const chord = `${m.control ? "ctrl-" : ""}${m.alt ? "alt-" : ""}${m.platform ? "cmd-" : ""}${m.shift ? "shift-" : ""}${e.key}`;
    const types = !m.control && !m.platform && e.key_char !== undefined && e.key_char >= " ";
    const name = KEYS[chord] ?? (types ? "insert" : null);
    if (!name) return;
    this.perform(view, name, cx, name === "insert" ? e.key_char : undefined);
    cx.stop_propagation();
    cx.notify();
  }

  // `here`: its group has the keyboard, or had it last. `drag`: while something is dragged,
  // { slot }: the place among the group's tabs it would land at (null: not among them).
  tab(gid, tab, index, open, here, drag, t) {
    const on = tab.id === open.active, name = base(tab.path), view = this.view(tab.id), dirty = Boolean(view?.dirty);
    // Cursor's names for what a diff tab shows: a deleted file is read as a file.
    const what = tab.kind !== "diff" ? null : view?.kind === "code" ? "(Deleted)" : "(Working Tree)";
    // A line where the dragged tab would go: before this one, or after it as the last.
    const edge = !drag || drag.slot === null ? null : drag.slot === index ? "left" : index === open.tabs.length - 1 && drag.slot > index ? "right" : null;
    const twin = open.tabs.some((other) => other.id !== tab.id && other.kind === tab.kind && base(other.path) === name);
    const stop = (_e, cx) => cx.stop_propagation();
    return h_flex().id(`tab-${gid}-${tab.id}`).relative().h_full().pl(10).pr(6).gap(6).flex_none().items_center().cursor_pointer()
      .border_r(1).border_color(t.border).bg(on ? t.background : t.chrome).text_color(on && here ? t.foreground : t.muted)
      .hover((s) => s.text_color(t.foreground))
      .on_mouse_down("middle", (_e, cx) => { cx.stop_propagation(); this.close(gid, tab.id, false, cx); })
      // A press that moves on is a drag of the tab: over() takes it from there.
      .on_mouse_down("left", (e) => { this.lift = { group: gid, tab, x: e.position.x, y: e.position.y, moved: false }; })
      .on_click((e) => {
        if (e.click_count > 1) keep(this.key, gid, tab.id);
        this.show(gid, tab.id);
      })
      .when(Boolean(drag), (el) => el.on_window_mouse_move((e, cx) => this.across(gid, index, e, cx)))
      .when(on && here, (el) => el.child(div().absolute().top(0).left(0).right(0).h(1).bg(t.accent)))
      .when(edge === "left", (el) => el.child(div().absolute().top(0).bottom(0).left(0).w(2).bg(t.accent)))
      .when(edge === "right", (el) => el.child(div().absolute().top(0).bottom(0).right(0).w(2).bg(t.accent)))
      .child(FileIcon(tab.path, { size: 15 }))
      .child(div().max_w(260).truncate().when(Boolean(tab.preview), (el) => el.italic()).child(what ? `${name} ${what}` : name))
      // Two open files with one name: say which folder each is in.
      .when(twin, (el) => el.child(div().max_w(160).truncate().text_size(12).text_color(t.dim).child(tab.path.split("/").slice(-2, -1)[0] ?? "/")))
      .child(div().id(`close-${tab.id}`).size(18).flex_none().flex().items_center().justify_center().rounded(4).text_color(t.dim)
        .hover((s) => s.bg(t.hover).text_color(t.foreground))
        .on_mouse_down("left", stop)
        .on_click((_e, cx) => { cx.stop_propagation(); this.close(gid, tab.id, false, cx); cx.notify(); })
        // Unsaved edits show as a dot where the close button is.
        .child(dirty ? div().size(8).rounded(4).bg(t.foreground) : svg("mods/pane/close.svg").size(11)));
  }

  crumbs(tab, t) {
    const parts = tab.kind === "diff" ? ["Changes", base(tab.repo), ...tab.path.split("/")] : tab.path.split("/");
    const last = parts.length - 1;
    return h_flex().h(22).flex_none().min_w(0).px(12).gap(4).items_center().overflow_hidden().text_color(t.dim)
      .children(parts.flatMap((part, i) => [
        ...(i ? [svg("mods/workspace-chrome/chevron-right.svg").size(10).flex_none()] : []),
        ...(i === last ? [FileIcon(tab.path, { size: 14 })] : []),
        i === last ? div().min_w(0).truncate().text_color(t.muted).child(part) : div().flex_none().child(part),
      ]));
  }

  // The one line under the path that says why a file can't be edited or saved, and asks.
  notice(gid, view, t) {
    const button = (id, label, act) => div().id(`notice-${gid}-${id}`).flex_none().px(8).h(20).flex().items_center().rounded(4).cursor_pointer()
      .bg(t.raised).text_color(t.foreground).hover((s) => s.bg(t.hover))
      .on_click((_e, cx) => { act(cx); cx.notify(); })
      .child(label);
    const bar = (color, text, buttons) => h_flex().flex_none().min_h(30).px(12).gap(8).items_center().bg(t.chrome).border_b(1).border_color(t.border)
      .child(div().flex_1().min_w(0).truncate().text_color(color).child(text))
      .children(buttons);
    if (view.asking) {
      return bar(t.foreground, `Save the changes to ${base(view.tab.path)} before closing?`, [
        button("save", "Save", (cx) => { view.asking = false; view.leaving = { refocus: true, group: gid }; this.save(view, cx, false); }),
        button("discard", "Don't save", (cx) => { view.asking = false; view.dirty = false; this.close(gid, view.tab.id, true, cx); }),
        button("cancel", "Cancel", () => { view.asking = false; }),
      ]);
    }
    if (view.conflict) {
      const deleted = view.conflict.disk === null;
      return bar(t.ansi3, deleted ? "This file was deleted on disk while you were editing it." : "This file changed on disk while you were editing it.", [
        button("theirs", deleted ? "Discard my edits" : "Use the disk version", (cx) => this.useDisk(view, cx)),
        button("mine", deleted ? "Save it back" : "Overwrite with mine", (cx) => this.save(view, cx, true)),
      ]);
    }
    if (view.failed) return bar(t.ansi1, `Not saved: ${view.failed}`, [button("retry", "Try again", (cx) => this.save(view, cx, false))]);
    if (view.lock) return bar(t.dim, view.lock, []);
    return null;
  }

  // The sizes a diff is drawn with, and both sides' lines cut into the rows that fit a half.
  layDiff(view) {
    const { height, cell } = this.font(), zoom = settings().zoom ?? 1, { before, after } = view.sides;
    const gutter = Math.ceil((Math.max(2, String(Math.max(before.lines.length, after.lines.length)).length) + 3) * cell), wide = this.wide.get(view.bound);
    const cols = wide ? Math.floor((wide / 2 - gutter - 16) / cell) : COLS_UNMEASURED / 2;
    if (view.laid?.cols !== cols) view.laid = { cols, rows: rowsOf(view.pairs, layout(before.lines, cols), layout(after.lines, cols)) };
    view.metrics = { height, gutter, cell, zoom, cols };
    return view.metrics;
  }

  // A diff: the file as it was on the left and as it is on the right, drawn as a file's
  // editor draws its rows. One row here holds a row of each side (rowsOf), so the two scroll
  // as one. A changed line is tinted, more where it changed (marks), and has a sign after
  // its number; the tints are the theme's ("diffEditor" colors), else Herdr's red and green.
  // It opens on its first change. What is drawn is this group's view of it (bind).
  diff(gid, tab, view, t, cx) {
    const bound = this.bind(view, gid, true);
    this.stock(cx);
    if (!bound) return div().flex_1().min_h(0);
    const { height, gutter, cell, zoom } = this.layDiff(view), { rows } = view.laid, { sides, marks } = view, { family, size } = this.font();
    const ui = { ...sides.before.doc.ui, ...sides.after.doc.ui };
    view.drawn = rows.length;
    // The rows are cut for the group's width: until that is known, the place would be another.
    if (view.goto && this.wide.has(gid)) {
      view.goto = null;
      // The list takes a scroll request between frames, not inside this one.
      cx.spawn(async (cx) => {
        if (view.gone || this.shown.get(gid) !== tab.id) return;
        this.bind(view, gid);
        if (!view.laid) return;
        const first = view.laid.rows.findIndex((row) => HALVES.some((half) => row[half] && view.marks[half][row[half].line]));
        if (first > 0) view.scroll.scroll_to_item(first, "center");
        cx.notify();
      });
    }
    const tintOf = (kind, color, sign) => {
      const line = ui[`${kind}Line`] ?? ui[`${kind}Text`] ?? `${color}20`;
      return { line, text: ui[`${kind}Text`] ?? line, edge: ui[`${kind}Border`] ?? null, gutter: ui[`${kind}Gutter`] ?? line, sign };
    };
    const tints = { before: tintOf("removed", t.ansi1, "-"), after: tintOf("inserted", t.ansi2, "+") };
    const pieceOf = { before: drawn(sides.before.doc.colors, t), after: drawn(sides.after.doc.colors, t) };
    const half = (name, r) => {
      const el = div().flex().flex_basis(0).flex_grow(1).min_w(0).h_full().overflow_hidden();
      if (!r) return el; // the other side's row faces nothing here
      const side = sides[name], tint = tints[name], line = side.lines[r.line], found = marks[name][r.line];
      let text = div().flex().flex_1().min_w(0).h_full().relative().when(Boolean(found), (el) => el.bg(tint.line));
      for (const [from, to] of found ?? []) {
        const a = Math.max(r.start, colOf(line, from)), z = Math.min(r.end, colOf(line, to));
        if (z > a) text = text.child(div().absolute().top(0).bottom(0).left((a - r.start + r.pad) * cell).w((z - a) * cell).bg(tint.text).when(Boolean(tint.edge), (el) => el.border_1().border_color(tint.edge)));
      }
      if (r.pad > 0) text = text.child(div().w(r.pad * cell).flex_none());
      text = text.children(pieces(line, r).map(pieceOf[name]));
      // A wrapped row keeps the guides its indentation reaches.
      const bars = r.start ? Math.min(side.guides[r.line], Math.ceil(r.pad / side.tabSize)) : side.guides[r.line];
      for (let level = 0; level < bars; level++) text = text.child(div().absolute().top(0).bottom(0).left(level * side.tabSize * cell).w(1).bg(ui.guide ?? t.border));
      return el
        .child(div().w(gutter).flex_none().h_full().flex().items_center().justify_end().pr(cell).text_color(ui.lineNumber ?? t.dim)
          .when(Boolean(found), (el) => el.bg(tint.gutter))
          .child(r.start ? "" : String(r.line + 1))
          .child(div().w(cell).flex_none().child(found && !r.start ? tint.sign : "")))
        .child(text);
    };
    const row = (r) => div().flex().w_full().h(height).flex_none().child(half("before", r.before)).child(half("after", r.after));
    const list = `ide-diff-${gid}-${tab.id}`;
    return div().id(`${list}-area`).flex_1().min_h(0).relative().font_family(family).text_size(size)
      .on_size_change(this.sized(gid, zoom))
      .child(v_virtual_list(list, rows.length, height, (i) => String(i), (range) => rows.slice(range.start, range.end).map(row)).track_scroll(view.scroll).size_full())
      .child(div().absolute().top(0).bottom(0).left("50%").w(1).bg(t.border))
      .child(Scrollbar.vertical(list).viewport_from_layout().absolute().inset_0())
      .child(this.ruler(gid, zoom));
  }

  // Keeps a group's width, which its rows are cut to fit, as its file or diff is resized.
  sized(gid, zoom) {
    return (box, cx) => { if (Math.abs(box.width / zoom - (this.wide.get(gid) ?? 0)) >= 1) { this.wide.set(gid, box.width / zoom); cx.notify(); } };
  }

  // Measures the width of one character of the font it is drawn in, unseen.
  ruler(gid, zoom) {
    return div().id(`ide-code-ruler-${gid}`).absolute().top(0).left(0).invisible().whitespace_nowrap().child("0".repeat(RULER))
      .on_size_change((box, cx) => { const wide = box.width / zoom / RULER; if (wide > 0 && Math.abs(wide - (this.cell ?? 0)) > 0.01) { this.cell = wide; cx.notify(); } });
  }

  // A file's editor: rows of colored text, one element per run of one color, with line
  // numbers, indent guides, the selection and the cursor. Everything is placed by the width
  // of one character, which a hidden ruler measures.
  // `here`: its group has the keyboard when the editor does. What is drawn is this group's
  // view of the file (bind), read now: the rows are made later, when another group's may be bound.
  code(gid, tab, view, here, t, cx) {
    const bound = this.bind(view, gid, true);
    this.stock(cx);
    if (!bound) return div().flex_1().min_h(0);
    const { height, gutter, cell, zoom } = this.lay(view), { lines, guides, tabSize } = view, { colors, ui } = view.doc, { rows } = view.laid;
    const { family, size } = this.font(), headLine = view.head.line;
    view.drawn = rows.length;
    if (view.goto) {
      const how = view.goto;
      view.goto = null;
      // The list takes a scroll request between frames, not inside this one.
      cx.spawn(async (cx) => {
        if (view.gone || this.shown.get(gid) !== tab.id) return;
        this.bind(view, gid);
        if (!view.laid) return;
        view.scroll.scroll_to_item(rowOf(view.laid, view.lines, view.head), how === "center" ? "center" : "top");
        cx.notify();
      });
    }
    const [from, to] = ordered(view.anchor, view.head), selecting = !same(from, to), focused = here && this.handle.is_focused();
    const cursor = rowOf(view.laid, lines, view.head), caret = colOf(lines[view.head.line], view.head.col);
    const fromCol = colOf(lines[from.line], from.col), toCol = colOf(lines[to.line], to.col);
    const left = (r, col) => gutter + (col - r.start + r.pad) * cell;
    const piece = drawn(colors, t);
    const row = (r, at) => {
      const line = lines[r.line], current = r.line === headLine;
      let el = h_flex().w_full().h(height).flex_none().relative();
      if (current && !selecting && ui.lineHighlight) el = el.bg(ui.lineHighlight);
      if (selecting && r.line >= from.line && r.line <= to.line) {
        // A selected line end shows as one more cell.
        const a = Math.max(r.start, r.line === from.line ? fromCol : 0), z = r.line === to.line ? Math.min(r.end, toCol) : r.end + (r.end === line.shown.length ? 1 : 0);
        if (z > a) el = el.child(div().absolute().top(0).bottom(0).left(left(r, a)).w((z - a) * cell).bg(ui.selection ?? t.selection));
      }
      el = el.child(div().w(gutter).flex_none().h_full().flex().items_center().justify_end().pr(Math.round(cell * 1.5))
        .text_color(current ? ui.lineNumberActive ?? t.foreground : ui.lineNumber ?? t.dim).child(r.start ? "" : String(r.line + 1)));
      if (r.pad > 0) el = el.child(div().w(r.pad * cell).flex_none());
      el = el.children(pieces(line, r).map(piece));
      // A wrapped row keeps the guides its indentation reaches.
      const bars = r.start ? Math.min(guides[r.line], Math.ceil(r.pad / tabSize)) : guides[r.line];
      for (let level = 0; level < bars; level++) el = el.child(div().absolute().top(0).bottom(0).left(gutter + level * tabSize * cell).w(1).bg(ui.guide ?? t.border));
      if (focused && at === cursor) el = el.child(div().absolute().top(2).bottom(2).left(left(r, caret)).w(2).bg(ui.cursor ?? t.foreground));
      return el;
    };
    const list = `ide-code-${gid}-${tab.id}`;
    return div().id(`${list}-area`).flex_1().min_h(0).relative().cursor_text().font_family(family).text_size(size)
      .on_size_change(this.sized(gid, zoom))
      .on_mouse_down("left", (e, cx) => this.press(gid, view, e, cx))
      .on_window_mouse_move((e, cx) => this.pull(gid, view, e, cx))
      .on_mouse_up("left", () => { this.drag = null; })
      .child(v_virtual_list(list, rows.length, height, (i) => String(i), (range) => rows.slice(range.start, range.end).map((r, n) => row(r, range.start + n))).track_scroll(view.scroll).size_full())
      .child(Scrollbar.vertical(list).viewport_from_layout().absolute().inset_0())
      .child(this.ruler(gid, zoom));
  }

  welcome(t, ws) {
    const hint = ([label, action]) => {
      const key = caps(action);
      return key && h_flex().w(280).h(26).items_center().justify_between().text_color(t.dim)
        .child(label)
        .child(h_flex().gap(4).children(key.map((cap) => div().min_w(20).h(20).px(5).flex().items_center().justify_center().rounded(4).bg(t.raised).text_size(11).text_color(t.muted).child(cap))));
    };
    return v_flex().flex_1().min_h(0).gap(18).items_center().justify_center().text_size(13)
      .child(svg("mods/workspace-chrome/file-text.svg").size(64).text_color(t.selected))
      .child(div().text_color(t.muted).child(ws ? "Open a file from the explorer" : "No folder yet"))
      .child(v_flex().children(HINTS.map(hint).filter(Boolean)));
  }

  render(cx) {
    const t = theme();
    const ws = shared("ide.workspace") ?? null, key = ws ? workspaceKey(ws) : null;
    if (key !== this.key) this.enter(ws, key, cx);
    // tokenize.mjs takes a moment to start: have it up before the first file is opened.
    if (ws && !this.warmed) { this.warmed = true; this.usedAt = Date.now(); this.colors(cx); }
    const state = key ? readGroups(key) : restore(null, { tabs: [], active: null }), groups = Object.entries(state.groups);
    const holding = (id) => groups.filter(([, group]) => group.tabs.some((tab) => tab.id === id)).map(([gid]) => gid);
    // A view whose tab is gone, or whose workspace isn't shown, goes unless it has unsaved edits.
    for (const [k, view] of this.views) {
      const where = view.key === key ? holding(view.tab.id) : [];
      if (!where.length && !view.dirty && !view.saving) this.drop(k);
      else if (view.key === key) this.prune(view, where);
    }
    for (const k of this.problems.keys()) if (!groups.some(([, group]) => group.tabs.some((tab) => viewKey(key, tab.id) === k))) this.problems.delete(k);

    const reveal = shared("ide.reveal");
    if (key && reveal?.key === key && reveal.at !== this.revealed && Date.now() - reveal.at < REVEAL_FRESH_MS) {
      this.revealed = reveal.at;
      // Shared state re-renders every mod: set it from a task, not from inside this render.
      cx.spawn(async (cx) => {
        await cx.sleep(1); // out of this render: a task runs inside the call that spawned it until it first waits
        if (this.key === key) this.reveal(reveal);
        cx.notify();
      });
    }

    // Showing a tab rereads it: it may have changed while another one was shown.
    for (const [gid, group] of groups) {
      if (group.active === (this.shown.get(gid) ?? null)) continue;
      this.shown.set(gid, group.active);
      const tab = group.tabs.find((had) => had.id === group.active);
      if (tab) this.load(tab, cx);
    }
    for (const gid of this.shown.keys()) if (!state.groups[gid]) { this.shown.delete(gid); this.wide.delete(gid); }
    return v_flex().id("ide-editor").size_full().min_h(0).bg(t.background).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .border_1().border_color(t.background).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle)
      .on_key_down((e, cx) => this.typed(e, cx))
      .on_window_mouse_move((e, cx) => this.slide(e, cx))
      .on_window_mouse_up("left", (_e, cx) => this.release(cx))
      .child(this.area(state.tree, [], state, ws, t, cx));
  }

  // A layout (groups.js) drawn: a group, or its parts side by side or stacked, with a
  // border to drag between each two.
  area(tree, path, state, ws, t, cx) {
    if (tree.group !== undefined) return this.group(tree.group, state, ws, t, cx);
    const row = tree.dir === "row", k = path.join("."), sizes = this.sash?.key === k ? this.sash.sizes : tree.sizes;
    const border = (index) => {
      const grip = div().id(`sash-${k}-${index}`).absolute()
        .on_mouse_down("left", (e, cx) => {
          cx.stop_propagation();
          this.sash = { key: k, path, index, row, from: row ? e.position.x : e.position.y, start: tree.sizes, sizes: tree.sizes };
        });
      // The grip is wider than the line, on the side drawn before it.
      return div().flex_none().relative().bg(t.border).when(row, (el) => el.w(1)).when(!row, (el) => el.h(1))
        .child(row ? grip.top(0).bottom(0).left(-4).w(5).cursor_col_resize() : grip.left(0).right(0).top(-4).h(5).cursor_row_resize());
    };
    return div().id(`split-${k}`).flex().when(row, (el) => el.flex_row()).when(!row, (el) => el.flex_col()).flex_1().min_w(0).min_h(0)
      .on_size_change((box) => { this.spans.set(k, row ? box.width : box.height); })
      .children(tree.parts.flatMap((part, i) => [
        ...(i ? [border(i - 1)] : []),
        div().flex().flex_col().flex_basis(0).flex_grow(sizes[i]).min_w(0).min_h(0).overflow_hidden().child(this.area(part, [...path, i], state, ws, t, cx)),
      ]));
  }

  // One group: its tabs, the path of the one shown, and that tab's file or diff.
  group(gid, state, ws, t, cx) {
    const open = state.groups[gid], here = gid === state.at, tab = open.tabs.find((had) => had.id === open.active) ?? null;
    const top = tab ? TABS : 0, target = this.target?.group === gid ? this.target : null;
    // Among the tabs a line shows where a dragged tab or file would land (tab()); under them
    // a mark does: the whole group, or the half a new one takes.
    const where = target && target.where !== "tab" ? target.where : null;
    const drag = this.dragged() ? { slot: target?.where === "tab" ? target.index : null } : null;
    const el = v_flex().id(`group-${gid}`).flex_1().min_w(0).min_h(0).relative()
      .on_mouse_down("left", (_e, cx) => { this.go(gid); cx.notify(); })
      .on_window_mouse_move((e, cx) => this.over(gid, top, open.tabs.length, e, cx));
    const mark = () => {
      const half = div().absolute().bg(`${t.accent}33`);
      return where === "left" ? half.top(top).bottom(0).left(0).w("50%") : where === "right" ? half.top(top).bottom(0).right(0).w("50%")
        : where === "up" ? half.top(top).left(0).right(0).h("50%") : where === "down" ? half.bottom(0).left(0).right(0).h("50%")
        : half.inset_0();
    };
    if (!tab) return el.child(this.welcome(t, ws)).when(Boolean(where), (el) => el.child(mark()));
    const view = this.view(tab.id), problem = this.problems.get(viewKey(this.key, tab.id));
    const notice = view?.kind === "code" ? this.notice(gid, view, t) : null;
    return el
      .child(h_flex().id(`ide-editor-tabs-${gid}`).h(TABS).flex_none().min_w(0).bg(t.chrome).border_b(1).border_color(t.border).overflow_x_scroll()
        .children(open.tabs.map((had, index) => this.tab(gid, had, index, open, here, drag, t))))
      .child(this.crumbs(tab, t))
      .when(Boolean(notice), (el) => el.child(notice))
      .child(view?.kind === "code" ? (view.held ? div().flex_1().min_h(0) : this.code(gid, tab, view, here, t, cx))
        : view?.kind === "diff" ? (HALVES.some((half) => view.sides[half].held) ? div().flex_1().min_h(0) : this.diff(gid, tab, view, t, cx))
        : div().flex_1().min_h(0).p(12).text_color(problem ? t.ansi1 : t.dim).child(problem ?? (ws.on ? "Loading…" : "")))
      .when(Boolean(where), (el) => el.child(mark()));
  }

  // What is being dragged: a tab of this editor, or a file out of ide-explorer. Null: nothing.
  dragged() {
    if (this.lift?.moved) return { tab: this.lift.tab, from: this.lift.group };
    const drag = shared("ide.drag");
    if (!drag?.path || drag.key !== this.key || Date.now() - drag.at > DRAG_FRESH_MS) return null;
    return { tab: { id: drag.path, kind: "file", path: drag.path }, from: null };
  }

  // The window's mouse moves, as a group sees them: with something dragged over it, where
  // that would land. `top`: the height of the group's tab bar; `count`: its tabs.
  over(gid, top, count, e, cx) {
    if (e.pressed_button !== "left") {
      // A drag that ended where no release was seen.
      if (this.lift || this.target) { this.lift = null; this.target = null; cx.notify(); }
      return;
    }
    const lift = this.lift;
    if (lift && !lift.moved && Math.hypot(e.position.x - lift.x, e.position.y - lift.y) > DRAG_PX) {
      lift.moved = true;
      cx.notify(); // the tabs start watching the pointer (across)
    }
    const what = this.dragged(), at = e.local_position, box = e.bounds, had = this.target;
    if (!what || !at || !box) return;
    if (at.x < 0 || at.y < 0 || at.x >= box.width || at.y >= box.height) {
      if (had?.group === gid) { this.target = null; cx.notify(); }
      return;
    }
    const bar = top * (settings().zoom ?? 1), { x, y } = e.position;
    // Over the tab bar it lands after the last tab, unless a tab under the pointer says
    // where among them: across() hears of the same move, before this or after.
    if (at.y < bar && had?.group === gid && had.where === "tab" && had.x === x && had.y === y) return;
    const next = at.y < bar ? { group: gid, where: "tab", index: count, what, x, y }
      : { group: gid, where: zone(at.x / box.width, (at.y - bar) / (box.height - bar)), what };
    this.target = next;
    if (had?.group !== gid || had.where !== next.where || had.index !== next.index || had.what.tab.id !== what.tab.id) cx.notify();
  }

  // The same moves, as a tab sees them while something is dragged: over its left half the
  // drop goes before it, over its right half after.
  across(gid, index, e, cx) {
    const what = e.pressed_button === "left" ? this.dragged() : null, at = e.local_position, box = e.bounds, had = this.target;
    if (!what || !at || !box || at.x < 0 || at.y < 0 || at.x >= box.width || at.y >= box.height) return;
    const slot = at.x < box.width / 2 ? index : index + 1;
    this.target = { group: gid, where: "tab", index: slot, what, x: e.position.x, y: e.position.y };
    if (had?.group !== gid || had.where !== "tab" || had.index !== slot) cx.notify();
  }

  // The window's mouse moves, while a border between two groups is dragged.
  slide(e, cx) {
    const sash = this.sash, span = sash && this.spans.get(sash.key);
    if (!sash) return;
    if (e.pressed_button !== "left") { this.sash = null; cx.notify(); return; }
    if (!span) return;
    sash.sizes = moved(sash.start, sash.index, ((sash.row ? e.position.x : e.position.y) - sash.from) / span);
    cx.notify();
  }

  // The left button let go anywhere in the window: a dragged border stays where it is, a
  // dragged tab or file lands.
  release(cx) {
    const { sash, target } = this;
    this.sash = null; this.lift = null; this.target = null;
    if (!this.key || (!sash && !target)) return;
    const state = readGroups(this.key);
    if (sash) writeGroups(this.key, { ...state, tree: withSizes(state.tree, sash.path, sash.sizes) });
    else if (state.groups[target.group] && (target.what.from === null || state.groups[target.what.from])) {
      writeGroups(this.key, place(state, target.what.tab, target.what.from, target.group, target.where, target.index));
      this.handle.focus();
    }
    cx.notify();
  }
}
