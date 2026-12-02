// Colors text the way Cursor (else VS Code) colors it on this machine: with that app's own
// TextMate engine, the grammars of its installed extensions, and the color theme its settings
// name. It runs under node, beside Herdr; nothing here is loaded by Herdr.
//   node tokenize.mjs --serve <state file>   what ide-editor talks to
//   node tokenize.mjs --file <path>          one file, printed: for a look by hand
// Serving: it listens on a port of this machine only, and writes { port, token, pid } to the
// state file (readable by its owner alone). A connection is greeted with the line
// {"hello":"ide-editor tokenizer"}, so a port something else took over is told apart
// before anything is sent to it. It then sends lines of JSON, first { token }, then:
//   { op: "warm" }                       read the install now, so the first open is quick
//   { op: "open", doc, n, name, text }   a document's whole text, lines joined by "\n"
//   { op: "edit", doc, n, from, drop, lines, count }
//       lines [from, from + drop) are now `lines`; count: how many lines there are after it
//   { op: "close", doc }
// and gets one line back for each open and edit, `n` saying which:
//   { doc, n, first, lines }   lines [first, first + lines.length) now look like this:
//       [[[text, index into colors, style]]]     style: 1 italic, 2 bold, 4 underline, 8 strike
//     an open's also has { all: true, language, colors: [hex], ui: { name: hex }, config },
//     and a long document's rest follows in a second line like it
//   { doc, n, lost: true }     the document isn't known here as it is there: open it again
//   { doc, n, problem }        it could not be colored
// An edit recolors only what it changed: each line keeps the state the grammar was in when
// it began, so tokenizing restarts at the edit and stops where that state is the old one.
// It leaves when no connection has been open for a minute, when this file changes, and when
// the state file names another one that is running.
// What it leaves out is the layer a language server adds (semantic highlighting).
import { existsSync, mkdirSync, readFileSync, readdirSync, renameSync, rmSync, statSync, watchFile, writeFileSync } from "node:fs";
import { randomBytes } from "node:crypto";
import { createRequire } from "node:module";
import { createServer } from "node:net";
import { homedir } from "node:os";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const HOME = homedir();
const APPS = [
  { app: "/Applications/Cursor.app/Contents/Resources/app", extensions: ".cursor/extensions", settings: "Library/Application Support/Cursor/User/settings.json" },
  { app: "/Applications/Visual Studio Code.app/Contents/Resources/app", extensions: ".vscode/extensions", settings: "Library/Application Support/Code/User/settings.json" },
];
const ENGINE = "node_modules/vscode-textmate/release/main.js", REGEX = "node_modules/vscode-oniguruma/release";
const MAX_LINE = 20000; // VS Code's editor.maxTokenizationLineLength: a longer line stays plain
const LINE_MS = 500;
const IDLE_MS = 60000;
const MAX_MESSAGE = 64e6;
const FIRST = 300; // lines of an opened document colored before the rest
const HELLO = "ide-editor tokenizer";
const PLAIN = 1; // the color map's index of the theme's ordinary text
const TYPES = { other: 0, comment: 1, string: 2, regex: 3 };
// VS Code's own bracket colors, for a theme that sets none.
const BRACKETS = ["#FFD700", "#DA70D6", "#179FFF"], UNEXPECTED = "#FF1212CC";
const BLANK = /^\s+$/;
const UI = [["background", "editor.background"], ["foreground", "editor.foreground"], ["lineNumber", "editorLineNumber.foreground"], ["lineNumberActive", "editorLineNumber.activeForeground"],
  ["selection", "editor.selectionBackground"], ["lineHighlight", "editor.lineHighlightBackground"], ["guide", "editorIndentGuide.background1"], ["guide", "editorIndentGuide.background"], ["cursor", "editorCursor.foreground"],
  ["insertedLine", "diffEditor.insertedLineBackground"], ["insertedText", "diffEditor.insertedTextBackground"], ["insertedBorder", "diffEditor.insertedTextBorder"], ["insertedGutter", "diffEditorGutter.insertedLineBackground"],
  ["removedLine", "diffEditor.removedLineBackground"], ["removedText", "diffEditor.removedTextBackground"], ["removedBorder", "diffEditor.removedTextBorder"], ["removedGutter", "diffEditorGutter.removedLineBackground"]];

// JSON with comments and trailing commas, as VS Code writes its own files.
function jsonc(text) {
  let out = "", quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted) {
      out += c;
      if (c === "\\") out += text[++i] ?? "";
      else if (c === '"') quoted = false;
    } else if (c === '"') { quoted = true; out += c; }
    else if (c === "/" && text[i + 1] === "/") { while (i < text.length && text[i] !== "\n") i++; out += "\n"; }
    else if (c === "/" && text[i + 1] === "*") { i = text.indexOf("*/", i + 2); if (i < 0) break; i++; }
    else out += c;
  }
  return JSON.parse(out.replace(/,(\s*[}\]])/g, "$1"));
}
const read = (path) => jsonc(readFileSync(path, "utf8"));
const attempt = (act, otherwise) => { try { return act(); } catch { return otherwise; } };

// Whether a VS Code file glob matches: one with a "/" ("**/worktrees/**/*.ts") is held
// against the whole path, any other ("*.env.*") against the file's name.
function matches(pattern, path) {
  const whole = pattern.includes("/");
  const body = pattern.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*\*\/|\*\*|\*|\?/g, (m) => (m === "**/" ? "(?:.*/)?" : m === "**" ? ".*" : m === "*" ? "[^/]*" : "[^/]"));
  return new RegExp(`^${whole ? "(?:.*/)?" : ""}${body}$`, "i").test(whole ? path : basename(path));
}

// Every extension the app would load: its own, then the user's (which win a tie).
function extensionsOf(found) {
  const all = [];
  const user = join(HOME, found.extensions), removed = attempt(() => Object.keys(read(join(user, ".obsolete"))), []);
  for (const root of [join(found.app, "extensions"), user]) {
    if (!existsSync(root)) continue;
    for (const name of readdirSync(root).sort()) {
      if (removed.includes(name)) continue;
      const contributes = attempt(() => read(join(root, name, "package.json")).contributes, null);
      if (contributes) all.push({ dir: join(root, name), contributes });
    }
  }
  return all;
}

function index(all) {
  const grammars = new Map(), scopeOf = new Map(), languages = [], themes = [];
  for (const { dir, contributes } of all) {
    for (const g of contributes.grammars ?? []) {
      if (!g.scopeName || !g.path) continue;
      grammars.set(g.scopeName, { ...g, path: join(dir, g.path) });
      if (g.language) scopeOf.set(g.language, g.scopeName);
    }
    for (const l of contributes.languages ?? []) {
      if (!l.id) continue;
      languages.push({
        id: l.id, names: l.filenames ?? [], patterns: l.filenamePatterns ?? [], firstLine: l.firstLine,
        extensions: (l.extensions ?? []).map((e) => e.toLowerCase()), configuration: l.configuration ? join(dir, l.configuration) : null,
      });
    }
    for (const t of contributes.themes ?? []) if (t.path) themes.push({ label: t.label, id: t.id, path: join(dir, t.path) });
  }
  return { grammars, scopeOf, languages, themes };
}

// VS Code's order: the user's own associations, a whole file name, a name pattern, the
// longest extension, then the first line. Among equals the later extension wins.
function languageOf(path, firstLine, languages, associations) {
  const lower = basename(path).toLowerCase(), later = [...languages].reverse();
  for (const [pattern, id] of Object.entries(associations ?? {})) if (attempt(() => matches(pattern, path), false)) return id;
  const named = later.find((l) => l.names.some((n) => n.toLowerCase() === lower));
  if (named) return named.id;
  const matched = later.find((l) => l.patterns.some((p) => attempt(() => matches(p, path), false)));
  if (matched) return matched.id;
  let best = null;
  for (const l of later) for (const e of l.extensions) if (lower.endsWith(e) && (!best || e.length > best.length)) best = { id: l.id, length: e.length };
  if (best) return best.id;
  return later.find((l) => l.firstLine && attempt(() => new RegExp(l.firstLine).test(firstLine), false))?.id ?? "plaintext";
}

function themeOf(settings, themes) {
  const label = settings["workbench.colorTheme"];
  const found = themes.find((t) => t.label === label || t.id === label);
  if (!found) throw new Error(`The color theme "${label ?? "(none set)"}" is not in an installed extension.`);
  const load = (path) => {
    const own = read(path), below = own.include ? load(join(dirname(path), own.include)) : { rules: [], colors: {} };
    if (typeof own.tokenColors === "string") throw new Error(`The color theme "${label}" keeps its colors in a .tmTheme file, which this does not read.`);
    return { rules: [...below.rules, ...(own.tokenColors ?? [])], colors: { ...below.colors, ...own.colors } };
  };
  const { rules, colors } = load(found.path);
  // The user's own rules, for every theme and then for this one.
  const custom = settings["editor.tokenColorCustomizations"] ?? {};
  const mine = [...(custom.textMateRules ?? []), ...(custom[`[${label}]`]?.textMateRules ?? [])];
  return { colors, raw: { name: label, settings: [{ settings: { foreground: colors["editor.foreground"] ?? "#D4D4D4", background: colors["editor.background"] ?? "#1E1E1E" } }, ...rules, ...mine] } };
}

// The engine, loaded once: its WASM can't be loaded a second time.
let library = null;
function libraryOf(found) {
  library ??= (async () => {
    const require = createRequire(import.meta.url);
    const engine = require(join(found.app, ENGINE)), regex = require(join(found.app, REGEX, "main.js"));
    const wasm = readFileSync(join(found.app, REGEX, "onig.wasm"));
    await regex.loadWASM(wasm.buffer.slice(wasm.byteOffset, wasm.byteOffset + wasm.byteLength));
    return { engine, onig: { createOnigScanner: (sources) => new regex.OnigScanner(sources), createOnigString: (s) => new regex.OnigString(s) } };
  })();
  return library;
}

// Everything read from the app's install and the user's settings, kept until either changes.
//   { stamp, settings, grammars, scopeOf, languages, engine, registry, colors, ui,
//     depthColors, unexpected, ids, numbers, loaded, configs }  or  { stamp, problem }
let kept = null;
async function environment() {
  const found = APPS.find((a) => existsSync(join(a.app, ENGINE)) && existsSync(join(a.app, REGEX, "onig.wasm")));
  if (!found) throw new Error("Neither Cursor nor VS Code is installed in /Applications, so there are no grammars to color with.");
  const user = join(HOME, found.extensions);
  const stamp = [join(HOME, found.settings), join(found.app, "extensions"), user, join(user, "extensions.json"), join(user, ".obsolete")].map((path) => attempt(() => statSync(path).mtimeMs, 0)).join(":");
  if (kept?.stamp !== stamp) kept = await load(found, stamp).catch((e) => ({ stamp, problem: String(e?.message ?? e) }));
  if (kept.problem) throw new Error(kept.problem);
  return kept;
}

async function load(found, stamp) {
  const settings = attempt(() => read(join(HOME, found.settings)), {});
  const { grammars, scopeOf, languages, themes } = index(extensionsOf(found));
  const theme = themeOf(settings, themes);
  const { engine, onig } = await libraryOf(found);
  const registry = new engine.Registry({
    onigLib: Promise.resolve(onig),
    loadGrammar: async (scope) => { const g = grammars.get(scope); return g ? engine.parseRawGrammar(readFileSync(g.path, "utf8"), g.path) : null; },
    getInjections: (scope) => [...grammars].filter(([, g]) => (g.injectTo ?? []).includes(scope)).map(([name]) => name),
    theme: theme.raw,
  });
  const colors = [...registry.getColorMap()], ui = {};
  for (const [name, key] of UI) if (theme.colors[key] && !ui[name]) ui[name] = theme.colors[key];
  // Brackets by depth, as "editor.bracketPairColorization" does.
  const depthColors = [];
  if (settings["editor.bracketPairColorization.enabled"] !== false) {
    const themed = [1, 2, 3, 4, 5, 6].map((n) => theme.colors[`editorBracketHighlight.foreground${n}`]);
    for (const color of themed[0] ? themed : BRACKETS) { if (!color || /^#0{6}00$|^#0{3}0$/.test(color)) break; depthColors.push(colors.push(color) - 1); }
  }
  const unexpected = depthColors.length ? colors.push(theme.colors["editorBracketHighlight.unexpectedBracket.foreground"] ?? UNEXPECTED) - 1 : 0;
  // A number for each language a token can be in, so its brackets are that language's.
  // 1 is the document's own; the rest are the same for every grammar, which the registry
  // keeps one of per scope.
  return { stamp, settings, grammars, scopeOf, languages, engine, registry, colors, ui, depthColors, unexpected, ids: [null, null], numbers: new Map(), loaded: new Map(), configs: new Map() };
}

function numberOf(env, id) {
  if (!env.numbers.has(id)) { env.numbers.set(id, env.ids.length); env.ids.push(id); }
  return env.numbers.get(id);
}

// A language's own configuration file (its comment marks, its brackets), or {}.
function configOf(env, id) {
  if (!env.configs.has(id)) {
    let config = {};
    for (const l of env.languages) {
      if (l.id !== id || !l.configuration) continue;
      const found = attempt(() => read(l.configuration), null);
      if (found) { config = found; break; }
    }
    // The pairs VS Code colors by depth: [[open, close]], longest first.
    const colored = (config.colorizedBracketPairs ?? config.brackets ?? []).filter((p) => Array.isArray(p) && p.length === 2 && p[0] && p[1]);
    env.configs.set(id, { config, colored: colored.sort((a, b) => Math.max(b[0].length, b[1].length) - Math.max(a[0].length, a[1].length)) });
  }
  return env.configs.get(id);
}

// What typing in a language needs of its configuration; null where it says nothing.
function typingOf(env, id) {
  const { config } = configOf(env, id);
  const pair = (p) => (Array.isArray(p) ? p : p && typeof p === "object" ? [p.open, p.close] : null);
  const pairs = (list) => (Array.isArray(list) ? list.map(pair).filter((p) => p && typeof p[0] === "string" && typeof p[1] === "string" && p[0].length === 1 && p[1].length === 1) : null);
  const line = config.comments?.lineComment, increase = config.indentationRules?.increaseIndentPattern;
  return {
    comment: typeof line === "string" ? line : line?.comment ?? null,
    block: Array.isArray(config.comments?.blockComment) ? config.comments.blockComment : null,
    closing: pairs(config.autoClosingPairs), surround: pairs(config.surroundingPairs), brackets: pairs(config.brackets),
    before: typeof config.autoCloseBefore === "string" ? config.autoCloseBefore : null,
    increase: typeof increase === "string" ? increase : increase?.pattern ?? null,
  };
}

function grammarOf(env, language) {
  const scope = env.scopeOf.get(language), contribution = scope ? env.grammars.get(scope) : null;
  if (!contribution) return null;
  if (!env.loaded.has(scope)) {
    const embedded = Object.fromEntries(Object.entries(contribution.embeddedLanguages ?? {}).map(([name, id]) => [name, numberOf(env, id)]));
    const tokenTypes = Object.fromEntries(Object.entries(contribution.tokenTypes ?? {}).filter(([, type]) => type in TYPES).map(([name, type]) => [name, TYPES[type]]));
    env.loaded.set(scope, env.registry.loadGrammarWithConfiguration(scope, 1, {
      embeddedLanguages: embedded, tokenTypes,
      balancedBracketSelectors: contribution.balancedBracketScopes ?? ["*"], unbalancedBracketSelectors: contribution.unbalancedBracketScopes ?? [],
    }));
  }
  return env.loaded.get(scope);
}

// One document's lines, each kept with what coloring it took:
//   { text, start, end, parts, key, after, spans }
//   start, end: the grammar's state before and after the line (start undefined: not tokenized)
//   parts: the line's tokens, a bracket apart: [text, color, style] or
//          [text, color, style, 1, its closer] (an opener) or [text, color, style, 2] (a closer)
//   key, after: the brackets open before the line (as one string) and after it
//   spans: what is sent, the brackets colored by how deep they are
class Doc {
  constructor(env, language, grammar) {
    this.env = env; this.language = language; this.grammar = grammar; this.recs = [];
  }

  pairs(number) {
    return configOf(this.env, number > 1 ? this.env.ids[number] : this.language).colored;
  }

  tokenize(rec, stack) {
    const { text } = rec;
    rec.start = stack; rec.key = undefined;
    if (!this.grammar || text.length > MAX_LINE) { rec.end = stack; rec.parts = [[text, PLAIN, 0]]; return; }
    const result = this.grammar.tokenizeLine2(text, stack, LINE_MS), parts = [];
    const push = (piece, color, style) => {
      const last = parts[parts.length - 1];
      if (!piece) return;
      if (last && last.length === 3 && last[1] === color && last[2] === style) last[0] += piece;
      else parts.push([piece, color, style]);
    };
    rec.end = result.ruleStack;
    for (let i = 0; i < result.tokens.length; i += 2) {
      const start = result.tokens[i], end = result.tokens[i + 2] ?? text.length, meta = result.tokens[i + 1];
      const color = (meta >>> 15) & 0x1ff, style = (meta >>> 11) & 0xf, piece = text.slice(start, end);
      // Only in code: not in a string or a comment.
      const inCode = ((meta >>> 8) & 3) === TYPES.other && ((meta >>> 10) & 1) === 1;
      const known = this.env.depthColors.length && inCode ? this.pairs(meta & 0xff) : [];
      if (!known.length) { push(piece, color, style); continue; }
      let from = 0;
      for (let at = 0; at < piece.length;) {
        const opener = known.find((p) => piece.startsWith(p[0], at)), closer = opener ? null : known.find((p) => piece.startsWith(p[1], at));
        if (!opener && !closer) { at++; continue; }
        push(piece.slice(from, at), color, style);
        parts.push(opener ? [opener[0], color, style, 1, opener[1]] : [closer[1], color, style, 2]);
        at += (opener ? opener[0] : closer[1]).length;
        from = at;
      }
      push(piece.slice(from), color, style);
    }
    rec.parts = parts;
  }

  // Colors a line's brackets: each closer in its opener's color, a stray closer in its own.
  // `open` is the closers still owed, and is left as the line leaves it.
  paint(rec, open) {
    const { depthColors, unexpected } = this.env, spans = [];
    const push = (piece, color, style) => {
      const last = spans[spans.length - 1], plain = last && !((style | last[2]) & 12);
      if (last && last[1] === color && last[2] === style) last[0] += piece;
      // Blank text has no color to tell apart: it joins its neighbor, for fewer spans to draw.
      else if (plain && BLANK.test(piece)) last[0] += piece;
      else if (plain && BLANK.test(last[0])) { last[0] += piece; last[1] = color; last[2] = style; }
      else spans.push([piece, color, style]);
    };
    for (const [text, color, style, bracket, closer] of rec.parts) {
      if (bracket === 1) { push(text, depthColors[open.length % depthColors.length], style); open.push(closer); }
      else if (bracket === 2) {
        const match = open.lastIndexOf(text);
        if (match < 0) push(text, unexpected, style);
        else { open.length = match; push(text, depthColors[match % depthColors.length], style); }
      } else push(text, color, style);
    }
    rec.spans = spans;
    rec.after = [...open];
  }

  // Lines [from, from + drop) become `texts`. Answers with the lines that look different now.
  splice(from, drop, texts) {
    const { recs } = this, added = texts.length;
    recs.splice(from, drop, ...texts.map((text) => ({ text })));
    let stack = from ? recs[from - 1].end : this.env.engine.INITIAL, at = from;
    for (; at < recs.length; at++) {
      const rec = recs[at];
      // Past the edit, a line that begins in the state it began in before is as it was, and
      // so is every line after it.
      if (at >= from + added && rec.start !== undefined && (rec.start === stack || rec.start.equals(stack))) break;
      this.tokenize(rec, stack);
      stack = rec.end;
    }
    const open = from ? [...recs[from - 1].after] : [];
    let last = from + added - 1;
    for (let i = from; i < recs.length; i++) {
      const key = open.join("\n");
      if (recs[i].key === key) break; // the same tokens under the same open brackets
      recs[i].key = key;
      this.paint(recs[i], open);
      last = i;
    }
    return { first: from, lines: recs.slice(from, last + 1).map((rec) => rec.spans) };
  }
}

async function open(name, rows) {
  const env = await environment();
  const language = languageOf(name, rows[0] ?? "", env.languages, env.settings["files.associations"]);
  const doc = new Doc(env, language, await grammarOf(env, language));
  const { lines } = doc.splice(0, 0, rows);
  return { doc, answer: { all: true, language, colors: env.colors, ui: env.ui, config: typingOf(env, language), first: 0, lines } };
}

function serve(stateFile) {
  const token = randomBytes(16).toString("hex"), sockets = new Set();
  let idleSince = Date.now();
  const holder = () => attempt(() => read(stateFile).pid, null);
  // Whether another one of these is serving: the state file names it, and it runs.
  const taken = () => { const pid = holder(); return Number.isInteger(pid) && pid !== process.pid && attempt(() => process.kill(pid, 0), false); };
  const quit = () => {
    if (holder() === process.pid) rmSync(stateFile, { force: true });
    process.exit(0);
  };
  if (taken()) process.exit(0);
  const server = createServer((socket) => {
    const docs = new Map();
    let known = false, pending = "", busy = Promise.resolve();
    const reply = (message) => socket.write(`${JSON.stringify(message)}\n`);
    const handle = async (m) => {
      if (!known) { if (m.token === token) known = true; else socket.destroy(); return; }
      try {
        if (m.op === "open") {
          // The top of a long document is answered first: it is what shows.
          const rows = String(m.text).split("\n"), made = await open(String(m.name), rows.slice(0, FIRST));
          docs.set(m.doc, made.doc);
          reply({ doc: m.doc, n: m.n, ...made.answer });
          if (rows.length > FIRST) {
            await new Promise((next) => { setImmediate(next); });
            reply({ doc: m.doc, n: m.n, ...made.doc.splice(FIRST, 0, rows.slice(FIRST)) });
          }
        } else if (m.op === "warm") await environment();
        else if (m.op === "edit") {
          const doc = docs.get(m.doc), lines = Array.isArray(m.lines) ? m.lines.map(String) : [];
          const fits = doc && Number.isInteger(m.from) && Number.isInteger(m.drop) && m.from >= 0 && m.drop >= 0 && m.from + m.drop <= doc.recs.length
            && (m.count === undefined || doc.recs.length - m.drop + lines.length === m.count);
          if (fits) reply({ doc: m.doc, n: m.n, ...doc.splice(m.from, m.drop, lines) });
          else { docs.delete(m.doc); reply({ doc: m.doc, n: m.n, lost: true }); }
        } else if (m.op === "close") docs.delete(m.doc);
      } catch (e) {
        reply({ doc: m.doc, n: m.n, problem: String(e?.message ?? e) });
      }
    };
    sockets.add(socket);
    socket.setEncoding("utf8");
    socket.setNoDelay(true);
    reply({ hello: HELLO });
    socket.on("data", (chunk) => {
      pending += chunk;
      if (pending.length > MAX_MESSAGE) { socket.destroy(); return; }
      for (let at; (at = pending.indexOf("\n")) >= 0;) {
        const message = attempt(() => JSON.parse(pending.slice(0, at)), null);
        pending = pending.slice(at + 1);
        if (!message || typeof message !== "object") { socket.destroy(); return; }
        busy = busy.then(() => handle(message));
      }
    });
    socket.on("close", () => { sockets.delete(socket); idleSince = Date.now(); });
    socket.on("error", () => {});
  });
  server.listen(0, "127.0.0.1", () => {
    // Written whole, then moved into place: a reader never sees half of it.
    mkdirSync(dirname(stateFile), { recursive: true });
    writeFileSync(`${stateFile}.${process.pid}`, JSON.stringify({ port: server.address().port, token, pid: process.pid }), { mode: 0o600 });
    renameSync(`${stateFile}.${process.pid}`, stateFile);
  });
  // Two started at once both get this far, and the state file names the one that wrote
  // last: the other leaves, and what was connected to it finds that one.
  setInterval(() => { if (taken() || (!sockets.size && Date.now() - idleSince > IDLE_MS)) quit(); }, 5000);
  // A changed script is a new protocol: the next connection starts the new one.
  watchFile(fileURLToPath(import.meta.url), { interval: 2000 }, quit);
  process.on("SIGTERM", quit);
  process.on("SIGINT", quit);
}

const [mode, target] = process.argv.slice(2);
if (mode === "--serve" && target) serve(target);
else if (mode === "--file" && target) {
  const print = (result) => process.stdout.write(JSON.stringify(result));
  if (!existsSync(target)) print({ ok: false, missing: true });
  else open(target, readFileSync(target, "utf8").split(/\r?\n/)).then(({ answer }) => print({ ok: true, ...answer }), (e) => print({ ok: false, problem: String(e?.message ?? e) }));
} else {
  process.stderr.write("usage: tokenize.mjs --serve <state file> | --file <path>\n");
  process.exitCode = 2;
}
