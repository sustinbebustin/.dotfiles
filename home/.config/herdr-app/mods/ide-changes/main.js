// The IDE side panel's source control: every git repo at or under the folder in shared
// "ide.workspace", each with its branch and uncommitted files. A folder that is not a repo
// itself but holds several (a meta workspace's working copy) lists them all; a folder with
// none inside falls back to the repo it sits in. Opening a file shows its diff in ide-editor;
// a new file has none, and opens as the file it is.
// Mouse: click previews it, double-click opens it in a tab that stays.
// Keyboard, once focused: up/down or k/j move, left/right or h/l fold and unfold a repo,
// space previews a file and stays, enter opens it and moves to the editor, escape goes back
// to the terminal.
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle } from "gpui-base";
import { exec, watchFolder, theme, window, layout, shared, setShared, nextCommand, run, checking } from "herdr";
import { loadIcons, FileIcon } from "./icons.js";

const PER_REPO = 500;
const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const POLL_MS = 10000, SETTLE_MS = 300;
const MAX_TABS = 12, MAX_WORKSPACES = 30;
const KEYS = { up: "up", k: "up", down: "down", j: "down", left: "left", h: "left", right: "right", l: "right", space: "open", enter: "edit" };
// Reads write nothing under .git, so the folder watch doesn't see its own status.
const READ = ["--no-optional-locks", "-c", "core.fsmonitor=false"];
// Repos up to two folders down, skipping dependency trees. A .git file (worktree, submodule) counts.
const FIND = 'find "$1" -maxdepth 3 \\( -name node_modules -o -name .venv -o -name vendor \\) -prune -o -name .git -print0 -prune';

// The tabs of the editor group that has, or last had, the keyboard, shared by ide-explorer,
// ide-changes and ide-editor:
//   "ide.open": { [workspaceKey]: { tabs: [Tab], active: Tab id or null } }
//   Tab: { id, kind: "file", path }             path from the workspace root; id is the path
//        { id, kind: "diff", repo, path }        repo: its absolute folder; path: from there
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

// A path from the workspace root, the way a file tab names it: with ".." for each folder to
// leave, when the repo is the one around the workspace.
function fromRoot(root, path) {
  const here = root.split("/"), there = path.split("/");
  let shared = 0;
  while (shared < here.length && shared < there.length && here[shared] === there[shared]) shared++;
  return [...here.slice(shared).map(() => ".."), ...there.slice(shared)].join("/");
}

// The tab a changed file opens in: its diff, or the file itself when it is new.
function tabOf(ws, repo, file) {
  if (file.status !== "A") return { id: `diff:${repo.dir}:${file.path}`, kind: "diff", repo: repo.dir, path: file.path };
  const path = fromRoot(ws.root, `${repo.dir}/${file.path}`);
  return { id: path, kind: "file", path };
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
  return !find(root, "ide")?.hidden && !find(root, "side")?.hidden && find(root, "side-body")?.active === "changes";
}

async function repoFolders(ws) {
  const found = await exec("sh", ["-c", FIND, "ide-changes", ws.root], { on: ws.on });
  // find exits nonzero for one unreadable folder and still lists the rest.
  const inside = found.stdout.split("\0").filter(Boolean).map((git) => git.slice(0, -"/.git".length)).sort();
  if (inside.length) return inside;
  if (found.code !== 0 && found.stderr.trim()) throw new Error(`Cannot look for repos in ${ws.root}: ${found.stderr.trim()}`);
  const top = await exec("git", ["rev-parse", "--show-toplevel"], { cwd: ws.root, on: ws.on });
  return top.code === 0 ? [top.stdout.trim()] : [];
}

async function repoStatus(dir, ws) {
  const name = dir === ws.root || !dir.startsWith(`${ws.root}/`) ? dir.split("/").pop() : dir.slice(ws.root.length + 1);
  const r = await exec("git", [...READ, "status", "--porcelain=v1", "-b", "-z", "--no-renames", "--untracked-files=all"], { cwd: dir, on: ws.on });
  if (r.code !== 0) return { dir, name, branch: null, files: [], more: 0, problem: r.stderr.trim() || "git status failed" };
  // An untracked folder is a repo of its own, which git does not look into: it has its own list.
  const entries = r.stdout.split("\0").filter((entry) => entry && !entry.endsWith("/"));
  // "## main...origin/main [ahead 1]", "## No commits yet on main", "## HEAD (no branch)"
  const head = entries[0]?.startsWith("## ") ? entries.shift().slice(3) : "";
  const files = entries.slice(0, PER_REPO).map((entry) => {
    const xy = entry.slice(0, 2);
    const conflict = xy.includes("U") || xy === "AA" || xy === "DD";
    // "A": new, whether untracked ("??") or added to the index.
    return { path: entry.slice(3), status: conflict ? "U" : xy.includes("D") ? "D" : xy === "??" || xy.includes("A") ? "A" : "M" };
  });
  return { dir, name, branch: head.replace(/^No commits yet on /, "").split("...")[0], files, more: Math.max(0, entries.length - PER_REPO), problem: null };
}

export default class IdeChanges extends View {
  init(_props, cx) {
    this.folded = new Set(); // repo folders folded shut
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
    this.repos = null; // null until the first scan answers
    this.cursor = null; this.error = null; this.busy = false; this.dueAt = 0;
  }

  enter(found, cx) {
    this.watch?.cancel();
    this.clear();
    this.ws = found ? { root: found.root, on: found.on ?? null, key: workspaceKey(found) } : null;
    if (this.ws && !checking()) this.follow(this.ws, cx);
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

  refresh(cx) {
    const ws = this.ws;
    if (!ws || this.busy || checking()) return;
    this.busy = true;
    this.dueAt = Infinity; // a change seen while scanning pulls it back in
    const started = Date.now();
    cx.spawn(async (cx) => {
      try {
        const repos = await Promise.all((await repoFolders(ws)).map((dir) => repoStatus(dir, ws)));
        if (this.ws !== ws) return;
        this.repos = repos; this.error = null;
      } catch (e) {
        if (this.ws === ws) this.error = String(e);
      } finally {
        if (this.ws === ws) {
          this.busy = false;
          // A slow scan (huge repos, a far machine) rests five times as long as it took.
          const took = Date.now() - started, rest = took < 500 ? 0 : Math.min(60000, 5 * took);
          this.dueAt = Math.max(Date.now() + rest, Math.min(this.dueAt, Date.now() + POLL_MS));
          cx.notify();
        }
      }
    });
  }

  // The rows on screen, top to bottom: what is drawn and what the keyboard walks.
  visible() {
    const rows = [];
    for (const repo of this.repos ?? []) {
      const open = !this.folded.has(repo.dir);
      rows.push({ id: `repo:${repo.dir}`, repo, open });
      if (open) for (const file of repo.files) rows.push({ id: tabOf(this.ws, repo, file).id, repo, file });
    }
    return rows;
  }

  move(rows, index) {
    const at = Math.max(0, Math.min(rows.length - 1, index));
    if (!rows[at]) return;
    this.cursor = rows[at].id;
    this.scroll.scroll_to_item(at);
  }

  fold(repo, shut) {
    if (shut) this.folded.add(repo.dir);
    else this.folded.delete(repo.dir);
  }

  // From a key, or from keys.json and other mods as "ide-changes.<name>".
  command(name) {
    const ws = this.ws;
    if (!ws) return;
    const rows = this.visible(), at = rows.findIndex((r) => r.id === this.cursor), row = rows[at];
    if (name === "focus") {
      this.handle.focus();
      if (!row) this.move(rows, 0);
    } else if (name === "up") this.move(rows, at - 1);
    else if (name === "down") this.move(rows, at + 1);
    else if (name === "left" && row) {
      if (row.file) this.move(rows, rows.findIndex((r) => r.id === `repo:${row.repo.dir}`));
      else this.fold(row.repo, true);
    } else if (name === "right" && row && !row.file) {
      if (row.open) this.move(rows, at + 1);
      else this.fold(row.repo, false);
    } else if ((name === "open" || name === "edit") && row) {
      if (!row.file) this.fold(row.repo, row.open);
      else {
        openTab(ws.key, tabOf(ws, row.repo, row.file), name === "edit");
        if (name === "edit") run("ide-editor.focus");
      }
    }
  }

  key(e, cx) {
    const held = e.modifiers;
    if (held.platform || held.control || held.alt) return;
    if (e.key === "escape") run("pane.go", { direction: "left" });
    else if (KEYS[e.key]) this.command(KEYS[e.key]);
    else return;
    cx.stop_propagation();
    cx.notify();
  }

  row({ id, repo, file, open }, t, ws, active) {
    const base = h_flex().id(`row-${id}`).flex_none().pr(10).gap(6).items_center().cursor_pointer()
      .when(id === active, (el) => el.bg(t.selected))
      .when(id === this.cursor, (el) => el.bg(t.hover))
      .hover((s) => s.bg(t.hover));
    const pick = (act) => (e, cx) => { this.handle.focus(); this.cursor = id; act(e); cx.notify(); };
    if (!file) {
      const count = repo.files.length + repo.more;
      return base.h(26).pl(8).on_click(pick(() => this.fold(repo, open)))
        .child(svg(`mods/files/chevron-${open ? "down" : "right"}.svg`).size(11).flex_none().text_color(t.dim))
        .child(div().flex_none().max_w(160).truncate().font_semibold().child(repo.name))
        .child(repo.problem
          ? div().flex_1().min_w(0).truncate().text_size(12).text_color(t.ansi1).child(repo.problem)
          : h_flex().flex_1().min_w(0).gap(4).items_center().text_size(12).text_color(t.dim)
            .child(svg("mods/workspace-chrome/branch.svg").size(11).flex_none())
            .child(div().min_w(0).truncate().child(repo.branch)))
        .when(count > 0, (el) => el.child(div().flex_none().px(5).rounded(8).bg(t.raised).text_size(11).text_color(t.muted).child(`${count}${repo.more ? "+" : ""}`)));
    }
    const colors = { A: t.ansi2, M: t.ansi3, D: t.ansi1, U: t.ansi1 };
    const parts = file.path.split("/"), name = parts.pop();
    return base.h(22).pl(26).drag_paths([`${repo.dir}/${file.path}`], { on: ws.on })
      // A double-click arrives as two clicks: the first previews, the second keeps.
      .on_click(pick((e) => openTab(ws.key, tabOf(ws, repo, file), e.click_count > 1)))
      .child(FileIcon(file.path))
      .child(div().flex_none().max_w(180).truncate().text_color(colors[file.status]).child(name))
      .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.dim).child(parts.join("/")))
      .child(div().flex_none().text_size(11).text_color(colors[file.status]).child(file.status));
  }

  render(cx) {
    const found = shared("ide.workspace") ?? null;
    if ((found ? workspaceKey(found) : null) !== (this.ws?.key ?? null)) this.enter(found, cx);
    // Nothing is scanned while hidden: the first look, and each return, starts one.
    if (this.ws && onScreen() && Date.now() >= this.dueAt) this.refresh(cx);
    const t = theme(), ws = this.ws;
    const rows = ws ? this.visible() : [], active = ws ? readOpen(ws.key).active : null;
    const note = this.error ?? (this.repos?.length ? null : !ws ? "No folder" : this.repos ? "No git repository in or around this folder" : "Looking for repositories…");
    return v_flex().id("ide-changes").size_full().min_h(0).bg(t.chrome).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .border_1().border_color(t.chrome).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle)
      .on_key_down((e, cx) => this.key(e, cx))
      .on_mouse_down("left", () => this.handle.focus())
      .child(h_flex().h(30).flex_none().px(12).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(11).font_bold().child("SOURCE CONTROL")))
      .child(v_flex().id("ide-changes-list").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
        .children(rows.map((row) => this.row(row, t, ws, active)))
        .when(Boolean(note), (el) => el.child(div().px(12).py(6).text_size(12).text_color(this.error ? t.ansi1 : t.dim).child(note))));
  }
}
