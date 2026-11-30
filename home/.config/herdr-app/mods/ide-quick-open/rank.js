// Quick open's matching. Every word of the query must be found in a path, as a run of
// letters or, failing that, as its letters in order. A hit in the file's name beats one in
// its folders, a run beats scattered letters, a hit on a whole word or at the start of one
// beats one inside it, and a shorter path wins a tie. No herdr imports, so `node` can run it.

// "button.tsx:42:7" asks for a place too: { text, line, column }, line null without one.
export function parseQuery(raw) {
  const at = /^(.*?):(\d+)(?::(\d+))?:?$/.exec(raw.trim());
  if (!at) return { text: raw.trim(), line: null, column: 1 };
  return { text: at[1].trim(), line: Number(at[2]), column: at[3] ? Number(at[3]) : 1 };
}

// Lowercased once: ranking runs on every keystroke.
export function prepare(paths) {
  return paths.map((path) => ({ path, lower: path.toLowerCase(), nameAt: path.lastIndexOf("/") + 1 }));
}

const EDGES = "/._- ";
const starts = (text, at) => at === 0 || EDGES.includes(text[at - 1]);
const ends = (text, at) => at === text.length || EDGES.includes(text[at]);

// One word against text[from..]: { score, positions } or null. A run is found before
// scattered letters are tried; a run that is a whole word ("button" in "button.tsx", not in
// "buttons.md") scores highest.
function matchWord(text, from, word) {
  const run = text.indexOf(word, from);
  if (run >= 0) {
    const positions = Array.from(word, (_letter, i) => run + i);
    return { score: 100 + (starts(text, run) ? 40 : 0) + (ends(text, run + word.length) ? 20 : 0) - Math.min(30, run - from), positions };
  }
  const positions = [];
  let at = from, score = 20;
  for (const letter of word) {
    at = text.indexOf(letter, at);
    if (at < 0) return null;
    if (positions.length && positions[positions.length - 1] === at - 1) score += 4;
    else if (starts(text, at)) score += 6;
    positions.push(at++);
  }
  return { score, positions };
}

// `words`: the query, lowercased and split on spaces. Answers { score, positions } (indices
// into the path of the matched letters) or null when a word is missing.
export function match(item, words) {
  let score = 0;
  const positions = [];
  for (const word of words) {
    const inName = matchWord(item.lower, item.nameAt, word);
    const found = inName ? { score: inName.score + 200, positions: inName.positions } : matchWord(item.lower, 0, word);
    if (!found) return null;
    score += found.score;
    positions.push(...found.positions);
  }
  return { score: score - item.path.length / 100, positions };
}

export const wordsOf = (text) => text.toLowerCase().split(/\s+/).filter(Boolean);

// The best `limit` of `scored` ([{ item, score, positions }]), best first.
export function best(scored, limit) {
  return scored.sort((a, b) => b.score - a.score || a.item.path.localeCompare(b.item.path)).slice(0, limit);
}
