// The editor's groups: how they share its area, which tabs each holds, and every change to
// that. No herdr imports: test it with node.
// A layout is a group, { group: id }, or a split of the area among layouts side by side
// ("row") or one above the other ("column"):
//   { dir, parts: [layout, layout, ...], sizes: [share, share, ...] }   shares in any unit
// A group is { tabs: [Tab], active: Tab id or null } (the tabs' shape is in main.js).
// The whole of it is a state: { tree: layout, at: the id of the group with the keyboard,
// groups: { [id]: group } }.

export const MAX_TABS = 12; // per group
const MIN_SHARE = 0.1; // of a split, that dragging a border leaves each part beside it
const sum = (numbers) => numbers.reduce((a, b) => a + b, 0);
const plain = ({ preview: _preview, ...tab }) => tab;

export const groupsIn = (tree) => (tree.group !== undefined ? [tree.group] : tree.parts.flatMap(groupsIn));

// A group read from shared state: only the tabs that are tabs, and an active one that is there.
export function sanitize(open) {
  const tabs = Array.isArray(open?.tabs) ? open.tabs.filter((tab) => tab?.id && tab.kind && tab.path) : [];
  return { tabs, active: tabs.some((tab) => tab.id === open?.active) ? open.active : null };
}

function isLayout(tree) {
  if (typeof tree?.group === "string") return true;
  return (tree?.dir === "row" || tree?.dir === "column") && Array.isArray(tree.parts) && tree.parts.length > 1 && tree.parts.every(isLayout)
    && Array.isArray(tree.sizes) && tree.sizes.length === tree.parts.length && tree.sizes.every((n) => Number.isFinite(n) && n > 0);
}

// The state from what is kept of it: `here` is the group with the keyboard, `saved` the
// rest, { tree, at, rest: { [id]: group } }. Anything else is one group.
export function restore(saved, here) {
  const one = { tree: { group: "1" }, at: "1", groups: { "1": here } };
  if (!isLayout(saved?.tree) || typeof saved.at !== "string") return one;
  const ids = groupsIn(saved.tree);
  if (new Set(ids).size !== ids.length || !ids.includes(saved.at) || ids.some((id) => id !== saved.at && !saved.rest?.[id])) return one;
  return { tree: saved.tree, at: saved.at, groups: Object.fromEntries(ids.map((id) => [id, id === saved.at ? here : sanitize(saved.rest[id])])) };
}

// What restore() takes as `saved`; null for the one group it makes of nothing.
export function stored(state) {
  if (state.tree.group === "1") return null;
  const { [state.at]: _here, ...rest } = state.groups;
  return { tree: state.tree, at: state.at, rest };
}

// A group with a tab opened and shown. `keep`: the tab stays; without it the tab is a
// preview, which takes the place of the last one.
export function withTab(group, tab, keep) {
  const at = group.tabs.findIndex((had) => had.id === tab.id), preview = group.tabs.findIndex((had) => had.preview);
  const tabs = at >= 0 ? (keep ? group.tabs.map((had, i) => (i === at ? plain(tab) : had)) : group.tabs)
    : !keep && preview >= 0 ? group.tabs.map((had, i) => (i === preview ? { ...plain(tab), preview: true } : had))
    : [...group.tabs, keep ? plain(tab) : { ...plain(tab), preview: true }].slice(-MAX_TABS);
  return { tabs, active: tab.id };
}

// A group with a tab put before the tab now at `index` (after the last one, past the end),
// kept and shown. A tab the group already has moves there.
function withTabAt(group, tab, index) {
  const had = group.tabs.findIndex((other) => other.id === tab.id), tabs = group.tabs.filter((other) => other.id !== tab.id);
  // Taking it out first moves the places after its own down by one.
  tabs.splice(Math.max(0, Math.min(tabs.length, had >= 0 && had < index ? index - 1 : index)), 0, plain(tab));
  // Over the limit, the first of the other tabs goes.
  if (tabs.length > MAX_TABS) tabs.splice(tabs.findIndex((other) => other.id !== tab.id), 1);
  return { tabs, active: tab.id };
}

function withoutTab(group, id) {
  const at = group.tabs.findIndex((tab) => tab.id === id);
  if (at < 0) return group;
  const tabs = group.tabs.filter((tab) => tab.id !== id);
  return { tabs, active: group.active === id ? tabs[Math.min(at, tabs.length - 1)]?.id ?? null : group.active };
}

// The layout with a new group `id` on a side of group `at`: "left", "right", "up" or "down".
function split(tree, at, side, id) {
  const dir = side === "left" || side === "right" ? "row" : "column", first = side === "left" || side === "up";
  const pair = (old) => (first ? [{ group: id }, old] : [old, { group: id }]);
  if (tree.group !== undefined) return tree.group === at ? { dir, parts: pair(tree), sizes: [1, 1] } : tree;
  const i = tree.parts.findIndex((part) => part.group === at);
  if (i < 0 || tree.dir !== dir) return { ...tree, parts: tree.parts.map((part) => split(part, at, side, id)) };
  // Beside it in the split it is already part of: the two share what it had.
  const parts = [...tree.parts], sizes = [...tree.sizes];
  parts.splice(i, 1, ...pair(tree.parts[i]));
  sizes.splice(i, 1, tree.sizes[i] / 2, tree.sizes[i] / 2);
  return { dir, parts, sizes };
}

// The layout without a group, whose neighbors take its share; null when it was the only one.
function remove(tree, id) {
  if (tree.group !== undefined) return tree.group === id ? null : tree;
  const parts = [], sizes = [];
  tree.parts.forEach((part, i) => {
    const left = remove(part, id);
    if (!left) return;
    if (left.dir !== tree.dir) { parts.push(left); sizes.push(tree.sizes[i]); return; }
    // A split left inside one of its own direction is part of it.
    const total = sum(left.sizes);
    left.parts.forEach((inner, j) => { parts.push(inner); sizes.push(tree.sizes[i] * left.sizes[j] / total); });
  });
  return parts.length > 1 ? { dir: tree.dir, parts, sizes } : parts[0] ?? null;
}

// Where each group is, in shares of the whole area: { [id]: { x, y, w, h } }.
function rects(tree, box, out) {
  if (tree.group !== undefined) { out[tree.group] = box; return out; }
  const total = sum(tree.sizes);
  let used = 0;
  tree.parts.forEach((part, i) => {
    const share = tree.sizes[i] / total;
    rects(part, tree.dir === "row" ? { x: box.x + used * box.w, y: box.y, w: share * box.w, h: box.h } : { x: box.x, y: box.y + used * box.h, w: box.w, h: share * box.h }, out);
    used += share;
  });
  return out;
}

// The group that touches a group on a side ("left", "right", "up", "down"), level with its
// top left corner; null when that side is the editor's edge.
export function beside(tree, id, side) {
  const all = rects(tree, { x: 0, y: 0, w: 1, h: 1 }, {}), me = all[id], near = (a, b) => Math.abs(a - b) < 1e-6;
  if (!me) return null;
  const across = side === "left" || side === "right";
  const found = Object.entries(all).find(([other, r]) => other !== id
    && (side === "left" ? near(r.x + r.w, me.x) : side === "right" ? near(r.x, me.x + me.w) : side === "up" ? near(r.y + r.h, me.y) : near(r.y, me.y + me.h))
    && (across ? r.y < me.y + 1e-6 && r.y + r.h > me.y + 1e-6 : r.x < me.x + 1e-6 && r.x + r.w > me.x + 1e-6));
  return found?.[0] ?? null;
}

// The state with a new group on a side of group `gid`, showing `tab` and holding the keyboard.
export function divide(state, gid, side, tab) {
  let n = 1;
  while (state.groups[String(n)]) n++;
  const id = String(n);
  return { tree: split(state.tree, gid, side, id), at: id, groups: { ...state.groups, [id]: { tabs: [plain(tab)], active: tab.id } } };
}

// The state without a tab of a group. A group left empty goes too, unless it is the only
// one, and the keyboard it held goes to the group before it.
export function shut(state, gid, id) {
  const group = withoutTab(state.groups[gid], id);
  if (group.tabs.length || state.tree.group !== undefined) return { ...state, groups: { ...state.groups, [gid]: group } };
  const order = groupsIn(state.tree), i = order.indexOf(gid);
  const { [gid]: _gone, ...groups } = state.groups;
  return { tree: remove(state.tree, gid), at: state.at === gid ? order[i > 0 ? i - 1 : 1] : state.at, groups };
}

// The state after a dragged tab is let go over group `gid`: in it ("center"), among its tabs
// before the one at `index` ("tab"), or in a new group on that side of it. `from`: the group
// the tab was dragged out of, which it leaves; null for a file from elsewhere, which opens.
export function place(state, tab, from, gid, where, index) {
  if (where === "tab") {
    const next = { ...state, at: gid, groups: { ...state.groups, [gid]: withTabAt(state.groups[gid], tab, index) } };
    return from === null || from === gid ? next : shut(next, from, tab.id);
  }
  // Onto its own group, or beside it as the group's only tab: it is already there.
  if (from === gid && (where === "center" || state.groups[gid].tabs.length < 2)) return { ...state, at: gid };
  const next = where === "center" ? { ...state, at: gid, groups: { ...state.groups, [gid]: withTab(state.groups[gid], tab, true) } } : divide(state, gid, where, tab);
  return from === null ? next : shut(next, from, tab.id);
}

// Where a drop lands in a group, by the place under its tab bar (x and y as shares of that
// area): "center" is into the group, the others a new group on that side. The sides are
// VS Code's: a third left and right, a tenth above and below.
export function zone(x, y) {
  if (x < 1 / 3) return "left";
  if (x > 2 / 3) return "right";
  return y < 0.1 ? "up" : y > 0.9 ? "down" : "center";
}

// A split's sizes with the border after part `index` moved by `by`, a share of the split.
export function moved(sizes, index, by) {
  const total = sum(sizes), pair = sizes[index] + sizes[index + 1], least = Math.min(total * MIN_SHARE, pair / 2);
  const first = Math.max(least, Math.min(pair - least, sizes[index] + by * total));
  return sizes.map((n, i) => (i === index ? first : i === index + 1 ? pair - first : n));
}

// The layout with new sizes for the split at `path` (part indexes from the top); the same
// layout when no split of that many parts is there.
export function withSizes(tree, path, sizes) {
  if (tree.group !== undefined) return tree;
  if (!path.length) return sizes.length === tree.parts.length ? { ...tree, sizes } : tree;
  return { ...tree, parts: tree.parts.map((part, i) => (i === path[0] ? withSizes(part, path.slice(1), sizes) : part)) };
}
