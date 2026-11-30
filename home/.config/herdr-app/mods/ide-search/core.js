// The search panel's dealings with ripgrep: the arguments for a query, and reading what it
// prints. No herdr imports, so `node` can run it.

// `options`: { matchCase, word, regex }; `ignore`: .gitignore lines to skip (from "ide.settings").
// The folder is named ("."): without a path ripgrep may wait on its input instead.
export function rgArgs(query, { matchCase, word, regex }, ignore) {
  return [
    "--line-number", "--column", "--no-heading", "--color", "never", "--null", "--hidden",
    "--max-count", "100", "--max-columns", "400", "--max-columns-preview", "--max-filesize", "2M",
    ...(matchCase ? [] : ["-i"]), ...(regex ? [] : ["-F"]), ...(word ? ["-w"] : []),
    ...ignore.flatMap((line) => ["-g", `!${line}`]),
    "-e", query, ".",
  ];
}

// "path NUL line:column:text" lines -> [{ path, line, text }]. `cut`: the output was cut off,
// so its last line may be half a line.
export function parseMatches(stdout, cut) {
  const lines = stdout.split("\n");
  if (cut) lines.pop();
  const matches = [];
  for (const raw of lines) {
    // The text is whatever follows, a CRLF file's carriage return included: "." would stop at it.
    const found = /^([^\0]+)\0(\d+):\d+:([\s\S]*)$/.exec(raw);
    if (found) matches.push({ path: found[1].replace(/^\.\//, ""), line: Number(found[2]), text: found[3].replace(/\r$/, "") });
  }
  return matches;
}

// [{ path, matches }] by path, each file's matches by line.
export function byFile(matches) {
  const files = new Map();
  for (const match of matches) {
    if (!files.has(match.path)) files.set(match.path, []);
    files.get(match.path).push(match);
  }
  return [...files].map(([path, found]) => ({ path, matches: found.sort((a, b) => a.line - b.line) })).sort((a, b) => a.path.localeCompare(b.path));
}

const LEAD = 20, TAIL = 240; // characters kept before and after a match

// Where the query is in a matched line: { before, hit, after, column }, cut so the match
// shows in a narrow panel; column counts characters from 1. ripgrep reports bytes, so the
// match is found again here. A pattern JavaScript reads differently leaves the line unmarked
// (hit ""), at column 1.
export function mark(text, query, { matchCase, word, regex }) {
  let at = -1, length = 0;
  if (!regex && !word) {
    at = (matchCase ? text : text.toLowerCase()).indexOf(matchCase ? query : query.toLowerCase());
    length = query.length;
  } else {
    try {
      const source = regex ? query : query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      const found = new RegExp(word ? `\\b(?:${source})\\b` : source, matchCase ? "" : "i").exec(text);
      if (found?.[0].length) { at = found.index; length = found[0].length; }
    } catch {
      // ripgrep took the pattern and JavaScript does not: the line shows unmarked.
    }
  }
  if (at < 0) return { before: text.trimStart().slice(0, TAIL), hit: "", after: "", column: 1 };
  const lead = text.slice(0, at).trimStart();
  return {
    before: lead.length > LEAD + 4 ? `…${lead.slice(-LEAD)}` : lead,
    hit: text.slice(at, at + length),
    after: text.slice(at + length, at + length + TAIL),
    column: at + 1,
  };
}
