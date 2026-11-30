// The terminal column's bar: the shown space's tabs as flat tmux-style cells, then a clock.
import { View, div } from "gpui-kit";
import { h_flex } from "gpui-base";
import { spaces, run, openOverlay, theme, window, layout, settings } from "herdr";

function find(node, id) {
  if (node?.id === id) return node;
  for (const child of node?.children ?? []) {
    const found = find(child, id);
    if (found) return found;
  }
  return null;
}

const MONTHS =["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const two = (n) => String(n).padStart(2, "0");

function clock() {
  const d = new Date();
  return `${two(d.getHours())}:${two(d.getMinutes())} | ${two(d.getDate())}-${MONTHS[d.getMonth()]}`;
}

export default class IdeTabs extends View {
  init(_props, cx) {
    this.clock = clock();
    // The clock shows minutes: redraw only when the text changes.
    cx.timer.every(5000, (cx) => {
      const now = clock();
      if (now === this.clock) return;
      this.clock = now;
      cx.notify();
    });
  }

  render() {
    const t = theme(), w = window(), root = layout();
    const space = spaces().find((s) => s.active);
    const tabs = space?.tabs ?? [];
    const stop = (_e, cx) => cx.stop_propagation();
    // macOS draws its window buttons over this bar once the sidebar is hidden or narrower than they are.
    const sidebar = find(root, "sidebar");
    const lights = w?.platform === "macos" && w.titlebar === "none" && !w.fullscreen && root?.traffic_lights
      ? Math.max(10, (root.traffic_lights[0] + 64) / settings().zoom - (sidebar?.hidden ? 0 : sidebar?.size?.px ?? 0))
      : 10;
    const cell = (tab) => h_flex().id(`tab-${tab.id}`).h(20).min_w(56).max_w(180).px(12).gap(6).flex_none().items_center().justify_center()
      .text_size(12.5).bg(tab.active ? t.accent : t.selected).text_color(tab.active ? t.accent_foreground : t.accent)
      .hover((s) => s.bg(tab.active ? t.accent : t.hover))
      .on_mouse_down("left", (e, cx) => { cx.stop_propagation(); if (e.click_count === 2) run("tab.rename", { id: tab.id }); })
      .on_mouse_down("middle", (_e, cx) => { cx.stop_propagation(); run("tab.close", { id: tab.id }); })
      .on_mouse_down("right", (_e, cx) => { cx.stop_propagation(); openOverlay({ mod: "menu", kind: "popup", width: 200, props: { tab: "tab", target: { id: tab.id, space: space.id } } }); })
      .on_click(() => run("tab.select", { id: tab.id }))
      .child(div().truncate().child(tab.zoomed ? `${tab.name} Z` : tab.name))
      .when(Boolean(tab.status) && tab.status !== "idle", (el) => el.child(div().size(6).flex_none().rounded(3).bg(tab.active ? t.accent_foreground : t[tab.status])));
    return h_flex().size_full().min_w(0).pl(lights).pr(10).gap(8).items_center().bg(t.chrome).border_b(1).border_color(t.border)
      .child(h_flex().id("tab-scroll").flex_1().min_w(0).h_full().gap(8).items_center().overflow_x_scroll()
        .children(tabs.map(cell))
        .child(div().id("tab-new").w(24).h(20).flex_none().flex().items_center().justify_center().text_size(13).text_color(t.dim)
          .hover((s) => s.bg(t.hover).text_color(t.foreground))
          .on_mouse_down("left", stop)
          .on_click(() => openOverlay({ mod: "new-menu", kind: "popup", width: 250, height: 512 }))
          .child("+")))
      .child(div().flex_none().text_size(12.5).text_color(t.muted).child(this.clock));
  }
}
