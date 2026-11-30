// File and folder icons from the Material Icon Theme pack in mods/ide-icons, picked by VS Code's
// rules: names match without case, a folder-and-name rule beats a name, a name beats an
// extension, and the longest extension wins.
// A mod cannot import from another mod, so every mod that draws these icons holds a copy of
// this file. Edit mods/ide-icons/icons.js, then run `node mods/ide-icons/build.mjs`.
import { image, svg } from "gpui-kit";
import { appHome, readTextFile, theme } from "herdr";

const PACK = "mods/ide-icons";

let table = null, asked = false;

// Reads the table once; the view redraws with real icons when it arrives.
export function loadIcons(cx) {
  if (asked) return;
  asked = true;
  cx.spawn(async (cx) => {
    try {
      table = JSON.parse(await readTextFile(`${appHome()}/${PACK}/table.json`) ?? "null");
    } catch {
      table = null; // a missing or broken pack leaves the plain icons
    }
    cx.notify();
  });
}

// The pack's icon for a path (any path ending in the name), or null while there is no table.
export function iconFile(path, { dir = false, open = false } = {}) {
  if (!table) return null;
  const parts = path.toLowerCase().split("/").filter(Boolean), name = parts.pop() ?? "";
  const within = parts.length ? `${parts[parts.length - 1]}/${name}` : null;
  if (dir) {
    const names = open ? table.folderNamesOpen : table.folderNames;
    return (within && names[within]) ?? names[name] ?? (open ? table.folderOpen : table.folder);
  }
  let found = (within && table.fileNames[within]) ?? table.fileNames[name];
  for (let dot = name.indexOf("."); !found && dot >= 0; dot = name.indexOf(".", dot + 1)) found = table.fileExtensions[name.slice(dot + 1)];
  return found ?? table.file;
}

export function FileIcon(path, { dir = false, open = false, size = 16 } = {}) {
  const file = iconFile(path, { dir, open });
  return file ? image(`${PACK}/icons/${file}.svg`).size(size).flex_none()
    : svg(`mods/files/${dir ? "folder" : "file"}.svg`).size(size - 3).flex_none().text_color(theme().dim);
}
