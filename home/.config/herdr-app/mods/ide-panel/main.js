// The IDE's bottom panel, under the editor: Problems and Ports for the folder in shared
// "ide.workspace" (ide-title decides it).
// Problems: there is no language server here, so they come from running the folder's own
// checks on demand (core.js: typecheck and lint scripts, go vet) and reading what they
// print. Opening one asks ide-editor for the file at that line through shared "ide.reveal".
// Ports: the programs listening on the workspace's machine, the workspace's own first.
// Keyboard, once focused (pane.go, a click, or the "focus" command): up/down or k/j move,
// enter or space opens a problem's file or a local port, escape goes back to the terminal.
// Commands: "focus", "problems", "ports" (show that tab), "check" (run the checks).
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle } from "gpui-base";
import { exec, readTextFile, theme, home, window, layout, shared, setShared, nextCommand, run, checking } from "herdr";
import { CHECK_FILES, checksFrom, parseFolders, parsePorts, parseProblems, placeOf } from "./core.js";
import { loadIcons, FileIcon } from "./icons.js";

const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const MAX_PROBLEMS = 500; // listed per check
const NOTE_LINES = 6; // of a failed check's output, when no problem could be read from it
const CHECK_TIMEOUT_MS = 600000; // the longest a program may run
const PORTS_LOCAL_MS = 5000, PORTS_REMOTE_MS = 20000;
const KEYS = { up: "up", k: "up", down: "down", j: "down", enter: "open", space: "open" };
const READ = ["--no-optional-locks", "-c", "core.fsmonitor=false"];
// Check files up to two folders down, skipping dependency trees.
const FIND = `find "$1" -maxdepth 3 \\( -name node_modules -o -name .venv -o -name vendor -o -name .git \\) -prune -o \\( ${CHECK_FILES.map((name) => `-name ${name}`).join(" -o ")} \\) -print0`;
// lsof where there is one (macOS, most Linux), else Linux's ss.
const LISTENING = "if command -v lsof >/dev/null 2>&1; then lsof -nP -iTCP -sTCP:LISTEN -F pcn 2>/dev/null; else ss -Hltnp 2>/dev/null; fi; true";
const FOLDERS = 'if command -v lsof >/dev/null 2>&1; then lsof -a -d cwd -p "$1" -Fpn 2>/dev/null; else for p in $(echo "$1" | tr , " "); do printf "p%s\\nn%s\\n" "$p" "$(readlink "/proc/$p/cwd" 2>/dev/null)"; done; fi; true';

const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);
const base = (path) => path.split("/").pop();

function find(node, id) {
  if (node?.id === id) return node;
  for (const child of node?.children ?? []) {
    const found = find(child, id);
    if (found) return found;
  }
  return null;
}

// Behind a closed IDE or a hidden panel there is nothing to keep fresh.
function onScreen() {
  const root = layout();
  return !find(root, "ide")?.hidden && !find(root, "panel")?.hidden;
}

async function detect(ws) {
  const r = await exec("sh", ["-c", FIND, "ide-panel", ws.root], { on: ws.on });
  // find exits nonzero for one unreadable folder and still lists the rest.
  const found = r.stdout.split("\0").filter(Boolean).map((path) => path.slice(ws.root.length + 1));
  if (!found.length && r.code !== 0 && r.stderr.trim()) throw new Error(`Cannot look for checks in ${ws.root}: ${r.stderr.trim()}`);
  const scripts = {};
  for (const path of found.filter((p) => base(p) === "package.json")) {
    // A package.json that can't be read has no scripts to run.
    try { scripts[path] = JSON.parse(await readTextFile(`${ws.root}/${path}`, { on: ws.on }) ?? "{}").scripts ?? {}; } catch { scripts[path] = {}; }
  }
  return checksFrom(found, scripts);
}

// Runs one check and fills in what it found: problems, or a note when it couldn't be run or read.
async function runCheck(ws, run) {
  const { check } = run, folder = check.dir ? `${ws.root}/${check.dir}` : ws.root;
  let r;
  try {
    r = await exec(check.command, check.args, { cwd: folder, on: ws.on, timeout: CHECK_TIMEOUT_MS });
  } catch (e) {
    run.failed = true;
    run.note = [`Could not run it (is ${check.command} installed${ws.on ? ` on ${ws.on}` : ""}, and done within 10 minutes?): ${e?.message ?? e}`];
    return;
  }
  const output = `${r.stdout}\n${r.stderr}`, found = parseProblems(output);
  // Runners print paths from wherever each package is: the folder's file list tells which file it was.
  const listed = found.length ? await exec("git", [...READ, "ls-files", "-co", "--exclude-standard", "-z"], { cwd: folder, on: ws.on }).catch(() => null) : null;
  const files = listed?.code === 0 ? listed.stdout.split("\0").filter(Boolean) : null;
  run.problems = found.slice(0, MAX_PROBLEMS).map((problem) => ({ ...problem, path: placeOf(problem.file, check.dir, folder, files) }));
  run.more = Math.max(0, found.length - MAX_PROBLEMS);
  run.failed = r.code !== 0;
  if (run.failed && !found.length) run.note = [`It exited with ${r.code} and printed no problem this panel can read. Its last lines:`, ...output.split("\n").map((line) => line.trimEnd()).filter(Boolean).slice(-NOTE_LINES)];
}

export default class IdePanel extends View {
  init(_props, cx) {
    this.shown = "problems";
    this.ws = null;
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    // workspace key -> { checks: null until looked for, runs, running, error }
    //   run: { id, check, state: "queued" | "running" | "done", problems, more, failed, note }
    this.results = new Map();
    this.clearPorts();
    this.cursor = null;
    if (checking()) return;
    loadIcons(cx);
    cx.timer.every(1000, (cx) => this.tick(cx));
    cx.spawn(async (cx) => { for (;;) { this.command(await nextCommand(), cx); cx.notify(); } });
  }

  clearPorts() {
    this.ports = null; // null until the first listing answers
    this.portsError = null; this.portsBusy = false; this.portsDueAt = 0;
  }

  enter(found, key, cx) {
    this.ws = found ? { root: found.root, on: found.on ?? null, key } : null;
    this.clearPorts();
    this.cursor = null;
    if (!this.ws || checking() || this.results.has(key)) return;
    const result = { checks: null, runs: [], running: false, error: null }, ws = this.ws;
    this.results.set(key, result);
    cx.spawn(async (cx) => {
      try { result.checks = await detect(ws); } catch (e) { result.error = String(e?.message ?? e); }
      cx.notify();
    });
  }

  tick(cx) {
    if (!this.ws || window()?.active === false || !onScreen()) return;
    if (Date.now() >= this.portsDueAt) this.listPorts(cx);
  }

  listPorts(cx) {
    const ws = this.ws;
    if (!ws || this.portsBusy || checking()) return;
    this.portsBusy = true;
    this.portsDueAt = Date.now() + (ws.on ? PORTS_REMOTE_MS : PORTS_LOCAL_MS);
    cx.spawn(async (cx) => {
      try {
        const listed = parsePorts((await exec("sh", ["-c", LISTENING], { on: ws.on })).stdout);
        const pids = [...new Set(listed.map((port) => port.pid).filter((pid) => pid !== null))];
        const folders = pids.length ? parseFolders((await exec("sh", ["-c", FOLDERS, "ide-panel", pids.join(",")], { on: ws.on })).stdout) : new Map();
        if (this.ws !== ws) return;
        this.ports = listed.map((port) => {
          const folder = folders.get(port.pid) ?? null;
          return { ...port, folder, here: folder !== null && (folder === ws.root || folder.startsWith(`${ws.root}/`)) };
        }).sort((a, b) => Number(b.here) - Number(a.here) || a.port - b.port);
        this.portsError = null;
      } catch (e) {
        if (this.ws === ws) this.portsError = `Cannot list the ports${ws.on ? ` on ${ws.on}` : ""}: ${e?.message ?? e}`;
      } finally {
        this.portsBusy = false;
        cx.notify();
      }
    });
  }

  // Looks for the folder's checks again and runs them one after another.
  check(cx) {
    const ws = this.ws, result = ws && this.results.get(ws.key);
    if (!result || result.running || checking()) return;
    result.running = true; result.error = null;
    cx.spawn(async (cx) => {
      try {
        result.checks = await detect(ws);
        result.runs = result.checks.map((check, id) => ({ id, check, state: "queued", problems: [], more: 0, failed: false, note: null }));
        for (const run of result.runs) {
          run.state = "running";
          cx.notify();
          await runCheck(ws, run);
          run.state = "done";
        }
      } catch (e) {
        result.error = String(e?.message ?? e);
      } finally {
        result.running = false;
        cx.notify();
      }
    });
  }

  // The rows on screen, top to bottom: what is drawn and what the keyboard walks.
  rows(result) {
    if (this.shown === "ports") return (this.ports ?? []).map((port) => ({ id: `port-${port.port}`, port }));
    const rows = [];
    for (const run of result?.runs ?? []) {
      rows.push({ id: `run-${run.id}`, run });
      const byFile = new Map();
      for (const problem of run.problems) {
        const file = problem.path ?? problem.file;
        if (!byFile.has(file)) byFile.set(file, []);
        byFile.get(file).push(problem);
      }
      for (const [file, problems] of byFile) {
        rows.push({ id: `file-${run.id}-${file}`, file, problems });
        problems.forEach((problem, i) => rows.push({ id: `problem-${run.id}-${file}-${i}`, problem }));
      }
    }
    return rows;
  }

  move(rows, index) {
    const at = Math.max(0, Math.min(rows.length - 1, index));
    if (!rows[at]) return;
    this.cursor = rows[at].id;
    this.scroll.scroll_to_item(at);
  }

  open(row, cx) {
    const ws = this.ws, problem = row.problem ?? row.problems?.[0];
    if (problem?.path) setShared("ide.reveal", { key: ws.key, path: problem.path, line: problem.line, column: problem.column, at: Date.now() });
    // A port on another machine is not reachable from this one's browser.
    else if (row.port && !ws.on) cx.open_url(`http://localhost:${row.port.port}`);
  }

  show(tab, cx) {
    this.shown = tab;
    this.cursor = null;
    if (tab === "ports") this.listPorts(cx);
  }

  // From a key, or from keys.json and other mods as "ide-panel.<name>".
  command(name, cx) {
    const ws = this.ws;
    if (name === "problems" || name === "ports") return this.show(name, cx);
    if (!ws) return;
    const rows = this.rows(this.results.get(ws.key)), at = rows.findIndex((row) => row.id === this.cursor);
    if (name === "focus") {
      this.handle.focus();
      if (at < 0) this.move(rows, 0);
    } else if (name === "check") this.check(cx);
    else if (name === "up") this.move(rows, at - 1);
    else if (name === "down") this.move(rows, at + 1);
    else if (name === "open" && rows[at]) this.open(rows[at], cx);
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

  row(row, t, ws) {
    const el = h_flex().id(`row-${row.id}`).h(22).flex_none().pr(12).gap(6).items_center()
      .when(row.id === this.cursor, (el) => el.bg(t.hover));
    const pick = (el, can) => el.when(can, (el) => el.cursor_pointer().hover((s) => s.bg(t.hover)))
      .on_click((_e, cx) => { this.handle.focus(); this.cursor = row.id; if (can) this.open(row, cx); cx.notify(); });
    if (row.run) {
      const { run } = row, count = run.problems.length + run.more;
      const [color, state] = run.state === "queued" ? [t.dim, "queued"]
        : run.state === "running" ? [t.ansi4, "running…"]
        : count ? [t.ansi1, `${count} ${count === 1 ? "problem" : "problems"}${run.more ? `, the first ${MAX_PROBLEMS} listed` : ""}`]
        : run.failed ? [t.ansi1, "failed"]
        : [t.ansi2, "passed"];
      return v_flex().flex_none()
        .child(pick(el.h(26).pl(12), false)
          .child(div().flex_none().font_semibold().child(run.check.label))
          .child(div().flex_none().text_size(12).text_color(t.dim).child(run.check.dir || base(ws.root)))
          .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(color).child(state)))
        .when(Boolean(run.note), (el) => el.children((run.note ?? []).map((line, i) => div().pl(28).pr(12).truncate().text_size(12).text_color(i ? t.dim : t.ansi3).child(line))));
    }
    if (row.problems) {
      const path = row.problems[0].path, parts = row.file.split("/"), name = parts.pop();
      return pick(el.pl(22), Boolean(path)).when(!path, (el) => el.tooltip("This path matches no single file in the folder, so it can't be opened"))
        .child(FileIcon(row.file))
        .child(div().flex_none().max_w(260).truncate().text_color(path ? t.foreground : t.muted).child(name))
        .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.dim).child(parts.join("/")))
        .child(div().flex_none().px(5).rounded(8).bg(t.raised).text_size(11).text_color(t.muted).child(String(row.problems.length)));
    }
    if (row.problem) {
      const { problem } = row;
      return pick(el.pl(44), Boolean(problem.path))
        .child(div().size(7).flex_none().rounded(4).bg(problem.severity === "warning" ? t.ansi3 : t.ansi1))
        .child(div().flex_1().min_w(0).truncate().child(problem.message))
        .child(div().flex_none().text_size(12).text_color(t.dim).child(`[Ln ${problem.line}, Col ${problem.column}]`));
    }
    const { port } = row;
    const folder = port.folder === null ? "" : port.here ? `./${port.folder.slice(ws.root.length + 1)}` : port.folder.startsWith(`${home()}/`) ? `~${port.folder.slice(home().length)}` : port.folder;
    return pick(el.h(24).pl(12).gap(12), !ws.on).when(!ws.on, (el) => el.tooltip(`Open http://localhost:${port.port}`))
      .child(div().w(52).flex_none().text_color(port.here ? t.accent : t.muted).child(String(port.port)))
      .child(div().w(150).flex_none().truncate().text_color(port.here ? t.foreground : t.muted).child(port.command ?? "another user's program"))
      .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.dim).child(folder))
      .child(div().flex_none().text_size(12).text_color(t.dim).child(port.hosts.join(", ")))
      .when(port.pid !== null, (el) => el.child(div().w(70).flex_none().text_right().text_size(12).text_color(t.dim).child(`pid ${port.pid}`)));
  }

  // What to say in place of rows, or null.
  note(result, rows) {
    const ws = this.ws;
    if (!ws) return "No folder";
    if (this.shown === "ports") return this.portsError ?? (this.ports === null ? "Looking for listening programs…" : rows.length ? null : `No program is listening on a port${ws.on ? ` on ${ws.on}` : ""}.`);
    if (result?.error) return result.error;
    if (!result || result.checks === null) return "Looking for this folder's checks…";
    if (result.runs.length) return null;
    if (!result.checks.length) return "There is no language server here, so problems come from a folder's own checks, and this one has none: a package.json with a typecheck or lint script, or a go.mod.";
    return `There is no language server here, so problems come from this folder's own checks. Run them to list what they report: ${result.checks.map((check) => `${check.label}${check.dir ? ` in ${check.dir}` : ""}`).join(", ")}.`;
  }

  render(cx) {
    const found = shared("ide.workspace") ?? null, key = found ? workspaceKey(found) : null;
    if (key !== (this.ws?.key ?? null)) this.enter(found, key, cx);
    const t = theme(), ws = this.ws, result = ws ? this.results.get(ws.key) : null;
    const rows = ws ? this.rows(result) : [], note = this.note(result, rows);
    const problems = (result?.runs ?? []).reduce((sum, run) => sum + run.problems.length + run.more, 0);
    const here = (this.ports ?? []).filter((port) => port.here).length;
    const running = result?.runs.find((run) => run.state === "running");
    const tab = (id, label, count) => h_flex().id(`tab-${id}`).h_full().px(10).gap(6).items_center().cursor_pointer().text_size(12)
      .border_b(1).border_color(this.shown === id ? t.foreground : t.background)
      .text_color(this.shown === id ? t.foreground : t.dim).hover((s) => s.text_color(t.foreground))
      .on_click((_e, cx) => { this.show(id, cx); cx.notify(); })
      .child(label)
      .when(count > 0, (el) => el.child(div().flex_none().px(5).rounded(8).bg(t.accent).text_size(11).text_color(t.accent_foreground).child(String(count))));
    const button = (id, tip, action, child) => h_flex().id(id).h(22).px(6).gap(5).flex_none().items_center().rounded(5).cursor_pointer()
      .text_size(12).text_color(t.muted).hover((s) => s.bg(t.hover).text_color(t.foreground)).tooltip(tip)
      .on_click((_e, cx) => { action(cx); cx.notify(); })
      .children(child);
    return v_flex().id("ide-panel").size_full().min_h(0).bg(t.background).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .border_1().border_color(t.background).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle)
      .on_key_down((e, cx) => this.key(e, cx))
      .on_mouse_down("left", () => this.handle.focus())
      .child(h_flex().h(32).flex_none().px(6).gap(2).items_center()
        .child(tab("problems", "Problems", problems))
        .child(tab("ports", "Ports", here))
        .child(div().flex_1())
        .when(this.shown === "problems" && Boolean(result?.checks?.length), (el) => el.child(result.running
          ? div().flex_none().px(6).text_size(12).text_color(t.dim).child(running ? `Running ${running.check.label}…` : "Looking for checks…")
          : button("run-checks", "Run this folder's typecheck, lint and vet", (cx) => this.check(cx), [svg("mods/workspace-chrome/circle-check.svg").size(13), div().child(result.runs.length ? "Run again" : "Run checks")])))
        .child(button("close-panel", "Hide the panel", () => run("layout.hide", { id: "panel" }), [svg("mods/pane/close.svg").size(11)])))
      .child(v_flex().id("ide-panel-rows").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
        .children(rows.map((row) => this.row(row, t, ws)))
        .when(Boolean(note), (el) => el.child(div().px(12).py(6).text_size(12).text_color(this.portsError && this.shown === "ports" || result?.error && this.shown === "problems" ? t.ansi1 : t.dim).child(note ?? ""))));
  }
}
