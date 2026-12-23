// Package dangerousrm is the floor under recursive deletes: the few targets no
// session should remove, whatever the reason.
//
//   - Denied: `/`, anything directly under it (`/etc`, `/home`, `/tmp`), the
//     home directory, and anything directly under that (`~/dev`, `~/.ssh`).
//     A glob that empties one counts as the directory: `rm -rf ~/*`. Any
//     glob over `/` or the home directory itself does too: `rm -rf ~/d*`.
//   - Asked: a repository's `.git` directory, whether named, emptied or
//     matched by a glob (`.git/*`, `.g*`), and a directory that is the root of
//     a repository, unless it sits in a temporary location, where a clone is
//     scratch.
//
// Everything else is deliberately not this rule's business. Whether deleting
// `build/`, a scratch directory or a stale checkout is right depends on what
// the session is doing, which a hook cannot see and the harness's own checks
// can; a guard that asked about each of them only taught its user to approve
// without reading.
//
// It is a tripwire for `rm -r` and an unfiltered `find -delete` written out
// with targets the reader can work out (see package shell); a target held in
// a variable the command does not set is left alone.
package dangerousrm

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// Name identifies this rule to the dispatcher.
const Name = "block-dangerous-rm"

// Check returns the worst verdict over the command's recursive deletes.
func Check(req *hook.Request) hook.Verdict {
	home := req.HomeDir()
	var verdicts []hook.Verdict
	calls := req.Calls()
	for i := range calls {
		c := &calls[i]
		var targets []string
		filtered := false
		switch c.Name() {
		case "rm":
			targets = rmTargets(c.Args[1:])
		case "find":
			targets, filtered = findTargets(c.Args[1:])
		}
		for _, t := range targets {
			target, ok := place(t, c.Dir)
			if !ok {
				continue
			}
			if v, hit := judge(target, home, filtered); hit {
				verdicts = append(verdicts, v)
			}
		}
	}
	return hook.Merge(verdicts)
}

// recursiveFlag is rm's long option. rm takes any prefix of it that fits no
// other option, down to `--r`.
const recursiveFlag = "--recursive"

// rmTargets returns the literal operands of a recursive rm, and nothing for
// one that is not recursive.
func rmTargets(args []shell.Arg) []string {
	recursive := false
	var targets []string
	for i, a := range args {
		if !a.Literal {
			continue
		}
		switch {
		case a.Text == "--":
			for _, rest := range args[i+1:] {
				if rest.Literal {
					targets = append(targets, rest.Text)
				}
			}
			if recursive {
				return targets
			}
			return nil
		case len(a.Text) > 2 && strings.HasPrefix(recursiveFlag, a.Text):
			recursive = true
		case strings.HasPrefix(a.Text, "--"):
		case strings.HasPrefix(a.Text, "-") && len(a.Text) > 1:
			recursive = recursive || strings.ContainsAny(a.Text, "rR")
		default:
			targets = append(targets, a.Text)
		}
	}
	if !recursive {
		return nil
	}
	return targets
}

// findQuiet are the find expression words that select next to nothing, so an
// expression made only of them and -delete removes the bulk of what is under
// the starting points. The value is how many words follow as their argument.
var findQuiet = map[string]int{
	"-depth": 0, "-d": 0, "-print": 0, "-print0": 0, "-xdev": 0, "-mount": 0, "-follow": 0, "-noleaf": 0,
	"-mindepth": 1, "-maxdepth": 1, "-type": 1, "-xtype": 1,
	"-true": 0, "(": 0, ")": 0, "-o": 0, "-or": 0, "-a": 0, "-and": 0,
	"-ignore_readdir_race": 0, "-noignore_readdir_race": 0,
}

// findNameTests match by name, and select everything when the name is `*`.
var findNameTests = map[string]bool{"-name": true, "-iname": true, "-path": true, "-ipath": true, "-wholename": true}

// execWrappers may stand in front of the command find runs.
var execWrappers = map[string]bool{"sudo": true, "doas": true, "command": true, "env": true, "nice": true}

// findOptions come before the starting points and are not part of the
// expression. -D takes the next word, and -O its level in the same one.
var findOptions = map[string]bool{"--": true, "-H": true, "-L": true, "-P": true}

// findTargets returns the starting points of a find call that deletes what it
// matches, which is the directory it runs in when it names none. filtered
// reports that the expression also tests what it matches (-name, -mtime,
// -size), so only part of each tree goes.
func findTargets(args []shell.Arg) (targets []string, filtered bool) {
	deletes := false
	expr := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			if expr {
				filtered = true
			}
			continue
		}
		quiet, isQuiet := findQuiet[a.Text]
		switch {
		case !expr && (findOptions[a.Text] || strings.HasPrefix(a.Text, "-O")):
		case !expr && a.Text == "-D":
			i++
		case !expr && !strings.HasPrefix(a.Text, "-") && a.Text != "(" && a.Text != "!":
			targets = append(targets, a.Text)
		case isQuiet:
			expr = true
			i += quiet
		case findNameTests[a.Text] && i+1 < len(args) && args[i+1].Literal && args[i+1].Text == "*":
			expr = true
			i++
		case a.Text == "-delete":
			deletes, expr = true, true
		case a.Text == "-exec" || a.Text == "-execdir" || a.Text == "-ok" || a.Text == "-okdir":
			expr = true
			j := i + 1
			for j < len(args) && args[j].Literal && execWrappers[path.Base(args[j].Text)] {
				j++
			}
			if j < len(args) && args[j].Literal && path.Base(args[j].Text) == "rm" {
				deletes = true
			}
			i = endOfExec(args, i+1)
		default:
			expr, filtered = true, true
		}
	}
	if !deletes {
		return nil, false
	}
	if len(targets) == 0 {
		targets = []string{"."}
	}
	return targets, filtered
}

// endOfExec returns the index of the `;` or `+` that ends the -exec command
// starting at i, or len(args) when nothing ends it.
func endOfExec(args []shell.Arg, i int) int {
	for ; i < len(args); i++ {
		if a := args[i]; a.Literal && (a.Text == ";" || a.Text == "+") {
			break
		}
	}
	return i
}

// sweep is how much of a directory a delete takes.
type sweep int

const (
	// whole is the directory itself.
	whole sweep = iota
	// contents is a glob over everything in it, or every dot entry (`dir/*`,
	// `dir/.*`): the directory stays, emptied.
	contents
	// some is a glob over part of it (`dir/old-*`).
	some
)

// target is one thing a delete removes.
type target struct {
	// dir is the absolute directory removed or swept.
	dir   string
	sweep sweep
	// pattern is the glob a sweep matches entries of dir with.
	pattern string
}

// everything are the globs that match every entry, or every dot entry, of a
// directory.
var everything = map[string]bool{".[!.]*": true, ".[^.]*": true, "[!.]*": true, "[^.]*": true, "..?*": true}

// matchesEverything reports a glob over every entry, or every dot entry, of a
// directory.
func matchesEverything(part string) bool {
	return everything[part] || (part != "." && part != ".." && strings.Trim(part, "*.?") == "")
}

// place returns what a target names, given where the call runs. From the
// first part of the path that holds a glob, the rest is a pattern over the
// directory before it: `~/dev/*` empties ~/dev, `~/*/*` empties home a level
// further down, and `~/dev/*/node_modules` takes some of ~/dev. It fails for a
// relative target when the directory is unknown.
func place(name, dir string) (target, bool) {
	if name == "" {
		return target{}, false
	}
	t := target{}
	parts := strings.Split(strings.TrimRight(name, "/"), "/")
	for i, part := range parts {
		if !strings.ContainsAny(part, "*?[") {
			continue
		}
		t.pattern, t.sweep = strings.Join(parts[i:], "/"), contents
		for _, rest := range parts[i:] {
			if !matchesEverything(rest) {
				t.sweep = some
			}
		}
		name = strings.Join(parts[:i], "/")
		switch {
		case name == "" && i > 0:
			name = "/"
		case name == "":
			name = "."
		}
		break
	}
	if !filepath.IsAbs(name) {
		if dir == "" {
			return target{}, false
		}
		name = filepath.Join(dir, name)
	}
	t.dir = filepath.Clean(name)
	return t, true
}

// takesGit reports a glob that matches a directory's `.git`. A glob matches a
// dot entry only when it starts with the dot itself.
func (t target) takesGit() bool {
	if !strings.HasPrefix(t.pattern, ".") || strings.Contains(t.pattern, "/") {
		return false
	}
	ok, err := path.Match(strings.ReplaceAll(t.pattern, "[!", "[^"), ".git")
	return err == nil && ok
}

// tempRoots hold scratch, where deleting a clone needs no question.
func tempRoots(home string) []string {
	roots := []string{"/tmp", "/var/tmp", "/private/tmp", os.TempDir()}
	if home != "" {
		roots = append(roots, filepath.Join(home, ".cache"))
	}
	return roots
}

// isRepoRoot reports whether dir holds a `.git` directory. A worktree's `.git`
// is a file, and removing a worktree loses no history. It is a variable so
// tests can answer without a repository.
var isRepoRoot = func(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// judge applies the floor to one target. A delete can take only part of its
// directory: filtered is a find that removes what its tests match, and a
// sweep is a glob over the entries. Every one of those is denied at `/` and
// the home directory, where no part is a reasonable thing to remove
// wholesale. One level down, emptying the directory is denied like removing
// it, and a filtered find or a glob over some entries is left alone.
//
// A repository is asked about when the delete takes its `.git`: the
// directory itself, `.git` or its contents, or a glob that matches `.git`.
func judge(t target, home string, filtered bool) (hook.Verdict, bool) {
	dir := t.dir
	parent := filepath.Dir(dir)
	switch {
	case dir == "/" || (home != "" && dir == home):
		return floor(dir), true
	case filtered:
		return hook.Verdict{}, false
	case t.sweep != some && (parent == "/" || (home != "" && (parent == home || strings.HasPrefix(home, dir+"/")))):
		return floor(dir), true
	}
	for _, root := range tempRoots(home) {
		if strings.HasPrefix(dir, root+"/") {
			return hook.Verdict{}, false
		}
	}
	history := func(gitDir string) (hook.Verdict, bool) {
		return hook.Asked(fmt.Sprintf("This deletes %s, a repository's whole history and every unpushed "+
			"commit in it - allow?", gitDir)), true
	}
	switch {
	case t.sweep != some && filepath.Base(dir) == ".git":
		return history(dir)
	case t.sweep != whole && t.takesGit() && isRepoRoot(dir):
		return history(filepath.Join(dir, ".git"))
	case t.sweep == some && strings.Contains(t.pattern, "/") && path.Base(t.pattern) == ".git":
		// `*/.git`: the history of every repository the glob reaches.
		return history(filepath.Join(dir, t.pattern))
	case t.sweep == whole && isRepoRoot(dir):
		return hook.Asked(fmt.Sprintf("This deletes %s, the root of a git repository, with its history and "+
			"any unpushed work - allow?", dir)), true
	}
	return hook.Verdict{}, false
}

func floor(dir string) hook.Verdict {
	return hook.Denied(fmt.Sprintf("Blocked: this recursively deletes %s, which is the filesystem root, the "+
		"home directory, or a top-level directory of one of them. Nothing was deleted. Name the "+
		"subdirectory that should go; if %s itself really must be removed, the user has to do it.", dir, dir))
}
