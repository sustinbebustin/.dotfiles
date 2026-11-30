// What the bottom panel reads out of program output: listening ports, a folder's checks, and
// the problems those checks print. No herdr imports, so `node` can run it.

const base = (path) => path.split("/").pop();
const dirOf = (path) => (path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "");
const within = (dir, parent) => parent === "" || dir === parent || dir.startsWith(`${parent}/`);

// `lsof -nP -iTCP -sTCP:LISTEN -F pcn` (p<pid>, c<command>, n<host:port> lines) or
// `ss -Hltnp` ("LISTEN 0 511 127.0.0.1:3000 0.0.0.0:* users:(("node",pid=1,fd=2))").
// Answers one { port, hosts, pid, command } per port; pid and command are null when the
// listing doesn't say (another user's program).
export function parsePorts(text) {
  const ports = new Map();
  const add = (address, pid, command) => {
    const at = /^(.*):(\d+)$/.exec(address ?? "");
    if (!at) return;
    const port = Number(at[2]), host = at[1].replace(/^\[|\]$/g, ""), had = ports.get(port);
    if (!had) ports.set(port, { port, hosts: [host], pid, command });
    else if (!had.hosts.includes(host)) had.hosts.push(host);
  };
  let pid = null, command = null;
  for (const line of text.split("\n")) {
    if (line.startsWith("LISTEN")) {
      const user = /\("([^"]*)",pid=(\d+)/.exec(line);
      add(line.trim().split(/\s+/)[3], user ? Number(user[2]) : null, user ? user[1] : null);
    } else if (line[0] === "p") { pid = Number(line.slice(1)); command = null; }
    else if (line[0] === "c") command = line.slice(1);
    else if (line[0] === "n") add(line.slice(1), pid, command);
  }
  return [...ports.values()].sort((a, b) => a.port - b.port);
}

// p<pid> / n<folder> lines -> Map(pid -> the folder that program runs in).
export function parseFolders(text) {
  const folders = new Map();
  let pid = null;
  for (const line of text.split("\n")) {
    if (line[0] === "p") pid = Number(line.slice(1));
    else if (line[0] === "n" && pid !== null && line.length > 1) folders.set(pid, line.slice(1));
  }
  return folders;
}

const TYPECHECK = ["typecheck", "type-check", "check-types", "tsc"], LINT = ["lint:check", "lint"];
const MANAGERS = { "pnpm-lock.yaml": "pnpm", "yarn.lock": "yarn", "bun.lockb": "bun", "bun.lock": "bun", "package-lock.json": "npm" };
export const CHECK_FILES = ["package.json", "go.mod", ...Object.keys(MANAGERS)];

// A folder's checks: each package.json's typecheck and lint scripts, run with the package
// manager whose lockfile is nearest above, and `go vet` for each go.mod.
// `found`: every CHECK_FILES path near the folder, from its root; `scripts`: each
// package.json path -> its "scripts". Answers [{ dir, label, command, args }] (dir "" is the root).
export function checksFrom(found, scripts) {
  const managers = found.filter((path) => MANAGERS[base(path)]).map((path) => ({ dir: dirOf(path), name: MANAGERS[base(path)] })).sort((a, b) => b.dir.length - a.dir.length);
  const checks = [], covered = [];
  // Shortest first: a folder is met before anything inside it.
  for (const path of found.filter((p) => base(p) === "package.json").sort((a, b) => a.length - b.length)) {
    const dir = dirOf(path), own = scripts[path] ?? {};
    // A workspace's root package runs its members' checks: don't run them twice.
    if (covered.some((parent) => within(dir, parent))) continue;
    const names = [TYPECHECK.find((name) => own[name]), LINT.find((name) => own[name])].filter(Boolean);
    if (!names.length) continue;
    covered.push(dir);
    const manager = managers.find((m) => within(dir, m.dir))?.name ?? "npm";
    for (const name of names) checks.push({ dir, label: `${manager} run ${name}`, command: manager, args: ["run", name] });
  }
  for (const path of found.filter((p) => base(p) === "go.mod")) checks.push({ dir: dirOf(path), label: "go vet ./...", command: "go", args: ["vet", "./..."] });
  return checks.sort((a, b) => a.dir.localeCompare(b.dir));
}

// eslint-disable-next-line no-control-regex -- the escape byte of a color code
const ANSI = /\x1b\[[0-9;]*[A-Za-z]/g;
// In front of a line: "@scope/pkg:lint: " from turbo relaying a package's output, "vet: " from go vet.
const RELAYED = /^(?:[@\w./-]+:[A-Za-z][\w#-]*: |vet: )/;
const TSC = /^(.+?)\((\d+),(\d+)\): (error|warning) (TS\d+: .*)$/;
const TSC_PRETTY = /^(.+?):(\d+):(\d+) - (error|warning) (TS\d+: .*)$/;
const PLACED = /^([^\s:][^:]*):(\d+):(\d+):?\s+(?:(error|warning)\b:?\s*)?(.+)$/; // go vet, compilers, "unix" lint formats
const FILE_LINE = /^(\/\S.*|[\w.@-][\w./@-]*\.\w+)$/; // ESLint's default format: the file alone on a line,
const UNDER_FILE = /^\s+(\d+):(\d+)\s+(error|warning)\s+(.+?)\s*$/; // then its problems indented
const OX_SAYS = /^\s*([×✖⚠!])\s+(.+)$/, OX_PLACE = /─\[(.+?):(\d+):(\d+)\]/; // oxlint: the message, then "╭─[file:line:col]"

// The problems in a check's output: [{ file, line, column, severity, message }], file as printed.
export function parseProblems(output) {
  const problems = [], seen = new Set();
  const add = (file, line, column, severity, message) => {
    const problem = { file: file.replace(/^\.\//, ""), line: Number(line), column: Number(column), severity: severity ?? "error", message: message.trim() };
    const id = JSON.stringify(problem);
    if (!seen.has(id)) { seen.add(id); problems.push(problem); }
  };
  let file = null, said = null;
  for (const raw of output.replace(ANSI, "").split("\n")) {
    const line = raw.replace(/\r$/, "").replace(RELAYED, "");
    let m;
    if ((m = TSC.exec(line)) || (m = TSC_PRETTY.exec(line))) add(m[1], m[2], m[3], m[4], m[5]);
    else if ((m = OX_PLACE.exec(line)) && said) { add(m[1], m[2], m[3], said.severity, said.message); said = null; }
    else if ((m = OX_SAYS.exec(line))) said = { severity: m[1] === "⚠" || m[1] === "!" ? "warning" : "error", message: m[2] };
    else if ((m = UNDER_FILE.exec(line)) && file) add(file, m[1], m[2], m[3], m[4]);
    else if ((m = PLACED.exec(line)) && /[./]/.test(m[1])) add(m[1], m[2], m[3], m[4], m[5]);
    else if ((m = FILE_LINE.exec(line))) file = m[1];
  }
  return problems;
}

// Where a problem's file is, from the workspace root, or null when that can't be told.
// `dir`: the check's folder from the root, `folder` its absolute path, `files`: every file
// in it (from `folder`), or null when they couldn't be listed and the path is trusted.
// A monorepo's runner prints paths from each package: one that matches a single file by
// its ending is that file.
export function placeOf(file, dir, folder, files) {
  let path = file;
  if (path.startsWith("/")) {
    if (!path.startsWith(`${folder}/`)) return null;
    path = path.slice(folder.length + 1);
  }
  const fromRoot = (found) => (dir ? `${dir}/${found}` : found);
  if (!files || files.includes(path)) return fromRoot(path);
  const ending = files.filter((had) => had.endsWith(`/${path}`));
  return ending.length === 1 ? fromRoot(ending[0]) : null;
}
