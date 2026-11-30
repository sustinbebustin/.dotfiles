// Holds the file icons the other ide-* mods draw (Material Icon Theme, MIT): `icons/`,
// `table.json` (which icon a name gets) and `icons.js` (the lookup, copied into each of them).
// `node build.mjs` rebuilds all three from the installed extension. Nothing is shown here.
import { View, div } from "gpui-kit";

export default class IdeIcons extends View {
  render() {
    return div();
  }
}
