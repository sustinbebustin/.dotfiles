// The IDE side panel's file tree, for the folder in shared "ide.workspace" (ide-title decides it).
// It hides what "files.exclude" in shared "ide.settings" says (also ide-title's).
// Mouse: click opens a preview tab, double-click a tab that stays, alt-click opens the file
// to the side; drag a row onto a terminal to paste its path, or a file onto the editor to
// open it there (shared "ide.drag" tells ide-editor of the drag). Right-click opens a menu
// (ide-menu) for the row under it.
// Keyboard, once focused (pane.go, a click, or the "focus" command): up/down or k/j move,
// left/right or h/l fold and unfold, space previews a file and stays, enter opens it and
// moves to the editor, ctrl-enter opens it to the side ("open-side"), escape goes back to
// the terminal.
// The header's buttons show while the explorer has the keyboard, as in VS Code: new file,
// new folder, refresh, collapse all (commands "new-file", "new-folder", "refresh",
// "collapse"). A new entry is named in a row of the tree, inside the folder under the cursor
// (beside the file under it): enter or leaving the row creates it, escape gives up. A name
// with slashes makes the folders on the way.
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle, InputState, Input } from "gpui-base";
import { exec, watchFolder, theme, window, layout, shared, setShared, nextCommand, run, notify, openOverlay, checking } from "herdr";
import { excluder } from "./globs.js";
import { loadIcons, FileIcon } from "./icons.js";

const PER_FOLDER = 500, TOTAL = 5000, MAX_DEPTH = 40;
const POLL_MS = 10000, SETTLE_MS = 300, FOCUS_MS = 150;
const MAX_TABS = 12, MAX_WORKSPACES = 30;
// A new workspace's first listing waits this long for its settings, so excluded files don't flash by.
const WAIT_SETTINGS_MS = 1500;
const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const DRAG_PX = 5; // a press on a file that moves this far is a drag
const KEYS = { up: "up", k: "up", down: "down", j: "down", left: "left", h: "left", right: "right", l: "right", space: "open", enter: "edit" };
// The header's buttons, by command. `creates`: the kind of entry the command starts naming.
const ACTIONS = [
  { id: "new-file", icon: "mods/ide-explorer/new-file.svg", tip: "New File...", creates: "file" },
  { id: "new-folder", icon: "mods/workspace-chrome/folder-plus.svg", tip: "New Folder...", creates: "folder" },
  { id: "refresh", icon: "mods/ide-explorer/refresh.svg", tip: "Refresh Explorer" },
  { id: "collapse", icon: "mods/ide-explorer/collapse.svg", tip: "Collapse Folders in Explorer" },
];
// $1: f or d, $2: the path. Never writes over what is there.
const CREATE = 'if [ -e "$2" ] || [ -L "$2" ]; then echo "It already exists." >&2; exit 3; fi; if [ "$1" = d ]; then mkdir -p -- "$2"; else mkdir -p -- "$(dirname -- "$2")" && set -C && : > "$2"; fi';

// The tabs of the editor group that has, or last had, the keyboard, shared by ide-explorer,
// ide-changes and ide-editor:
//   "ide.open": { [workspaceKey]: { tabs: [Tab], active: Tab id or null } }
//   Tab: { id, kind: "file", path }             path from the workspace root; id is the path
//        { id, kind: "diff", repo, path, fresh } repo: its absolute folder; fresh: untracked
//        either with preview: true while it is the one tab the next preview replaces
// A file for ide-editor to show (here: to the side of the group with the keyboard):
//   "ide.reveal": { key: workspaceKey, path, at: when it was asked (ms), side: true }
// A file being dragged out of the tree, for ide-editor; null once it is let go:
//   "ide.drag": { key: workspaceKey, path, at: when it began (ms) }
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

// Why a new entry can't have this name (VS Code's wording), or null. `siblings`: the names
// already in its folder.
function nameProblem(name, siblings) {
  if (!name) return null;
  if (name.startsWith("/")) return "A file or folder name cannot start with a slash.";
  const parts = name.split("/");
  if (parts.some((part) => !part || part === "." || part === "..")) return `The name ${name} is not valid as a file or folder name. Please choose a different name.`;
  if (parts.length === 1 && siblings.includes(name)) return `A file or folder ${name} already exists at this location. Please choose a different name.`;
  return null;
}

export default class IdeExplorer extends View {
  init(_props, cx) {
    this.saved = new Map(); // workspace key -> { folders, cursor } as they were left
    this.ws = null;
    this.handle = cx.focus_handle();
    this.focused = false; // the tree had the keyboard when last drawn
    this.pressed = null; // { path, x, y, out }: a file the mouse went down on; out: it is being dragged
    this.scroll = ScrollHandle.new();
    this.input = InputState.new();
    this.input.on("change", (_e, cx) => cx.notify());
    this.input.on("submit", (_e, cx) => { this.create(cx, true); cx.notify(); });
    // Leaving the row keeps a name that can be used, as VS Code does. The keyboard stays
    // where it went.
    this.input.on("blur", (_e, cx) => { this.create(cx, false); this.naming = null; cx.notify(); });
    this.clear();
    if (checking()) return;
    loadIcons(cx);
    cx.timer.every(1000, (cx) => this.tick(cx));
    // Nothing tells a mod that the keyboard came or went, and the header shows it: look.
    cx.timer.every(FOCUS_MS, (cx) => { if (this.handle.is_focused() !== this.focused) cx.notify(); });
    cx.spawn(async (cx) => { for (;;) { this.command(await nextCommand(), cx); cx.notify(); } });
  }

  clear() {
    this.entries = new Map(); this.folders = new Set(); this.pending = new Set();
    this.marks = new Map(); this.touched = new Set();
    this.stamp = null; this.hides = () => false; this.enteredAt = Date.now();
    this.cursor = null; this.error = null; this.limited = false; this.busy = false; this.dueAt = 0;
    this.naming = null; // { kind: "file" | "folder", into, seek } while a new entry is being named
    this.seek = null; // { path, at }: a new entry to scroll to once a listing made after `at` has it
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
          if (this.seek) {
            const at = this.visible().findIndex((row) => row.path === this.seek.path);
            if (at >= 0) this.scroll.scroll_to_item(at);
            // A listing that began before the entry was made may have missed it: the next one won't.
            if (at >= 0 || started >= this.seek.at) this.seek = null;
          }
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

  expand(path, cx) {
    this.folders.add(path);
    if (this.entries.has(path) || this.pending.has(path)) return;
    const ws = this.ws;
    this.pending.add(path);
    cx.spawn(async (cx) => {
      try { await this.loadFolder(ws, path); }
      catch (e) { if (this.ws === ws) { this.close(path); this.error = String(e); } }
      finally { if (this.ws === ws) this.pending.delete(path); cx.notify(); }
    });
  }

  toggle(path, cx) {
    if (this.folders.has(path)) this.close(path);
    else this.expand(path, cx);
    cx.notify();
  }

  collapse() {
    this.naming = null;
    for (const path of [...this.folders]) this.close(path);
    // The cursor stays on a row that is still there.
    if (this.cursor?.includes("/")) this.cursor = this.cursor.slice(0, this.cursor.indexOf("/"));
  }

  // Why the name typed so far can't be used, or null. It knows the folder as far as it is
  // listed: CREATE has the last word.
  problem() {
    const names = (this.entries.get(this.naming.into) ?? []).map((entry) => entry.name);
    return nameProblem(this.input.value().trim(), names);
  }

  // Starts naming a new entry in the folder under the cursor, or beside the file under it.
  begin(kind, cx) {
    const row = this.visible().find((r) => r.path === this.cursor);
    const into = !row ? "" : row.entry.dir ? row.path : row.path.slice(0, Math.max(0, row.path.lastIndexOf("/")));
    if (into) this.expand(into, cx);
    this.naming = { kind, into, seek: true };
    this.input.set_value("");
    this.input.focus();
  }

  // Makes the entry being named, when its name can be used. `focus`: the keyboard goes to
  // the tree, then to the new file in the editor.
  create(cx, focus) {
    const naming = this.naming, ws = this.ws, name = this.input.value().trim();
    if (!naming || !ws || this.problem()) return;
    this.naming = null;
    if (focus) this.handle.focus();
    if (!name) return;
    const path = naming.into ? `${naming.into}/${name}` : name, folder = naming.kind === "folder";
    cx.spawn(async (cx) => {
      const failed = (why) => notify({ title: `Cannot create ${path}`, body: `${why} Nothing was changed.`, level: "error" });
      try {
        const r = await exec("sh", ["-c", CREATE, "ide-explorer", folder ? "d" : "f", `${ws.root}/${path}`], { on: ws.on });
        if (r.code !== 0) return failed(r.stderr.trim() || `sh ended with code ${r.code}.`);
      } catch (e) {
        return failed(`${e?.message ?? e}.`);
      }
      if (this.ws !== ws) return;
      // Open the folders down to it, and list again so it shows.
      for (let i = path.indexOf("/"); i > 0; i = path.indexOf("/", i + 1)) this.folders.add(path.slice(0, i));
      this.cursor = path;
      this.seek = { path, at: Date.now() };
      this.dueAt = 0;
      this.refresh(cx);
      if (!folder) {
        this.openFile(path, true);
        if (focus) run("ide-editor.focus");
      }
      cx.notify();
    });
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

  // The window's mouse moves: a press on a file that moves on is a drag, which ide-editor
  // hears of, so it can show where the file would open.
  drag(e) {
    const pressed = this.pressed;
    if (!pressed) return;
    if (e.pressed_button !== "left") return this.letGo(); // it ended where no release was seen
    if (pressed.out || !this.ws || Math.hypot(e.position.x - pressed.x, e.position.y - pressed.y) <= DRAG_PX) return;
    pressed.out = true;
    setShared("ide.drag", { key: this.ws.key, path: pressed.path, at: Date.now() });
  }

  letGo() {
    if (this.pressed?.out) setShared("ide.drag", null);
    this.pressed = null;
  }

  // The right-click menu, for the row the cursor was just put on (`dir`: a folder, or the
  // tree's own empty space).
  menu(dir) {
    openOverlay({ mod: "ide-menu", kind: "popup", at: "pointer", width: 220, props: { items: [
      ...(dir ? [] : [{ label: "Open to the Side", run: "ide-explorer.open-side" }]),
      { label: "New File...", run: "ide-explorer.new-file", rule: true },
      { label: "New Folder...", run: "ide-explorer.new-folder" },
    ] } });
  }

  // From a key, or from keys.json and other mods as "ide-explorer.<name>".
  command(name, cx) {
    const ws = this.ws;
    if (!ws) return;
    const action = ACTIONS.find((a) => a.id === name);
    if (action?.creates) return this.begin(action.creates, cx);
    if (name === "collapse") return this.collapse();
    if (name === "refresh") {
      this.dueAt = 0;
      return this.refresh(cx);
    }
    const rows = this.visible(), at = rows.findIndex((r) => r.path === this.cursor), row = rows[at];
    if (name === "focus") {
      // Herdr sends it again when a popup over the tree closes: a name being typed (the
      // menu's "New File...") keeps the keyboard.
      if (this.naming) return this.input.focus();
      this.handle.focus();
      // Start on the file the editor shows, else at the top.
      if (!row) this.move(rows, rows.findIndex((r) => r.path === readOpen(ws.key).active));
    } else if (name === "open-side") {
      if (row && !row.entry.dir) setShared("ide.reveal", { key: ws.key, path: row.path, at: Date.now(), side: true });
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
    if (held.control && !held.platform && !held.alt && e.key === "enter" && !this.naming) this.command("open-side", cx);
    else if (held.platform || held.control || held.alt) return;
    else if (this.naming) {
      // Every other key in the row is the name's text.
      if (e.key !== "escape") return;
      this.naming = null;
      this.handle.focus();
    } else if (e.key === "escape") run("pane.go", { direction: "left" });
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
      .on_mouse_down("left", (e) => { this.pressed = entry.dir ? null : { path, x: e.position.x, y: e.position.y, out: false }; })
      .on_mouse_down("right", (_e, cx) => {
        cx.stop_propagation();
        this.cursor = path;
        this.menu(entry.dir);
        cx.notify();
      })
      .on_click((e, cx) => {
        this.handle.focus();
        this.cursor = path;
        // A double-click arrives as two clicks: the first previews, the second keeps.
        if (entry.dir) { if (e.click_count < 2) this.toggle(path, cx); }
        else if (e.modifiers.alt) this.command("open-side", cx);
        else this.openFile(path, e.click_count > 1);
        cx.notify();
      })
      .child(entry.dir ? svg(`mods/files/chevron-${open ? "down" : "right"}.svg`).size(11).flex_none().text_color(t.dim) : div().w(11).flex_none())
      .child(FileIcon(path, { dir: entry.dir, open }))
      .child(div().flex_1().min_w(0).truncate().text_color(mark ? colors[mark] : t.foreground).child(entry.name))
      .when(Boolean(mark), (el) => el.child(div().flex_none().text_size(11).text_color(colors[mark]).child(mark)))
      .when(entry.dir && this.touched.has(path), (el) => el.child(div().size(5).flex_none().rounded(3).bg(t.ansi3)));
  }

  // Where the row that names a new entry goes among `rows`: first in its folder for a
  // folder, after the folder's folders for a file.
  namingAt(rows) {
    const { kind, into } = this.naming, depth = into ? into.split("/").length : 0;
    let at = into ? rows.findIndex((row) => row.path === into) + 1 : 0;
    if (kind === "file") while (rows[at] && (rows[at].depth > depth || (rows[at].depth === depth && rows[at].entry.dir))) at++;
    return { at, depth };
  }

  namingRow(depth, t) {
    const { kind } = this.naming, folder = kind === "folder", problem = this.problem();
    return v_flex().id("naming").flex_none()
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation()) // a click in the name is not a click on the tree
      .child(h_flex().h(22).flex_none().pl(8 + depth * 12).pr(10).gap(6).items_center()
        .child(folder ? svg("mods/files/chevron-right.svg").size(11).flex_none().text_color(t.dim) : div().w(11).flex_none())
        .child(FileIcon(this.input.value().trim() || kind, { dir: folder }))
        .child(h_flex().flex_1().min_w(0).h(20).px(3).items_center().border_1().border_color(problem ? t.ansi1 : t.accent).bg(t.background)
          .child(Input.new(this.input).flex_1().min_w(0).h_full().text_size(13).text_color(t.foreground))))
      .when(Boolean(problem), (el) => el.child(div().flex_none().ml(31 + depth * 12).mr(10).px(5).py(3).border_1().border_color(t.ansi1).bg(t.background).text_size(12).child(problem ?? "")));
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
    this.focused = this.handle.is_focused();
    const naming = this.naming, note = this.error ?? (rows.length || naming ? null : this.busy ? "Loading files…" : ws ? "No files" : "No folder");
    const drawn = rows.map((row) => this.row(row, t, ws, active));
    if (naming) {
      const { at, depth } = this.namingAt(rows);
      drawn.splice(at, 0, this.namingRow(depth, t));
      if (naming.seek) this.scroll.scroll_to_item(at);
      naming.seek = false;
    }
    const action = ({ id, icon, tip }) => div().id(`action-${id}`).size(22).flex_none().flex().items_center().justify_center().rounded(5).cursor_pointer().tooltip(tip)
      .hover((s) => s.bg(t.hover))
      .on_click((_e, cx) => { this.command(id, cx); cx.notify(); })
      .child(svg(icon).size(15));
    return v_flex().id("ide-explorer").size_full().min_h(0).bg(t.chrome).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .border_1().border_color(naming ? t.accent : t.chrome).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle)
      .on_key_down((e, cx) => this.key(e, cx))
      .on_mouse_down("left", (_e, cx) => { this.handle.focus(); cx.notify(); })
      .on_window_mouse_move((e) => this.drag(e))
      .on_window_mouse_up("left", () => this.letGo())
      .child(h_flex().h(30).flex_none().pl(12).pr(6).gap(2).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(11).font_bold().child(title))
        // Shown only while the explorer has the keyboard, as in VS Code. The title gives way to them.
        .when(Boolean(ws) && (naming || this.focused), (el) => el.children(ACTIONS.map(action))))
      .child(v_flex().id("ide-explorer-tree").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
        // Under the rows: the folder itself.
        .on_mouse_down("right", (_e, cx) => { if (ws) { this.cursor = null; this.menu(true); cx.notify(); } })
        .children(drawn)
        .when(Boolean(note), (el) => el.child(div().px(12).py(6).text_size(12).text_color(this.error ? t.ansi1 : t.dim).child(note)))
        .when(Boolean(settings?.problem), (el) => el.child(div().px(12).py(6).text_size(11).text_color(t.ansi3).child(settings?.problem ?? "")))
        .when(this.limited, (el) => el.child(div().px(12).py(6).text_size(11).text_color(t.dim).child(`Showing at most ${PER_FOLDER} entries per folder, ${TOTAL} in all`))));
  }
}
