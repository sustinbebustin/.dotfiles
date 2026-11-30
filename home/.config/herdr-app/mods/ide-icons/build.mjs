// Rebuilds this icon pack from the Material Icon Theme extension installed in Cursor or VS Code,
// and copies icons.js into every ide-* mod that draws file icons.
//   node mods/ide-icons/build.mjs            the newest installed copy
//   node mods/ide-icons/build.mjs <folder>   that extension folder
// The extension writes the user's own icon settings into its manifest, so they carry over.
import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const USES_ICONS = ["ide-explorer", "ide-search", "ide-changes", "ide-editor", "ide-panel", "ide-quick-open"];

function installed() {
  for (const app of [".cursor", ".vscode"]) {
    const all = join(homedir(), app, "extensions");
    if (!existsSync(all)) continue;
    const found = readdirSync(all).filter((name) => name.startsWith("pkief.material-icon-theme-")).sort().pop();
    if (found) return join(all, found);
  }
  throw new Error("Material Icon Theme is not installed in ~/.cursor/extensions or ~/.vscode/extensions. Pass its folder as the argument.");
}

const source = process.argv[2] ?? installed();
const manifest = JSON.parse(readFileSync(join(source, "dist/material-icons.json"), "utf8"));

// The manifest names icons by id; the table names their files, keyed without case.
function file(id) {
  const definition = manifest.iconDefinitions[id];
  if (!definition) throw new Error(`The manifest uses icon "${id}" but does not define it.`);
  return definition.iconPath.split("/").pop().replace(/\.svg$/, "");
}
const files = (byName) => Object.fromEntries(Object.entries(byName).map(([name, id]) => [name.toLowerCase(), file(id)]));

const table = {
  file: file(manifest.file), folder: file(manifest.folder), folderOpen: file(manifest.folderExpanded),
  fileNames: files(manifest.fileNames), fileExtensions: files(manifest.fileExtensions),
  folderNames: files(manifest.folderNames), folderNamesOpen: files(manifest.folderNamesExpanded),
};

// An SVG that can run or fetch something is left out; its names fall back to the plain icon.
const active = /<script|\son[a-z]+\s*=|href\s*=\s*["'](?!#)/i;
// Copied over what is there, so views showing an icon never find it missing.
const kept = new Set();
mkdirSync(join(here, "icons"), { recursive: true });
for (const name of readdirSync(join(source, "icons"))) {
  if (!name.endsWith(".svg") || active.test(readFileSync(join(source, "icons", name), "utf8"))) continue;
  cpSync(join(source, "icons", name), join(here, "icons", name));
  kept.add(name.slice(0, -4));
}
for (const name of readdirSync(join(here, "icons"))) if (!kept.has(name.slice(0, -4))) rmSync(join(here, "icons", name));
for (const key of ["file", "folder", "folderOpen"]) if (!kept.has(table[key])) throw new Error(`The default icon "${table[key]}" is missing from ${source}/icons.`);
for (const group of [table.fileNames, table.fileExtensions, table.folderNames, table.folderNamesOpen]) {
  for (const [name, id] of Object.entries(group)) if (!kept.has(id)) delete group[name];
}

writeFileSync(join(here, "table.json"), JSON.stringify(table));
cpSync(join(source, "LICENSE.txt"), join(here, "LICENSE-material-icon-theme.txt"));
for (const mod of USES_ICONS) if (existsSync(join(here, "..", mod))) cpSync(join(here, "icons.js"), join(here, "..", mod, "icons.js"));
console.log(`${kept.size} icons from ${source}`);
