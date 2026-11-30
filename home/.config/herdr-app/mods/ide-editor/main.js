// The IDE column's editor area: tabs opened from ide-explorer (files) and ide-changes (diffs),
// or by shared "ide.reveal" (a file, maybe at a line: ide-panel, ide-search, ide-quick-open).
// A file is edited in place. cmd-s saves it, and "files.autoSave" in shared "ide.settings"
// (ide-title's) saves by itself. A save goes through only while the file on disk is still the
// one that was read; otherwise the view asks which version to keep. Diffs are read-only.
// Commands, from keys.json and the other IDE mods: "focus", "save", "close" (the active
// tab), "next" and "prev" (cycle the tabs).
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, Editor, EditorState, Scrollbar, v_virtual_list } from "gpui-base";
import { exec, readTextFile, writeTextFile, watchFolder, theme, settings, window, layout, shared, setShared, keys, nextCommand, run, checking } from "herdr";
import { loadIcons, FileIcon } from "./icons.js";

const LIMIT = 400000; // characters shown per file; a longer file is cut short and read-only
const REMOTE_EDIT_LIMIT = 200000; // a save to another machine travels as one program argument
const MAX_DIFF_LINES = 3000, MAX_LINE = 4000;
const MAX_TABS = 12;
const SETTLE_MS = 300, LOCAL_POLL_MS = 15000, REMOTE_POLL_MS = 5000;
const REVEAL_FRESH_MS = 5000; // an older "ide.reveal" was for an editor that is gone
const LANG = { ts: "js", tsx: "js", mts: "js", cts: "js", jsx: "js", mjs: "js", cjs: "js", toml: "yaml", jsonc: "json", svelte: "html", vue: "html" };
// Reads write nothing under .git, so the folder watch doesn't see its own diff.
const READ = ["--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "diff.autoRefreshIndex=false"];
const LOCKS = {
  cut: "Read-only: only the start of this large file is shown.",
  far: "Read-only: this file is too large to save to another machine.",
  changes: "Read-only: saving from this editor would change the file's line endings or characters.",
};
const GONE = "This file is no longer on disk.";

// The editor's tabs, shared by ide-explorer, ide-changes and ide-editor:
//   "ide.open": { [workspaceKey]: { tabs: [Tab], active: Tab id or null } }
//   Tab: { id, kind: "file", path }             path from the workspace root; id is the path
//        { id, kind: "diff", repo, path, fresh } repo: its absolute folder; fresh: untracked
//        either with preview: true while it is the one tab the next preview replaces
// A file to show, asked for by ide-panel, ide-search and ide-quick-open:
//   "ide.reveal": { key: workspaceKey, path, at: when it was asked (ms), line, column, keep, focus }
//   line, column: where to put the cursor (left out: where it was); keep: false opens a
//   preview tab; focus: false leaves the keyboard where it is. Both default to true.
const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);
const viewKey = (key, id) => `${key}\n${id}`;

function readOpen(key) {
  const open = shared("ide.open")?.[key];
  const tabs = Array.isArray(open?.tabs) ? open.tabs.filter((tab) => tab?.id && tab.kind && tab.path) : [];
  return { tabs, active: tabs.some((tab) => tab.id === open?.active) ? open.active : null };
}

function setOpen(key, open) {
  setShared("ide.open", { ...(shared("ide.open") ?? {}), [key]: open });
}

// A preview tab that was edited, double-clicked or revealed stays.
function keep(key, id) {
  const open = readOpen(key);
  if (!open.tabs.some((tab) => tab.id === id && tab.preview)) return;
  setOpen(key, { ...open, tabs: open.tabs.map((tab) => (tab.id === id ? { ...tab, preview: false } : tab)) });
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
const cut = (text) => (text.length > LIMIT ? `${text.slice(0, LIMIT)}\n… (file truncated)` : text);
const lockFor = (ws, text) => (text.length > LIMIT ? LOCKS.cut : ws.on && text.length > REMOTE_EDIT_LIMIT ? LOCKS.far : null);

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

// The diff is laid out in rows of fixed height, so only the ones on screen are drawn.
const rowHeight = (size) => Math.ceil(size * 1.8), charWidth = (size) => size * 0.64;
// Text draws a tab as nothing: pad each to the next 4-column stop.
const untab = (text) => text.replace(/[^\t]*\t/g, (s) => s.slice(0, -1).padEnd((s.length - 1) - (s.length - 1) % 4 + 4));

function diffRows(lines) {
  let old = 0, next = 0;
  return lines.map((raw) => {
    const line = raw.length > MAX_LINE ? `${raw.slice(0, MAX_LINE)}… (line truncated)` : raw;
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)/.exec(line);
    if (hunk) { old = +hunk[1]; next = +hunk[2]; return { kind: "@", text: line }; }
    const kind = line[0], text = untab(line.slice(1)) || " ";
    if (kind === "-") return { kind, number: old++, text };
    if (kind === "+") return { kind, number: next++, text };
    if (kind === " ") { old++; return { kind, number: next++, text }; }
    return { kind: "", text: line };
  });
}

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
  if (tabbed > spaced) return { tab_size: 4, hard_tabs: true };
  return { tab_size: [2, 4, 8].reduce((best, n) => ((steps.get(n) ?? 0) > (steps.get(best) ?? 0) ? n : best), 2), hard_tabs: false };
}

// What a tab shows now: { ok: true, text } for a file (all of it), { ok: true, lines } for a
// diff, or { ok: false, problem, missing } when there is nothing to show.
async function read(tab, ws) {
  if (tab.kind === "file" || tab.fresh) {
    const text = await readTextFile(tab.kind === "file" ? `${ws.root}/${tab.path}` : `${tab.repo}/${tab.path}`, { on: ws.on });
    if (text === null) return { ok: false, problem: GONE, missing: true };
    if (text.includes("\0")) return { ok: false, problem: "This is a binary file: there is no text to show.", missing: false };
    if (tab.kind === "file") return { ok: true, text };
    // An untracked file has no diff: every line of it is new.
    const lines = cut(text).replace(/\n$/, "").split("\n");
    return { ok: true, lines: [`@@ -0,0 +1,${lines.length} @@`, ...lines.map((line) => `+${line}`)] };
  }
  const diff = (against) => exec("git", [...READ, "diff", ...against, "--no-ext-diff", "--no-textconv", "--no-color", "--", tab.path], { cwd: tab.repo, on: ws.on });
  let r = await diff(["HEAD"]);
  if (r.code !== 0) r = await diff(["--cached"]); // a repo without a commit has no HEAD
  if (r.code !== 0) return { ok: false, problem: `git diff failed in ${tab.repo}: ${r.stderr.trim() || "no output"}`, missing: false };
  const all = r.stdout.replace(/\n$/, "").split("\n"), first = all.findIndex((line) => line.startsWith("@@"));
  if (first < 0) return { ok: false, problem: r.stdout.includes("Binary files") ? "A binary file changed: there is no text diff." : "This file has no uncommitted changes left.", missing: false };
  return { ok: true, lines: all.slice(first) };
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
    this.look = null;
    this.handle = cx.focus_handle();
    // viewKey -> { kind: "file", key, ws, tab, state, disk, lock, dirty, editedAt, saving,
    //              conflict, failed, asking, leaving }
    //   disk: the file as last read or written; lock: why it can't be edited, or null;
    //   conflict: { disk } when the file changed under unsaved edits (null: it was deleted);
    //   failed: why the last save didn't happen; asking: the close question is up;
    //   leaving: { refocus } when the tab closes as soon as it is saved
    // or { kind: "diff", key, ws, tab, rows, longest, gutter, text }.
    // A file with unsaved edits keeps its view while another workspace is shown.
    this.views = new Map();
    this.problems = new Map(); // viewKey -> why it has no view
    this.loading = new Set();
    this.active = null;
    this.typing = null; // the view whose editor holds the keyboard
    this.jump = null; // { id, line, column, focus }: a reveal waiting for its file's view
    this.revealed = null;
    this.dueAt = 0;
    if (checking()) return;
    loadIcons(cx);
    cx.timer.every(500, (cx) => this.tick(cx));
    cx.spawn(async (cx) => { for (;;) { this.command(await nextCommand(), cx); cx.notify(); } });
  }

  view(id) {
    return this.views.get(viewKey(this.key, id));
  }

  drop(k) {
    const view = this.views.get(k);
    if (!view) return;
    view.gone = true;
    view.state?.release();
    this.views.delete(k);
    if (this.typing === view) this.typing = null;
  }

  enter(ws, key, cx) {
    this.watch?.cancel();
    // Unsaved edits outlive the switch: autosave writes them now, and without it they wait.
    for (const view of this.views.values()) if (this.auto(view).autoSave !== "off") this.save(view, cx, false);
    this.ws = ws; this.key = key;
    this.active = null; this.jump = null; this.dueAt = 0;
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
    for (const view of this.views.values()) this.autoSave(view, cx, false);
    if (!this.ws || window()?.active === false || find(layout(), "ide")?.hidden || Date.now() < this.dueAt) return;
    this.dueAt = Date.now() + (this.ws.on ? REMOTE_POLL_MS : LOCAL_POLL_MS);
    const tab = readOpen(this.key).tabs.find((had) => had.id === this.active);
    if (tab) this.load(tab, cx);
  }

  // Reads a tab into its view: made the first time, replaced only when the disk differs.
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
        if (tab.kind === "diff") {
          const text = got.lines.join("\n");
          if (view?.text === text) return;
          const rows = diffRows(got.lines.slice(0, MAX_DIFF_LINES));
          this.views.set(k, { kind: "diff", key, ws, tab, text, rows, longest: Math.max(0, ...rows.map((row) => row.text.length)), gutter: String(Math.max(0, ...rows.map((row) => row.number ?? 0))).length });
        } else if (!view) {
          const made = this.fill(k, tab, ws, key, got.text);
          // The keyboard waited on this mod while the file was read.
          if (tab.id === this.active && this.handle.is_focused()) made.state.focus();
        } else if (got.text === view.disk) {
          view.conflict = null; // the disk is back to what was read
        } else if (view.dirty || view.saving) {
          view.conflict = { disk: got.text };
        } else {
          this.fill(k, tab, ws, key, got.text);
        }
        this.land();
      } catch (e) {
        if (this.ws !== ws || this.views.get(k)?.dirty) return;
        this.drop(k);
        this.problems.set(k, `Cannot read this (too large, unreadable, or its machine is unreachable): ${e}`);
      } finally {
        this.loading.delete(k);
        cx.notify();
      }
    });
  }

  // Shows a file as it is on disk (`text`) in its tab's view, keeping the editor, its
  // cursor and its scroll when it can.
  fill(k, tab, ws, key, text) {
    const old = this.views.get(k), lock = lockFor(ws, text);
    if (old?.kind === "file" && old.lock === lock) {
      old.disk = text; old.filling = true;
      old.state.set_value(cut(text));
      old.filling = false;
      if (lock || old.state.value() === text) {
        old.dirty = false; old.conflict = null; old.failed = null;
        return old;
      }
    }
    const typing = this.typing === old;
    this.drop(k);
    const view = { kind: "file", key, ws, tab, disk: text, lock, dirty: false, editedAt: 0, saving: false, conflict: null, failed: null, asking: false, leaving: null };
    view.state = this.state(view, cut(text), lock !== null);
    // An editor that hands back other text than it was given would save that other text.
    if (!lock && view.state.value() !== text) {
      view.state.release();
      view.lock = LOCKS.changes;
      view.state = this.state(view, cut(text), true);
    }
    this.views.set(k, view);
    if (typing) view.state.focus();
    return view;
  }

  state(view, value, readonly) {
    const t = theme(), name = base(view.tab.path), ext = name.includes(".") ? name.split(".").pop().toLowerCase() : "txt";
    const state = EditorState.new({
      language: LANG[ext] ?? ext, readonly, value, ...indentOf(value),
      syntax: { keyword: t.ansi5, operator: t.ansi5, string: t.ansi3, "string.escape": t.ansi5, comment: t.dim, function: t.ansi2, type: t.ansi6, number: t.ansi4, constant: t.ansi4, boolean: t.ansi4, variable: t.foreground, punctuation: t.foreground },
    });
    state.on("focus", () => { this.typing = view; });
    state.on("blur", (_e, cx) => {
      if (this.typing === view) this.typing = null;
      this.autoSave(view, cx, true);
    });
    state.on("change", (_e, cx) => this.edited(view, cx));
    return state;
  }

  edited(view, cx) {
    if (view.gone || view.filling || view.lock) return;
    const dirty = view.state.value() !== view.disk;
    if (dirty) {
      view.editedAt = Date.now();
      view.failed = null;
      keep(view.key, view.tab.id);
    }
    if (dirty !== view.dirty) { view.dirty = dirty; cx.notify(); }
  }

  // "files.autoSave" for a view's workspace; off while its settings aren't the ones published.
  auto(view) {
    const found = shared("ide.settings");
    return found?.key === view.key ? found : { autoSave: "off", autoSaveDelay: 1000 };
  }

  autoSave(view, cx, blurred) {
    if (view.kind !== "file" || !view.dirty || view.saving || view.conflict || view.failed || view.asking) return;
    const { autoSave, autoSaveDelay } = this.auto(view);
    const due = autoSave === "afterDelay" ? Date.now() - view.editedAt >= autoSaveDelay
      : autoSave === "onFocusChange" ? blurred || this.typing !== view
      : autoSave === "onWindowChange" ? window()?.active === false
      : false;
    if (due) this.save(view, cx, false);
  }

  // `overwrite`: the disk version of a conflict is replaced with the editor's.
  save(view, cx, overwrite) {
    if (view.kind !== "file" || view.lock || view.saving || !view.dirty) return;
    if (view.conflict && !overwrite) return;
    const text = view.state.value(), expected = view.conflict ? view.conflict.disk : view.disk;
    const path = `${view.ws.root}/${view.tab.path}`;
    view.saving = true; view.failed = null;
    cx.spawn(async (cx) => {
      try {
        await write(path, text, expected, view.ws.on);
        view.disk = text; view.conflict = null;
        if (!view.gone) view.dirty = view.state.value() !== text; // typed on while it was written
        if (view.leaving && !view.dirty && view.key === this.key) this.close(view.tab.id, view.leaving.refocus, cx);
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
    const k = viewKey(view.key, view.tab.id), disk = view.conflict?.disk;
    view.dirty = false; view.asking = false; view.leaving = null;
    if (disk === null) { this.drop(k); this.problems.set(k, GONE); }
    else if (disk !== undefined) this.fill(k, view.tab, view.ws, view.key, disk);
    cx.notify();
  }

  // Finishes a pending reveal once its file is in a view: the cursor, then the keyboard.
  land() {
    const view = this.jump && this.view(this.jump.id);
    if (view?.kind !== "file") return;
    const { line, column, focus } = this.jump, text = view.state.value();
    this.jump = null;
    if (line !== null) {
      let offset = 0;
      for (let n = 1; n < line; n++) {
        const next = text.indexOf("\n", offset);
        if (next < 0) break;
        offset = next + 1;
      }
      const end = text.indexOf("\n", offset);
      offset = Math.min(offset + Math.max(0, column - 1), end < 0 ? text.length : end);
      view.state.set_selected_range({ start: offset, end: offset });
    }
    if (focus) view.state.focus();
  }

  reveal({ path, line = null, column = 1, keep: stays = true, focus = true }) {
    const open = readOpen(this.key), had = open.tabs.some((tab) => tab.id === path), preview = open.tabs.findIndex((tab) => tab.preview);
    const tab = { id: path, kind: "file", path };
    // A preview takes the place of the last one, as in ide-explorer.
    const tabs = had ? open.tabs
      : !stays && preview >= 0 ? open.tabs.map((old, i) => (i === preview ? { ...tab, preview: true } : old))
      : [...open.tabs, stays ? tab : { ...tab, preview: true }].slice(-MAX_TABS);
    this.jump = { id: path, line, column, focus };
    setOpen(this.key, { tabs, active: path });
    if (stays) keep(this.key, path);
    this.land();
  }

  // A file's editor takes the keyboard itself; a diff, or a file still loading, leaves it on the mod.
  focusTab(id) {
    const view = this.view(id);
    if (view?.kind === "file") view.state.focus();
    else this.handle.focus();
  }

  show(id) {
    setOpen(this.key, { ...readOpen(this.key), active: id });
    this.focusTab(id);
  }

  // `refocus`: the keyboard was here, so it follows to the next tab, or leaves with the last one.
  close(id, refocus, cx) {
    const open = readOpen(this.key), at = open.tabs.findIndex((tab) => tab.id === id), view = this.view(id);
    if (at < 0) return;
    if (view?.kind === "file" && view.dirty) {
      // With autosave the edits are written on the way out; without it, or when the save
      // already needs an answer, the tab shows and asks.
      if (this.auto(view).autoSave !== "off" && !view.conflict && !view.failed) {
        view.leaving = { refocus };
        this.save(view, cx, false);
      } else {
        view.asking = !view.conflict;
        view.leaving = null;
        setOpen(this.key, { ...open, active: id });
      }
      return;
    }
    const tabs = open.tabs.filter((tab) => tab.id !== id);
    const active = open.active === id ? tabs[Math.min(at, tabs.length - 1)]?.id ?? null : open.active;
    this.drop(viewKey(this.key, id));
    setOpen(this.key, { tabs, active });
    if (!refocus) return;
    if (active) this.focusTab(active);
    else run("pane.go", { direction: "left" });
  }

  command(name, cx) {
    if (!this.key) return;
    const open = readOpen(this.key), at = open.tabs.findIndex((tab) => tab.id === open.active);
    const view = open.active ? this.view(open.active) : null;
    if (name === "focus") this.focusTab(open.active);
    else if (name === "save" && view) this.save(view, cx, false);
    else if (name === "close" && open.active) this.close(open.active, this.handle.is_focused() || this.typing !== null, cx);
    else if ((name === "next" || name === "prev") && open.tabs.length > 1) this.show(open.tabs[(at + (name === "next" ? 1 : open.tabs.length - 1)) % open.tabs.length].id);
  }

  tab(tab, open, t) {
    const on = tab.id === open.active, name = base(tab.path), dirty = Boolean(this.view(tab.id)?.dirty);
    const twin = open.tabs.some((other) => other.id !== tab.id && other.kind === tab.kind && base(other.path) === name);
    const stop = (_e, cx) => cx.stop_propagation();
    return h_flex().id(`tab-${tab.id}`).relative().h_full().pl(10).pr(6).gap(6).flex_none().items_center().cursor_pointer()
      .border_r(1).border_color(t.border).bg(on ? t.background : t.chrome).text_color(on ? t.foreground : t.muted)
      .hover((s) => s.text_color(t.foreground))
      .on_mouse_down("middle", (_e, cx) => { cx.stop_propagation(); this.close(tab.id, false, cx); })
      .on_click((e) => {
        if (e.click_count > 1) keep(this.key, tab.id);
        this.show(tab.id);
      })
      .when(on, (el) => el.child(div().absolute().top(0).left(0).right(0).h(1).bg(t.accent)))
      .child(FileIcon(tab.path, { size: 15 }))
      .child(div().max_w(220).truncate().when(Boolean(tab.preview), (el) => el.italic()).child(name))
      // Two open files with one name: say which folder each is in.
      .when(twin, (el) => el.child(div().max_w(160).truncate().text_size(11).text_color(t.dim).child(tab.path.split("/").slice(-2, -1)[0] ?? "/")))
      .when(tab.kind === "diff", (el) => el.child(div().flex_none().text_size(11).text_color(t.ansi3).child("diff")))
      .child(div().id(`close-${tab.id}`).size(18).flex_none().flex().items_center().justify_center().rounded(4).text_color(t.dim)
        .hover((s) => s.bg(t.hover).text_color(t.foreground))
        .on_mouse_down("left", stop)
        .on_click((_e, cx) => { cx.stop_propagation(); this.close(tab.id, false, cx); cx.notify(); })
        // Unsaved edits show as a dot where the close button is.
        .child(dirty ? div().size(8).rounded(4).bg(t.foreground) : svg("mods/pane/close.svg").size(11)));
  }

  crumbs(tab, t) {
    const parts = tab.kind === "diff" ? ["Changes", base(tab.repo), ...tab.path.split("/")] : tab.path.split("/");
    const last = parts.length - 1;
    return h_flex().h(24).flex_none().min_w(0).px(12).gap(4).items_center().overflow_hidden().text_size(11.5).text_color(t.dim)
      .children(parts.flatMap((part, i) => [
        ...(i ? [svg("mods/workspace-chrome/chevron-right.svg").size(10).flex_none()] : []),
        ...(i === last ? [FileIcon(tab.path, { size: 14 })] : []),
        i === last ? div().min_w(0).truncate().text_color(t.muted).child(part) : div().flex_none().child(part),
      ]));
  }

  // The one line under the path that says why a file can't be edited or saved, and asks.
  notice(view, t) {
    const button = (id, label, act) => div().id(`notice-${id}`).flex_none().px(8).h(20).flex().items_center().rounded(4).cursor_pointer()
      .bg(t.raised).text_color(t.foreground).hover((s) => s.bg(t.hover))
      .on_click((_e, cx) => { act(cx); cx.notify(); })
      .child(label);
    const bar = (color, text, buttons) => h_flex().flex_none().min_h(30).px(12).gap(8).items_center().text_size(12).bg(t.chrome).border_b(1).border_color(t.border)
      .child(div().flex_1().min_w(0).truncate().text_color(color).child(text))
      .children(buttons);
    if (view.asking) {
      return bar(t.foreground, `Save the changes to ${base(view.tab.path)} before closing?`, [
        button("save", "Save", (cx) => { view.asking = false; view.leaving = { refocus: true }; this.save(view, cx, false); }),
        button("discard", "Don't save", (cx) => { view.asking = false; view.dirty = false; this.close(view.tab.id, true, cx); }),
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

  diff(tab, view, t, font) {
    const size = font.font_size, height = rowHeight(size), gutter = Math.ceil(Math.max(4, view.gutter) * charWidth(size)) + 2;
    const row = ({ kind, number, text }) => kind === "@"
      ? div().w_full().px(12).h(height).flex_none().truncate().bg(t.raised).text_color(t.dim).child(text)
      : h_flex().w_full().h(height).flex_none().gap(10)
        .when(kind === "+", (el) => el.bg(`${t.ansi2}18`)).when(kind === "-", (el) => el.bg(`${t.ansi1}18`))
        .child(div().w(gutter).flex_none().text_right().text_color(t.dim).child(number === undefined ? "" : String(number)))
        .child(div().flex_1().min_w(0).truncate().child(text));
    const list = `ide-diff-${tab.id}`;
    return div().flex_1().min_h(0).relative().font_family(font.font_family ?? "JetBrains Mono").text_size(size)
      .child(div().id(`${list}-x`).size_full().overflow_x_scrollbar()
        .child(div().w_full().min_w(Math.max(300, view.longest * charWidth(size) + gutter + 20)).h_full()
          .child(v_virtual_list(list, view.rows.length, height, (i) => String(i), (range) => view.rows.slice(range.start, range.end).map(row)).size_full())))
      .child(Scrollbar.vertical(list).viewport_from_layout().absolute().inset_0());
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
    const t = theme(), font = settings();
    const ws = shared("ide.workspace") ?? null, key = ws ? workspaceKey(ws) : null;
    if (key !== this.key) this.enter(ws, key, cx);
    const open = key ? readOpen(key) : { tabs: [], active: null };
    // Syntax colors are fixed when a view is made: after a theme change every view without
    // unsaved edits is made again. So is one whose tab is gone, or whose workspace isn't shown.
    const look = `${t.background}${t.foreground}${t.ansi5}`, restyled = look !== this.look;
    this.look = look;
    for (const [k, view] of this.views) {
      const shown = view.key === key && open.tabs.some((tab) => tab.id === view.tab.id);
      if ((restyled || !shown) && !view.dirty && !view.saving) this.drop(k);
    }
    for (const k of this.problems.keys()) if (!open.tabs.some((tab) => viewKey(key, tab.id) === k)) this.problems.delete(k);
    if (restyled) this.active = null;

    const reveal = shared("ide.reveal");
    if (key && reveal?.key === key && reveal.at !== this.revealed && Date.now() - reveal.at < REVEAL_FRESH_MS) {
      this.revealed = reveal.at;
      // Shared state re-renders every mod: set it from a task, not from inside this render.
      cx.spawn(async (cx) => { if (this.key === key) this.reveal(reveal); cx.notify(); });
    }

    const tab = open.tabs.find((had) => had.id === open.active) ?? null;
    // Showing a tab rereads it: it may have changed while another one was shown.
    if (open.active !== this.active) {
      this.active = open.active;
      if (tab) this.load(tab, cx);
    }
    const root = v_flex().id("ide-editor").size_full().min_h(0).bg(t.background).text_color(t.foreground).text_size(12.5)
      .border_1().border_color(t.background).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle);
    if (!tab) return root.on_mouse_down("left", () => this.handle.focus()).child(this.welcome(t, ws));
    const view = this.view(tab.id), problem = this.problems.get(viewKey(key, tab.id));
    const notice = view?.kind === "file" ? this.notice(view, t) : null;
    return root
      .child(h_flex().id("ide-editor-tabs").h(34).flex_none().min_w(0).bg(t.chrome).border_b(1).border_color(t.border).overflow_x_scroll()
        .children(open.tabs.map((had) => this.tab(had, open, t))))
      .child(this.crumbs(tab, t))
      .when(Boolean(notice), (el) => el.child(notice))
      .child(view?.kind === "file" ? Editor.new(view.state).font_family(font.font_family).text_size(font.font_size).flex_1().min_h(0)
        : view?.kind === "diff" ? this.diff(tab, view, t, font)
        : div().flex_1().min_h(0).p(12).text_size(13).text_color(problem ? t.ansi1 : t.dim).child(problem ?? "Loading…"));
  }
}
