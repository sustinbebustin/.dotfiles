// The VS Code / Cursor settings the IDE honors: "files.exclude", "search.exclude",
// "files.autoSave" and "files.autoSaveDelay". They come from the user's settings.json and the
// folder's .vscode/settings.json, the folder's winning, as in VS Code. Nothing else is ever
// taken out of those files: settings can hold tokens.

// VS Code's own defaults. A settings file adds to them, or switches one off with false.
const DEFAULT_EXCLUDE = { "**/.git": true, "**/.svn": true, "**/.hg": true, "**/.DS_Store": true, "**/Thumbs.db": true };
const DEFAULT_SEARCH_EXCLUDE = { "**/node_modules": true, "**/bower_components": true, "**/*.code-search": true };
const AUTO_SAVE = ["off", "afterDelay", "onFocusChange", "onWindowChange"];

// A VS Code glob as a .gitignore line, which is what ripgrep's -g takes. VS Code matches a
// glob against the whole path from the root, so one without a leading "**/" is anchored there.
const ignoreLine = (glob) => {
  const bare = glob.replace(/\/+$/, "");
  return bare.startsWith("**/") ? bare : `/${bare.replace(/^\/+/, "")}`;
};

// settings.json is JSON with comments and trailing commas. Globs such as "foo/**" hold
// comment markers, so strings are copied whole and only the text between them is cleaned.
function parseJsonc(text) {
  let out = "", between = "", i = 0;
  const flush = () => { out += between.replace(/,(\s*[}\]])/g, "$1"); between = ""; };
  while (i < text.length) {
    const c = text[i], next = text[i + 1];
    if (c === '"') {
      const start = i++;
      while (i < text.length && text[i] !== '"') i += text[i] === "\\" ? 2 : 1;
      flush();
      out += text.slice(start, ++i);
    } else if (c === "/" && next === "/") {
      while (i < text.length && text[i] !== "\n") i++;
    } else if (c === "/" && next === "*") {
      const end = text.indexOf("*/", i + 2);
      i = end < 0 ? text.length : end + 2;
    } else {
      between += c;
      i++;
    }
  }
  flush();
  return JSON.parse(out);
}

const isObject = (value) => value !== null && typeof value === "object" && !Array.isArray(value);

// `files`: [{ name, text }], least specific first; text is null for a file that is absent.
// Answers { exclude, ignore, autoSave, autoSaveDelay, problem }. A file that cannot be read
// as settings is skipped, and `problem` says which and why.
//   exclude: { glob: boolean }, what the explorer hides ("files.exclude")
//   ignore: [.gitignore line], what search and quick open skip (both excludes)
export function settingsFrom(files) {
  const out = { exclude: { ...DEFAULT_EXCLUDE }, ignore: [], autoSave: "off", autoSaveDelay: 1000, problem: null };
  const searchExclude = { ...DEFAULT_SEARCH_EXCLUDE };
  // A glob can also carry a { when } condition: only plain on and off are understood.
  const merge = (into, own) => {
    if (isObject(own)) for (const [glob, on] of Object.entries(own)) if (typeof on === "boolean") into[glob] = on;
  };
  for (const { name, text } of files) {
    if (text === null) continue;
    let own;
    try {
      own = parseJsonc(text);
    } catch (e) {
      out.problem = `${name} is not valid JSON, so its settings are ignored: ${e.message}`;
      continue;
    }
    if (!isObject(own)) continue;
    merge(out.exclude, own["files.exclude"]);
    merge(searchExclude, own["search.exclude"]);
    if (AUTO_SAVE.includes(own["files.autoSave"])) out.autoSave = own["files.autoSave"];
    if (Number.isFinite(own["files.autoSaveDelay"]) && own["files.autoSaveDelay"] >= 0) out.autoSaveDelay = own["files.autoSaveDelay"];
  }
  const on = (globs) => Object.entries(globs).filter(([, shown]) => shown).map(([glob]) => ignoreLine(glob));
  out.ignore = [...new Set([...on(out.exclude), ...on(searchExclude)])];
  return out;
}
