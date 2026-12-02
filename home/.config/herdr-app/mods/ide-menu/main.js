// The IDE mods' right-click menu. A mod opens it as a popup at the pointer:
//   openOverlay({ mod: "ide-menu", kind: "popup", at: "pointer", width: 220, props: { items } })
//   items: [{ label, run, args, rule }]   run: a command ("ide-explorer.open-side"), with
//   args when it takes any; rule: true draws a line above the item
// The mod that opens it sets its own target first (ide-explorer moves its cursor to the row
// under the pointer), so the commands need no arguments for it.
// Up and down move, enter runs the item, escape or a click beside the menu closes it.
import { View, div } from "gpui-kit";
import { v_flex } from "gpui-base";
import { run, props, closeOverlay, theme, checking } from "herdr";

const UI_FONT = ".SystemUIFont"; // the system's interface font, which is VS Code's

export default class IdeMenu extends View {
  init(_props, cx) {
    this.at = 0;
    this.handle = cx.focus_handle();
    if (!checking()) this.handle.focus();
  }

  items() {
    const items = props()?.items;
    return Array.isArray(items) ? items.filter((item) => item?.label && item.run) : [];
  }

  choose(item) {
    closeOverlay(props()?.overlay);
    if (item.args === undefined) run(item.run);
    else run(item.run, item.args);
  }

  key(e, cx) {
    const items = this.items();
    if (e.key === "escape") closeOverlay(props()?.overlay);
    else if (!items.length) return;
    else if (e.key === "down") this.at = (this.at + 1) % items.length;
    else if (e.key === "up") this.at = (this.at + items.length - 1) % items.length;
    else if (e.key === "enter") this.choose(items[Math.min(this.at, items.length - 1)]);
    else return;
    cx.stop_propagation();
    cx.notify();
  }

  render() {
    const t = theme(), items = this.items();
    return v_flex().id("ide-menu").track_focus(this.handle).w_full().min_h(0).p(4).bg(t.popover).text_color(t.foreground).font_family(UI_FONT).text_size(13)
      .on_key_down((e, cx) => this.key(e, cx))
      .children(items.flatMap((item, i) => [
        ...(item.rule && i ? [div().flex_none().mx(6).my(4).h(1).bg(t.border)] : []),
        div().id(`item-${i}`).h(26).flex_none().px(10).flex().items_center().rounded(4).cursor_pointer()
          .when(i === this.at, (el) => el.bg(t.selected))
          .hover((s) => s.bg(t.hover))
          .on_click(() => this.choose(item))
          .child(div().flex_1().min_w(0).truncate().child(item.label)),
      ]));
  }
}
