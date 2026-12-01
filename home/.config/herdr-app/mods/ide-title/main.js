// The IDE column's title bar: the shown space and its machine, with the window's few buttons.
// It is the one IDE mod that is always on screen, so it also decides what the others show
// and publishes it as shared state they only read:
//   "ide.workspace": { root, on }   the IDE's folder (on: its machine, null here)
//   "ide.settings": { key, exclude, ignore, autoSave, autoSaveDelay, fontFamily, fontSize, lineHeight, problem }
//       that folder's VS Code settings (vscode.js); key: the workspace they were read for
import { View, div, svg } from "gpui-kit";
import { h_flex } from "gpui-base";
import { spaces, panes, focused, run, theme, home, window, readTextFile, shared, setShared, checking } from "herdr";
import { settingsFrom } from "./vscode.js";

// The user's own settings (macOS paths): Cursor's, else VS Code's.
const USER_SETTINGS = [
  { name: "Cursor's settings.json", path: "Library/Application Support/Cursor/User/settings.json" },
  { name: "VS Code's settings.json", path: "Library/Application Support/Code/User/settings.json" },
];
const LOCAL_MS = 5000, REMOTE_MS = 30000;
const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's

const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);

// The focused terminal's folder, or null while the keyboard is somewhere without one
// (an IDE mod, a mod pane, a terminal that hasn't reported its folder yet).
function terminalFolder(space) {
  const f = focused();
  if (f?.pane) {
    const cwd = panes().find((p) => p.pane === f.pane)?.cwd;
    return cwd ? { root: cwd, on: space.machine ?? null } : null;
  }
  // A layout terminal block has no pane: its machine is in its address.
  if (f?.terminal && f.cwd) return { root: f.cwd, on: f.terminal.includes("/") ? f.terminal.split("/")[0] : null };
  return null;
}

async function userSettings() {
  for (const { name, path } of USER_SETTINGS) {
    const text = await readTextFile(`${home()}/${path}`).catch(() => null);
    if (text !== null) return { name, text };
  }
  return { name: "settings.json", text: null };
}

export default class IdeTitle extends View {
  init(_props, cx) {
    this.last = new Map(); // space id -> the folder its terminal was last seen in
    this.reading = false;
    this.dueAt = 0;
    if (checking()) return;
    cx.timer.every(1000, (cx) => { if (window()?.active !== false && Date.now() >= this.dueAt) this.readSettings(cx); });
  }

  // Moving the keyboard into the IDE must not move the IDE: without a terminal folder
  // the space keeps the one it showed last, else where its new terminals start.
  workspace(space) {
    if (!space) return null;
    const now = terminalFolder(space);
    if (now) this.last.set(space.id, now);
    return now ?? this.last.get(space.id) ?? (space.folder ? { root: space.folder, on: space.machine ?? null } : null);
  }

  publish(cx, space) {
    if (checking()) return;
    const next = this.workspace(space), now = shared("ide.workspace") ?? null;
    if (JSON.stringify(next) === JSON.stringify(now)) return;
    // Shared state re-renders every mod: set it from a task, not from inside this render.
    cx.spawn(async (cx) => {
      setShared("ide.workspace", next);
      this.dueAt = 0;
      this.readSettings(cx);
    });
  }

  // Rereads both settings files for the shown workspace: an edit to either shows within seconds.
  readSettings(cx) {
    const ws = shared("ide.workspace") ?? null;
    if (!ws || this.reading) return;
    this.reading = true;
    this.dueAt = Date.now() + (ws.on ? REMOTE_MS : LOCAL_MS);
    cx.spawn(async () => {
      try {
        const [user, own] = await Promise.all([userSettings(), readTextFile(`${ws.root}/.vscode/settings.json`, { on: ws.on }).catch(() => null)]);
        const next = { key: workspaceKey(ws), ...settingsFrom([user, { name: ".vscode/settings.json", text: own }]) };
        if (JSON.stringify(next) !== JSON.stringify(shared("ide.settings") ?? null)) setShared("ide.settings", next);
      } finally {
        this.reading = false;
      }
    });
  }

  render(cx) {
    const t = theme();
    const space = spaces().find((s) => s.active);
    this.publish(cx, space);
    const title = space ? `${space.name}${space.machine ? ` [SSH: ${space.machine}]` : ""}` : "No space";
    const button = (id, icon, tip, action) => div().id(id).size(24).flex_none().flex().items_center().justify_center().rounded(5)
      .text_color(t.dim).hover((s) => s.bg(t.hover).text_color(t.foreground)).tooltip(tip)
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation()).on_click(action)
      .child(svg(`mods/workspace-chrome/${icon}.svg`).size(14));
    return h_flex().size_full().min_w(0).px(8).gap(8).items_center().bg(t.background).border_b(1).border_color(t.border)
      .child(h_flex().flex_1().min_w(0).items_center()
        .child(button("toggle-side", "panel-left", "Toggle the side panel", () => run("layout.toggle", { id: "side" }))))
      .child(div().flex_none().max_w(480).truncate().font_family(UI_FONT).text_size(13).text_color(t.muted).child(title))
      .child(h_flex().flex_1().min_w(0).gap(2).items_center().justify_end()
        .child(button("toggle-panel", "panel-bottom", "Toggle the bottom panel", () => run("layout.toggle", { id: "panel" })))
        .child(button("find", "search", "Find a space or tab", () => run("mod.open", { name: "picker" })))
        .child(button("settings", "settings", "Settings", () => run("app.settings"))));
  }
}
