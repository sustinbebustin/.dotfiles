// The IDE side panel's search: text across the folder in shared "ide.workspace", by ripgrep
// (core.js), so .gitignore applies, minus what shared "ide.settings" says to skip.
// It searches as you type; enter searches at once. Results are a snapshot: enter again to
// refresh them. Opening one asks ide-editor for the file at that line ("ide.reveal").
// Mouse: click previews a match, double-click opens it in a tab that stays.
// Keyboard: in the box, down moves into the results. There, up/down or k/j move (up from
// the first goes back to the box), left/right or h/l fold and unfold a file, space previews
// a match and stays, enter opens it and moves to the editor. Escape goes back to the terminal.
// Commands: "focus" (the box), and "up", "down", "left", "right", "open", "edit".
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle, InputState, Input } from "gpui-base";
import { exec, theme, shared, setShared, nextCommand, run, checking } from "herdr";
import { rgArgs, parseMatches, byFile, mark } from "./core.js";
import { loadIcons, FileIcon } from "./icons.js";

const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's
const MIN_QUERY = 2; // one letter matches nearly every line
const WAIT_MS = 300; // after the last keystroke
const MAX_MATCHES = 1000; // lines listed
const MAX_BYTES = 2000000; // of ripgrep's output read
const SEARCH = `rg "$@" | head -c ${MAX_BYTES}`;
const KEYS = { up: "up", k: "up", down: "down", j: "down", left: "left", h: "left", right: "right", l: "right", space: "open", enter: "edit" };
const OPTIONS = [
  { id: "matchCase", label: "Aa", tip: "Match case" },
  { id: "word", label: "ab", tip: "Match whole word" },
  { id: "regex", label: ".*", tip: "Use a regular expression" },
];

const workspaceKey = (ws) => JSON.stringify([ws.on ?? null, ws.root]);

export default class IdeSearch extends View {
  init(_props, cx) {
    this.ws = null;
    this.options = { matchCase: false, word: false, regex: false };
    this.results = null; // { files: [{ path, matches: [{ line, shown }] }], count, more } once a search answered
    this.problem = null;
    this.busy = false;
    this.generation = 0;
    this.folded = new Set(); // paths folded shut
    this.cursor = null;
    this.typing = false; // the box holds the keyboard
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    this.input = InputState.new({ placeholder: "Search" });
    this.input.on("change", (_e, cx) => this.search(cx, true));
    this.input.on("submit", (_e, cx) => this.search(cx, false));
    this.input.on("focus", (_e, cx) => { this.typing = true; cx.notify(); });
    this.input.on("blur", (_e, cx) => { this.typing = false; cx.notify(); });
    if (checking()) return;
    loadIcons(cx);
    cx.spawn(async (cx) => { for (;;) { this.command(await nextCommand(), cx); cx.notify(); } });
  }

  // `wait`: typing, so hold on until it pauses.
  search(cx, wait) {
    const generation = ++this.generation, ws = this.ws, query = this.input.value(), options = { ...this.options };
    if (!ws || query.trim().length < MIN_QUERY || checking()) {
      this.results = null; this.problem = null; this.busy = false;
      cx.notify();
      return;
    }
    const settings = shared("ide.settings"), ignore = (settings?.key === ws.key ? settings.ignore : null) ?? ["**/.git"];
    cx.spawn(async (cx) => {
      if (wait) {
        await cx.sleep(WAIT_MS);
        if (generation !== this.generation) return;
      }
      this.busy = true;
      cx.notify();
      try {
        const r = await exec("sh", ["-c", SEARCH, "ide-search", ...rgArgs(query, options, ignore)], { cwd: ws.root, on: ws.on });
        if (generation !== this.generation) return;
        const cut = r.stdout.length >= MAX_BYTES, all = parseMatches(r.stdout, cut);
        // ripgrep explains a pattern it can't read, or its own absence, on stderr.
        this.problem = !all.length && r.stderr.trim() ? r.stderr.trim().split("\n").slice(0, 4).join(" ") : null;
        const listed = all.slice(0, MAX_MATCHES).map(({ path, line, text }) => ({ path, line, shown: mark(text, query, options) }));
        this.results = { files: byFile(listed), count: listed.length, more: cut || all.length > MAX_MATCHES };
        this.cursor = null;
      } catch (e) {
        if (generation !== this.generation) return;
        this.results = null;
        this.problem = `Cannot search ${ws.root}${ws.on ? ` on ${ws.on}` : ""}: ${e?.message ?? e}`;
      } finally {
        if (generation === this.generation) { this.busy = false; cx.notify(); }
      }
    });
  }

  enter(found, key, cx) {
    this.ws = found ? { root: found.root, on: found.on ?? null, key } : null;
    this.folded.clear();
    this.search(cx, false);
  }

  // The rows on screen, top to bottom: what is drawn and what the keyboard walks.
  rows() {
    const rows = [];
    for (const file of this.results?.files ?? []) {
      const open = !this.folded.has(file.path);
      rows.push({ id: `file:${file.path}`, file, open });
      if (open) for (const match of file.matches) rows.push({ id: `match:${file.path}:${match.line}`, file, match });
    }
    return rows;
  }

  move(rows, index) {
    const at = Math.max(0, Math.min(rows.length - 1, index));
    if (!rows[at]) return;
    this.cursor = rows[at].id;
    this.scroll.scroll_to_item(at);
  }

  fold(file, shut) {
    if (shut) this.folded.add(file.path);
    else this.folded.delete(file.path);
  }

  // `keep`: a tab that stays, with the keyboard; without it a preview, and the keyboard stays here.
  reveal(row, keep) {
    setShared("ide.reveal", { key: this.ws.key, path: row.file.path, line: row.match.line, column: row.match.shown.column, keep, focus: keep, at: Date.now() });
  }

  focusBox() {
    this.input.focus();
    this.input.set_selected_range({ start: 0, end: this.input.value().length });
  }

  // From a key, or from keys.json and other mods as "ide-search.<name>".
  command(name) {
    if (name === "focus") return this.focusBox();
    if (!this.ws) return;
    const rows = this.rows(), at = rows.findIndex((row) => row.id === this.cursor), row = rows[at];
    if (name === "up") {
      if (at <= 0) this.focusBox();
      else this.move(rows, at - 1);
    } else if (name === "down") this.move(rows, at + 1);
    else if (name === "left" && row) {
      if (row.match) this.move(rows, rows.findIndex((other) => other.id === `file:${row.file.path}`));
      else this.fold(row.file, true);
    } else if (name === "right" && row && !row.match) {
      if (row.open) this.move(rows, at + 1);
      else this.fold(row.file, false);
    } else if ((name === "open" || name === "edit") && row) {
      if (row.match) this.reveal(row, name === "edit");
      else this.fold(row.file, row.open);
    }
  }

  key(e, cx) {
    const held = e.modifiers;
    if (held.platform || held.control || held.alt) return;
    if (e.key === "escape") run("pane.go", { direction: "left" });
    else if (this.typing) {
      // Every other key in the box is text.
      if (e.key !== "down") return;
      const rows = this.rows();
      if (!rows.length) return;
      this.handle.focus();
      this.move(rows, Math.max(0, rows.findIndex((row) => row.id === this.cursor)));
    } else if (KEYS[e.key]) this.command(KEYS[e.key]);
    else return;
    cx.stop_propagation();
    cx.notify();
  }

  row({ id, file, match, open }, t) {
    const base = h_flex().id(`row-${id}`).h(22).flex_none().pr(10).gap(6).items_center().cursor_pointer()
      .when(id === this.cursor, (el) => el.bg(t.hover))
      .hover((s) => s.bg(t.hover));
    const pick = (act) => (e, cx) => { this.handle.focus(); this.cursor = id; act(e); cx.notify(); };
    if (!match) {
      const parts = file.path.split("/"), name = parts.pop();
      return base.pl(8).on_click(pick(() => this.fold(file, open)))
        .child(svg(`mods/files/chevron-${open ? "down" : "right"}.svg`).size(11).flex_none().text_color(t.dim))
        .child(FileIcon(file.path))
        .child(div().flex_none().max_w(170).truncate().child(name))
        .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.dim).child(parts.join("/")))
        .child(div().flex_none().px(5).rounded(8).bg(t.raised).text_size(11).text_color(t.muted).child(String(file.matches.length)));
    }
    const { before, hit, after } = match.shown;
    // A double-click arrives as two clicks: the first previews, the second keeps.
    return base.pl(31).gap(0).text_color(t.muted).on_click(pick((e) => this.reveal({ file, match }, e.click_count > 1)))
      .child(div().flex_none().child(before))
      .when(Boolean(hit), (el) => el.child(div().flex_none().rounded(2).bg(`${t.ansi3}44`).text_color(t.foreground).child(hit)))
      .child(div().flex_1().min_w(0).truncate().child(after));
  }

  render(cx) {
    const found = shared("ide.workspace") ?? null, key = found ? workspaceKey(found) : null;
    if (key !== (this.ws?.key ?? null)) this.enter(found, key, cx);
    const t = theme(), rows = this.rows(), results = this.results;
    const asked = this.input.value().trim().length >= MIN_QUERY;
    const summary = this.problem ?? (!this.ws ? "No folder"
      : !asked ? "Type two letters or more to search this folder. Files that .gitignore or your settings exclude are skipped."
      : !results ? "Searching…"
      : !results.count ? "No results. Files that .gitignore or your settings exclude are skipped."
      : `${results.count} ${results.count === 1 ? "result" : "results"} in ${results.files.length} ${results.files.length === 1 ? "file" : "files"}${results.more ? ", and more: narrow the search to see them" : ""}${this.busy ? " · searching…" : ""}`);
    const option = ({ id, label, tip }) => div().id(`option-${id}`).w(22).h(20).flex_none().flex().items_center().justify_center().rounded(4).cursor_pointer().tooltip(tip)
      .text_size(11).bg(this.options[id] ? t.selected : t.background).text_color(this.options[id] ? t.foreground : t.dim)
      .hover((s) => s.text_color(t.foreground))
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_click((_e, cx) => { this.options[id] = !this.options[id]; this.search(cx, false); cx.notify(); })
      .child(label);
    return v_flex().id("ide-search").size_full().min_h(0).bg(t.chrome).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .border_1().border_color(this.typing ? t.accent : t.chrome).focus((s) => s.border_color(t.accent))
      .track_focus(this.handle)
      .on_key_down((e, cx) => this.key(e, cx))
      .child(h_flex().h(30).flex_none().px(12).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(11).font_bold().child("SEARCH")))
      .child(h_flex().h(28).flex_none().mx(8).pl(8).pr(3).gap(2).items_center().rounded(5).border_1().border_color(this.typing ? t.accent : t.border).bg(t.background)
        .child(Input.new(this.input).flex_1().min_w(0).h_full().text_size(13).text_color(t.foreground))
        .children(OPTIONS.map(option)))
      .child(div().flex_none().px(12).py(6).text_size(12).text_color(this.problem ? t.ansi1 : t.dim).child(summary))
      .child(v_flex().id("ide-search-rows").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
        .on_mouse_down("left", () => this.handle.focus())
        .children(rows.map((row) => this.row(row, t))));
  }
}
