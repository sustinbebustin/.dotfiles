// The IDE side panel's switcher, like VS Code's activity bar: Explorer, Search or Source
// Control. keys.json reaches the panels through it: "ide-activity.explorer",
// "ide-activity.search" and "ide-activity.changes" show that panel and give it the keyboard.
import { View, div, svg } from "gpui-kit";
import { h_flex } from "gpui-base";
import { run, theme, layout, nextCommand, checking } from "herdr";

// id: the panel's node in the layout's "side-body" stack, and its command here.
const PANELS = [
  { id: "explorer", mod: "ide-explorer", icon: "files", tip: "Explorer" },
  { id: "search", mod: "ide-search", icon: "search", tip: "Search" },
  { id: "changes", mod: "ide-changes", icon: "git-branch", tip: "Source control" },
];

function find(node, id) {
  if (node?.id === id) return node;
  for (const child of node?.children ?? []) {
    const found = find(child, id);
    if (found) return found;
  }
  return null;
}

export default class IdeActivity extends View {
  init(_props, cx) {
    if (checking()) return;
    cx.spawn(async (cx) => {
      for (;;) {
        const name = await nextCommand(), panel = PANELS.find((p) => p.id === name);
        if (panel) this.show(panel, cx);
      }
    });
  }

  show(panel, cx) {
    run("layout.show", { id: "side" });
    run("layout.select", { stack: "side-body", child: panel.id });
    // A panel takes commands only once it is on screen.
    cx.spawn(async (cx) => { await cx.sleep(120); run(`${panel.mod}.focus`); });
  }

  render() {
    const t = theme(), shown = find(layout(), "side-body")?.active ?? PANELS[0].id;
    return h_flex().size_full().px(8).gap(4).items_center().justify_center().bg(t.chrome)
      .children(PANELS.map((panel) => div().id(`panel-${panel.id}`).size(26).flex_none().flex().items_center().justify_center().rounded(5).tooltip(panel.tip)
        .bg(panel.id === shown ? t.selected : t.chrome).text_color(panel.id === shown ? t.foreground : t.dim)
        .hover((s) => s.bg(t.hover).text_color(t.foreground))
        .on_click((_e, cx) => this.show(panel, cx))
        .child(svg(`mods/workspace-chrome/${panel.icon}.svg`).size(15))));
  }
}
