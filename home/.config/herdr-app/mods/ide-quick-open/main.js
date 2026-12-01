// Quick open (cmd-p in the ide layout): go to a file of the folder in shared "ide.workspace"
// by typing part of its name (rank.js). "name:42" also goes to that line, ":42" to a line
// of the file the editor shows. The files come from ripgrep, so .gitignore applies, minus
// what shared "ide.settings" says to skip. With nothing typed, the open tabs come first.
// Enter asks ide-editor for the file through shared "ide.reveal"; escape leaves.
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, InputState, Input } from "gpui-base";
import { exec, theme, props, run, closeOverlay, shared, setShared, checking } from "herdr";
import { parseQuery, prepare, match, wordsOf, best } from "./rank.js";
import { loadIcons, FileIcon } from "./icons.js";

const SHOWN = 14, ROW = 22; // rows on screen, and their height
const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const LIMIT = 60; // matches kept: more than that is a query to narrow, not a list to read
const SLICE = 2000; // paths ranked between two frames, so typing never waits on a big folder
const MAX_BYTES = 4000000; // of file names read
const LIST = `rg --files --hidden -0 "$@" . | head -c ${MAX_BYTES}`;

const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);

// The name cut where matched letters start and stop: [{ text, hit }].
function pieces(path, from, positions) {
  const hits = new Set(positions), out = [];
  for (let i = from; i < path.length; i++) {
    const hit = hits.has(i), last = out[out.length - 1];
    if (last?.hit === hit) last.text += path[i];
    else out.push({ text: path[i], hit });
  }
  return out;
}

export default class IdeQuickOpen extends View {
  init(_props, cx) {
    const ws = shared("ide.workspace") ?? null;
    this.ws = ws ? { root: ws.root, on: ws.on ?? null, key: workspaceKey(ws) } : null;
    this.items = null; // null until the folder is listed
    this.cut = false; // the folder has more files than were read
    this.problem = null;
    this.results = []; // [{ item, positions }]
    this.place = { line: null, column: 1 };
    this.at = 0; this.top = 0; this.generation = 0;
    this.handle = cx.focus_handle();
    this.input = InputState.new({ placeholder: "Go to a file: part of its name, name:line, or :line" });
    this.input.on("change", (_e, cx) => this.rank(cx));
    this.input.on("submit", () => this.go(this.results[this.at]));
    this.input.focus();
    // The overlay takes the keyboard as it opens: take it back once it has.
    cx.timer.after(300, () => this.input.focus());
    if (checking()) return;
    loadIcons(cx);
    this.results = this.recent();
    if (this.ws) this.list(this.ws, cx);
  }

  list(ws, cx) {
    const settings = shared("ide.settings");
    const ignore = (settings?.key === ws.key ? settings.ignore : null) ?? ["**/.git"];
    cx.spawn(async (cx) => {
      try {
        const r = await exec("sh", ["-c", LIST, "ide-quick-open", ...ignore.flatMap((line) => ["-g", `!${line}`])], { cwd: ws.root, on: ws.on });
        const names = r.stdout.split("\0");
        this.cut = r.stdout.length >= MAX_BYTES;
        // The read ends on a name's NUL, or in the middle of one that was cut off.
        names.pop();
        if (!names.length && r.stderr.trim()) this.problem = `Cannot list the files in ${ws.root}${ws.on ? ` on ${ws.on}` : ""} (is ripgrep installed there?): ${r.stderr.trim()}`;
        this.items = prepare(names.map((name) => name.replace(/^\.\//, "")).sort());
      } catch (e) {
        this.items = [];
        this.problem = `Cannot list the files in ${ws.root}: ${e?.message ?? e}`;
      }
      this.rank(cx);
    });
  }

  // With nothing typed: the open tabs, the shown one last, then the folder's first files.
  recent() {
    if (!this.ws) return [];
    const open = shared("ide.open")?.[this.ws.key], tabs = (open?.tabs ?? []).filter((tab) => tab?.kind === "file" && tab.path);
    const first = [...tabs.filter((tab) => tab.id !== open?.active), ...tabs.filter((tab) => tab.id === open?.active)].map((tab) => tab.path);
    const rest = (this.items ?? []).filter((item) => !first.includes(item.path)).slice(0, LIMIT - first.length);
    return [...prepare(first), ...rest].map((item) => ({ item, positions: [] }));
  }

  rank(cx) {
    const generation = ++this.generation, { text, line, column } = parseQuery(this.input.value());
    const words = wordsOf(text), items = this.items ?? [];
    const show = (results) => {
      this.results = results; this.place = { line, column };
      this.at = 0; this.top = 0;
      cx.notify();
    };
    if (!words.length) {
      // ":42" alone is a line of the file the editor shows.
      const shown = this.ws && shared("ide.open")?.[this.ws.key]?.active;
      return show(line === null ? this.recent() : this.recent().filter((row) => row.item.path === shown));
    }
    cx.spawn(async (cx) => {
      const scored = [];
      for (let from = 0; from < items.length; from += SLICE) {
        for (const item of items.slice(from, from + SLICE)) {
          const found = match(item, words);
          if (found) scored.push({ item, ...found });
        }
        await cx.sleep(1);
        if (generation !== this.generation) return; // typed on: a newer ranking is running
      }
      show(best(scored, LIMIT));
    });
  }

  close() {
    closeOverlay(props().overlay);
  }

  go(row) {
    if (!row || !this.ws) return;
    const { line, column } = this.place;
    this.close();
    // The editor only hears a reveal while it is on screen.
    run("layout.show", { id: "ide" });
    setShared("ide.reveal", { key: this.ws.key, path: row.item.path, at: Date.now(), ...(line === null ? {} : { line, column }) });
  }

  move(by) {
    const count = this.results.length;
    if (!count) return;
    this.at = (this.at + by + count) % count;
    this.top = Math.max(Math.min(this.top, this.at), this.at - SHOWN + 1);
  }

  key(e, cx) {
    const held = e.modifiers;
    if (e.key === "escape") this.close();
    else if (e.key === "down" || (held.control && e.key === "n")) this.move(1);
    else if (e.key === "up" || (held.control && e.key === "p")) this.move(-1);
    else return;
    cx.stop_propagation();
    cx.notify();
  }

  row({ item, positions }, index, t) {
    const folder = item.path.slice(0, Math.max(0, item.nameAt - 1));
    return h_flex().id(`file-${index}`).h(ROW).flex_none().mx(4).px(8).gap(8).items_center().rounded(5).cursor_pointer()
      .when(index === this.at, (el) => el.bg(t.selected))
      .hover((s) => s.bg(t.hover))
      .on_click(() => this.go(this.results[index]))
      .child(FileIcon(item.path))
      .child(h_flex().flex_none().max_w(360).overflow_hidden().children(pieces(item.path, item.nameAt, positions).map((piece) => div().flex_none().when(piece.hit, (el) => el.text_color(t.accent).font_semibold()).child(piece.text))))
      .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.dim).child(folder))
      .when(index === this.at && this.place.line !== null, (el) => el.child(div().flex_none().text_size(12).text_color(t.muted).child(`line ${this.place.line}`)));
  }

  render() {
    const t = theme(), count = this.results.length, total = this.items?.length ?? 0;
    const shown = this.results.slice(this.top, this.top + SHOWN);
    const note = this.problem ?? (!this.ws ? "No folder yet: focus a terminal first."
      : this.items === null ? "Listing files…"
      : !count ? (this.place.line !== null && !wordsOf(parseQuery(this.input.value()).text).length ? "No file is shown in the editor to go to a line of." : "No file matches.")
      : `${total} files${this.cut ? ", and more that were not read" : ""}${count === LIMIT ? `, the best ${LIMIT} shown` : ""}`);
    return v_flex().id("ide-quick-open").track_focus(this.handle).w_full().min_h(0).p(10).gap(8).bg(t.popover).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .on_key_down((e, cx) => this.key(e, cx))
      .child(h_flex().h(34).flex_none().mx(4).px(10).gap(8).items_center().rounded(7).border_1().border_color(t.accent).bg(t.background)
        .child(svg("mods/workspace-chrome/search.svg").size(14).flex_none().text_color(t.dim))
        .child(Input.new(this.input).flex_1().h_full().text_size(13).text_color(t.foreground)))
      .child(v_flex().id("ide-quick-open-files").h(Math.min(SHOWN, Math.max(1, count)) * ROW).flex_none().overflow_hidden()
        .on_scroll_wheel((e, cx) => {
          this.top = Math.max(0, Math.min(Math.max(0, count - SHOWN), this.top - Math.round(e.delta.y / ROW)));
          // The selection follows the wheel, so the next key doesn't jump back to it.
          this.at = Math.max(this.top, Math.min(this.top + SHOWN - 1, this.at));
          cx.notify();
        })
        .children(shown.map((row, i) => this.row(row, this.top + i, t))))
      .child(h_flex().flex_none().mx(4).px(8).gap(12).items_center().text_size(11).text_color(this.problem ? t.ansi1 : t.dim)
        .child(div().flex_1().min_w(0).truncate().child(note))
        .child(div().flex_none().child("↵ open   esc close")));
  }
}
