// "files.exclude" matching, by VS Code's glob subset: "**/" is any folders or none, "**"
// anything, "*" and "?" stay inside one name, "{a,b}" is either. A pattern is matched against
// the whole path from the folder's root, so "README.md" hides only the top one and
// "**/README.md" every one.
function globToRegExp(glob) {
  const g = glob.replace(/\/+$/, "");
  let re = "", braces = 0;
  for (let i = 0; i < g.length; i++) {
    const c = g[i];
    if (c === "*" && g[i + 1] === "*") {
      if (g[i + 2] === "/") { re += "(?:.*/)?"; i += 2; }
      else { re += ".*"; i += 1; }
    } else if (c === "*") re += "[^/]*";
    else if (c === "?") re += "[^/]";
    else if (c === "{") { re += "(?:"; braces++; }
    else if (c === "}" && braces) { re += ")"; braces--; }
    else if (c === "," && braces) re += "|";
    else re += c.replace(/[.+^$()|[\]\\{}]/, "\\$&");
  }
  return new RegExp(`^${re}$`);
}

// `exclude`: { glob: boolean }, as "ide.settings" carries it. Answers hides(path from the root).
export function excluder(exclude) {
  const patterns = Object.entries(exclude).filter(([, on]) => on === true).map(([glob]) => globToRegExp(glob));
  return (path) => patterns.some((re) => re.test(path));
}
