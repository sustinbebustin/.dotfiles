// The IDE side panel's file tree, for the folder in shared "ide.workspace" (ide-title decides it).
// It hides what "files.exclude" in shared "ide.settings" says (also ide-title's).
// Mouse: click opens a preview tab, double-click a tab that stays, drag a row onto a
// terminal to paste its path.
// Keyboard, once focused (pane.go, a click, or the "focus" command): up/down or k/j move,
// left/right or h/l fold and unfold, space previews a file and stays, enter opens it and
// moves to the editor, escape goes back to the terminal.
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle } from "gpui-base";
import { exec, watchFolder, theme, window, layout, shared, setShared, nextCommand, run, checking } from "herdr";
import { excluder } from "./globs.js";
import { loadIcons, FileIcon } from "./icons.js";

const PER_FOLDER = 500, TOTAL = 5000, MAX_DEPTH = 40;
const POLL_MS = 10000, SETTLE_MS = 300;
const MAX_TABS = 12, MAX_WORKSPACES = 30;
// A new workspace's first listing waits this long for its settings, so excluded files don't flash by.
const WAIT_SETTINGS_MS = 1500;
const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const KEYS = { up: "up", k: "up", down: "down", j: "down", left: "left", h: "left", right: "right", l: "right", space: "open", enter: "edit" };

// The editor's tabs, shared by ide-explorer, ide-changes and ide-editor:
//   "ide.open": { [workspaceKey]: { tabs: [Tab], active: Tab id or null } }
//   Tab: { id, kind: "file", path }             path from the workspace root; id is the path
//        { id, kind: "diff", repo, path, fresh } repo: its absolute folder; fresh: untracked
//        either with preview: true while it is the one tab the next preview replaces
const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);

function readOpen(key) {
  const open = shared("ide.open")?.[key];
  const tabs = Array.isArray(open?.tabs) ? open.tabs.filter((tab) => tab?.id && tab.kind && tab.path) : [];
  return { tabs, active: tabs.some((tab) => tab.id === open?.active) ? open.active : null };
}

// `keep`: the tab stays. Without it the tab is a preview: it takes the place of the last one.
function openTab(key, tab, keep) {
  const all = { ...(shared("ide.open") ?? {}) }, { tabs } = readOpen(key);
  const at = tabs.findIndex((had) => had.id === tab.id), preview = tabs.findIndex((had) => had.preview);
  let next = tabs;
  if (at >= 0) { if (keep) next = tabs.map((had, i) => (i === at ? tab : had)); }
  else if (!keep && preview >= 0) next = tabs.map((had, i) => (i === preview ? { ...tab, preview: true } : had));
  else next = [...tabs, keep ? tab : { ...tab, preview: true }].slice(-MAX_TABS);
  // Re-inserted last, so the workspace opened longest ago is the first to go.
  delete all[key];
  all[key] = { tabs: next, active: tab.id };
  for (const old of Object.keys(all).slice(0, -MAX_WORKSPACES)) delete all[old];
  setShared("ide.open", all);
}

function find(node, id) {
  if (node?.id === id) return node;
  for (const child of node?.children ?? []) {
    const found = find(child, id);
    if (found) return found;
  }
  return null;
}

// Behind the other side panel, or with the IDE closed, there is nothing to keep fresh.
function onScreen() {
  const root = layout();
  return !find(root, "ide")?.hidden && !find(root, "side")?.hidden && (find(root, "side-body")?.active ?? "explorer") === "explorer";
}

const LIST = 'n=0; for p in "$1"/* "$1"/.[!.]* "$1"/..?*; do [ -e "$p" ] || [ -L "$p" ] || continue; name=${p##*/}; [ "$name" = .git ] && continue; if [ -d "$p" ]; then kind=d; else kind=f; fi; printf "%s\\0%s\\0" "$kind" "$name"; n=$((n+1)); [ "$n" -gt 500 ] && break; done; test -d "$1"';

async function directory(path, on) {
  const r = await exec("sh", ["-c", LIST, "ide-explorer", path], { on });
  if (r.code !== 0) throw new Error(r.stderr.trim() || `Cannot list ${path}`);
  const fields = r.stdout.split("\0"), out = [];
  for (let i = 0; i + 1 < fields.length; i += 2) out.push({ name: fields[i + 1], dir: fields[i] === "d" });
  return out.sort((a, b) => Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name));
}

// Uncommitted paths under the workspace (relative to it) by letter, and every folder above one.
// Git reports paths from the repo's top: `prefix` is the workspace's own path from there.
async function gitChanges(ws, prefix) {
  const r = await exec("git", ["--no-optional-locks", "-c", "core.fsmonitor=false", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--", "."], { cwd: ws.root, on: ws.on });
  if (r.code !== 0) throw new Error(r.stderr.trim() || "git status failed");
  const marks = new Map(), touched = new Set();
  for (const entry of r.stdout.split("\0").filter(Boolean).slice(0, TOTAL)) {
    if (!entry.startsWith(prefix, 3)) continue;
    const xy = entry.slice(0, 2), path = entry.slice(3 + prefix.length);
    marks.set(path, xy === "??" || xy.includes("A") ? "A" : xy.includes("U") ? "U" : xy.includes("D") ? "D" : "M");
    for (let i = path.indexOf("/"); i > 0; i = path.indexOf("/", i + 1)) touched.add(path.slice(0, i));
  }
  return { marks, touched };
}

export default class IdeExplorer extends View {
  init(_props, cx) {
    this.saved = new Map(); // workspace key -> { folders, cursor } as they were left
    this.ws = null;
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    this.clear();
    if (checking()) return;
    loadIcons(cx);
    cx.timer.every(1000, (cx) => this.tick(cx));
    cx.spawn(async (cx) => { for (;;) { this.command(await nextCommand(), cx); cx.notify(); } });
  }

  clear() {
    this.entries = new Map(); this.folders = new Set(); this.pending = new Set();
    this.marks = new Map(); this.touched = new Set();
    this.stamp = null; this.hides = () => false; this.enteredAt = Date.now();
    this.cursor = null; this.error = null; this.limited = false; this.busy = false; this.dueAt = 0;
  }

  enter(found, cx) {
    if (this.ws) this.saved.set(this.ws.key, { folders: this.folders, cursor: this.cursor });
    this.watch?.cancel();
    this.clear();
    this.ws = found ? { root: found.root, on: found.on ?? null, key: workspaceKey(found) } : null;
    if (!this.ws || checking()) return;
    const saved = this.saved.get(this.ws.key);
    this.folders = new Set(saved?.folders);
    this.cursor = saved?.cursor ?? null;
    this.follow(this.ws, cx);
    this.refresh(cx);
  }

  // watchFolder is local; a workspace on another machine is only polled.
  follow(ws, cx) {
    if (ws.on) return;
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
        // The watch was refused (64 folders are already watched): the poll still refreshes.
      }
    });
  }

  tick(cx) {
    if (!this.ws || this.busy || window()?.active === false || !onScreen()) return;
    if (Date.now() >= this.dueAt) this.refresh(cx);
  }

  async loadFolder(ws, path) {
    const listed = (await directory(path ? `${ws.root}/${path}` : ws.root, ws.on))
      .filter((entry) => !this.hides(path ? `${path}/${entry.name}` : entry.name));
    if (this.ws !== ws || (path && !this.folders.has(path))) return;
    let used = 0;
    for (const [other, entries] of this.entries) if (other !== path) used += entries.length;
    const room = Math.max(0, Math.min(PER_FOLDER, TOTAL - used));
    this.entries.set(path, listed.slice(0, room));
    if (listed.length > room) this.limited = true;
  }

  // This workspace's "ide.settings", or null until ide-title has read them.
  settings() {
    const found = shared("ide.settings");
    return found && found.key === this.ws?.key ? found : null;
  }

  refresh(cx) {
    const ws = this.ws;
    if (!ws || this.busy) return;
    if (!this.settings() && Date.now() - this.enteredAt < WAIT_SETTINGS_MS) return;
    this.busy = true;
    this.dueAt = Infinity; // a change seen while scanning pulls it back in
    const started = Date.now();
    cx.spawn(async (cx) => {
      try {
        // Asked on every scan, so `git init` shows up by itself. It is not needed to list
        // files: a failed answer means "no repo".
        const inside = await exec("git", ["rev-parse", "--show-prefix"], { cwd: ws.root, on: ws.on }).catch(() => null);
        if (this.ws !== ws) return;
        this.limited = false;
        await this.loadFolder(ws, "");
        for (const path of [...this.folders]) {
          if (this.ws !== ws) return;
          // An open folder that was deleted or renamed just closes.
          await this.loadFolder(ws, path).catch(() => this.close(path));
        }
        if (this.ws !== ws) return;
        const changes = inside?.code === 0 ? await gitChanges(ws, inside.stdout.trim()) : { marks: new Map(), touched: new Set() };
        if (this.ws !== ws) return;
        this.marks = changes.marks; this.touched = changes.touched;
        this.error = null;
      } catch (e) {
        if (this.ws === ws) this.error = String(e);
      } finally {
        if (this.ws === ws) {
          this.busy = false;
          // A slow scan (a huge repo, a far machine) rests five times as long as it took.
          const took = Date.now() - started, rest = took < 500 ? 0 : Math.min(60000, 5 * took);
          this.dueAt = Math.max(Date.now() + rest, Math.min(this.dueAt, Date.now() + POLL_MS));
          cx.notify();
        }
      }
    });
  }

  close(path) {
    for (const folder of [...this.folders]) if (folder === path || folder.startsWith(`${path}/`)) {
      this.folders.delete(folder);
      this.entries.delete(folder);
    }
  }

  toggle(path, cx) {
    if (this.folders.has(path)) this.close(path);
    else {
      this.folders.add(path);
      if (!this.entries.has(path) && !this.pending.has(path)) {
        const ws = this.ws;
        this.pending.add(path);
        cx.spawn(async (cx) => {
          try { await this.loadFolder(ws, path); }
          catch (e) { if (this.ws === ws) { this.close(path); this.error = String(e); } }
          finally { if (this.ws === ws) this.pending.delete(path); cx.notify(); }
        });
      }
    }
    cx.notify();
  }

  // The rows on screen, top to bottom: what is drawn and what the keyboard walks.
  visible() {
    const rows = [];
    const walk = (prefix, depth) => {
      if (depth > MAX_DEPTH) return;
      for (const entry of this.entries.get(prefix) ?? []) {
        if (rows.length >= TOTAL) return;
        const path = prefix ? `${prefix}/${entry.name}` : entry.name;
        const open = entry.dir && this.folders.has(path);
        rows.push({ path, entry, depth, open });
        if (open) walk(path, depth + 1);
      }
    };
    walk("", 0);
    return rows;
  }

  move(rows, index) {
    const at = Math.max(0, Math.min(rows.length - 1, index));
    if (!rows[at]) return;
    this.cursor = rows[at].path;
    this.scroll.scroll_to_item(at);
  }

  openFile(path, keep) {
    openTab(this.ws.key, { id: path, kind: "file", path }, keep);
  }

  // From a key, or from keys.json and other mods as "ide-explorer.<name>".
  command(name, cx) {
    const ws = this.ws;
    if (!ws) return;
    const rows = this.visible(), at = rows.findIndex((r) => r.path === this.cursor), row = rows[at];
    if (name === "focus") {
      this.handle.focus();
      // Start on the file the editor shows, else at the top.
      if (!row) this.move(rows, rows.findIndex((r) => r.path === readOpen(ws.key).active));
    } else if (name === "up") this.move(rows, at - 1);
    else if (name === "down") this.move(rows, at + 1);
    else if (name === "left") {
      if (row?.open) this.close(row.path);
      else if (row?.path.includes("/")) this.move(rows, rows.findIndex((r) => r.path === row.path.slice(0, row.path.lastIndexOf("/"))));
    } else if (name === "right") {
      if (row?.open) this.move(rows, at + 1);
      else if (row?.entry.dir) this.toggle(row.path, cx);
    } else if ((name === "open" || name === "edit") && row) {
      if (row.entry.dir) this.toggle(row.path, cx);
      else {
        this.openFile(row.path, name === "edit");
        if (name === "edit") run("ide-editor.focus");
      }
    }
  }

  key(e, cx) {
    const held = e.modifiers;
    if (held.platform || held.control || held.alt) return;
    if (e.key === "escape") run("pane.go", { direction: "left" });
    else if (KEYS[e.key]) this.command(KEYS[e.key], cx);
    else return;
    cx.stop_propagation();
    cx.notify();
  }

  row({ path, entry, depth, open }, t, ws, active) {
    const colors = { A: t.ansi2, M: t.ansi3, D: t.ansi1, U: t.ansi1 };
    const mark = entry.dir ? null : this.marks.get(path) ?? null;
    return h_flex().id(`row-${path}`).h(22).flex_none().pl(8 + depth * 12).pr(10).gap(6).items_center().cursor_pointer()
      .when(path === active, (el) => el.bg(t.selected))
      .when(path === this.cursor, (el) => el.bg(t.hover))
      .hover((s) => s.bg(t.hover))
      .drag_paths([`${ws.root}/${path}`], { on: ws.on })
      .on_click((e, cx) => {
        this.handle.focus();
        this.cursor = path;
        // A double-click arrives as two clicks: the first previews, the second keeps.
        if (!entry.dir) this.openFile(path, e.click_count > 1);
        else if (e.click_count < 2) this.toggle(path, cx);
        cx.notify();
      })
      .child(entry.dir ? svg(`mods/files/chevron-${open ? "down" : "right"}.svg`).size(11).flex_none().text_color(t.dim) : div().w(11).flex_none())
      .child(FileIcon(path, { dir: entry.dir, open }))
      .child(div().flex_1().min_w(0).truncate().text_color(mark ? colors[mark] : t.foreground).child(entry.name))
      .when(Boolean(mark), (el) => el.child(div().flex_none().text_size(11).text_color(colors[mark]).child(mark)))
      .when(entry.dir && this.touched.has(path), (el) => el.child(div().size(5).flex_none().rounded(3).bg(t.ansi3)));
  }

  render(cx) {
    const found = shared("ide.workspace") ?? null;
    if ((found ? workspaceKey(found) : null) !== (this.ws?.key ?? null)) this.enter(found, cx);
    const t = theme(), ws = this.ws;
    // New or changed excludes: list again.
    const settings = ws ? this.settings() : null, stamp = settings ? JSON.stringify(settings.exclude) : null;
    if (stamp !== this.stamp) {
      this.stamp = stamp;
      this.hides = settings ? excluder(settings.exclude) : () => false;
      this.dueAt = 0;
      this.refresh(cx);
    }
    const name = ws ? ws.root.split("/").filter(Boolean).pop() ?? "/" : "";
    const title = ws ? `${name}${ws.on ? ` [SSH: ${ws.on}]` : ""}`.toUpperCase() : "EXPLORER";
    const rows = ws ? this.visible() : [], active = ws ? readOpen(ws.key).active : null;
    const note = this.error ?? (rows.length ? null : this.busy ? "Loading files…" : ws ? "No files" : "No folder");
    return v_flex().id("ide-explorer").size_full().min_h(0).bg(t.chrome).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .border_1().border_color(t.chrome).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle)
      .on_key_down((e, cx) => this.key(e, cx))
      .on_mouse_down("left", () => this.handle.focus())
      .child(h_flex().h(30).flex_none().px(12).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(11).font_bold().child(title)))
      .child(v_flex().id("ide-explorer-tree").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
        .children(rows.map((row) => this.row(row, t, ws, active)))
        .when(Boolean(note), (el) => el.child(div().px(12).py(6).text_size(12).text_color(this.error ? t.ansi1 : t.dim).child(note)))
        .when(Boolean(settings?.problem), (el) => el.child(div().px(12).py(6).text_size(11).text_color(t.ansi3).child(settings?.problem ?? "")))
        .when(this.limited, (el) => el.child(div().px(12).py(6).text_size(11).text_color(t.dim).child(`Showing at most ${PER_FOLDER} entries per folder, ${TOTAL} in all`))));
  }
}
