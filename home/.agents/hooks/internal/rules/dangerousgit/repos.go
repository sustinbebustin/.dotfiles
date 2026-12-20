package dangerousgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
	"agent-hooks/internal/rules/dangerousrm"
	"agent-hooks/internal/shellast"
)

// repoWaiver waives a remote operation's prompt when the call provably writes
// to a GitHub repository the machine-local config lists for that operation
// (config.RepoOps): `git push origin main` in a clone of a listed repository,
// `gh pr merge 12 -R owner/name`. It adds to the session's grant and is read
// by the same checks (checkRefspec, checkGh), so only the plain form of each
// operation is waived: a forced, deleting or unreadable push still asks.
//
// The proof is the repository the call writes to, read from the call itself
// and from the remotes of the repository it runs in, so everything that could
// change either between the hook and the run is ruled out: the call is the
// tool call itself and not a script handed to another shell; every word of it
// is literal text; nothing in the command binds GIT_*, GH_*, PATH, HOME or
// XDG_CONFIG_HOME (which move git to another repository, gh to another
// repository or host, or swap the program or its global config), and the hook's
// environment sets no repository either; the command defines no git or gh of
// its own; and every call in it is on an allowlist of calls that cannot change
// a remote, git config or a repository on disk, with no output to a file
// (onlyQuietCalls). Where the shell is comes from dangerousrm's resolver, which
// fails closed on a cd that may not have run.
//
// What is left is what no command text shows, and listing a repository means
// accepting it: a process outside the command, or the repository's own hooks
// on a commit, rewriting the remotes between the hook and the run, and a
// symlink in the path, which is followed as the text reads.
//
// A nil *repoWaiver waives nothing.
type repoWaiver struct {
	repos   map[string]grant.Ops
	where   dangerousrm.Locator
	remotes map[string]remoteRead
}

// repoRemotes are what git and gh read from one repository's config to decide
// where a call writes.
type repoRemotes struct {
	// urls maps each remote's name to every fetch and push URL it has.
	urls map[string][]string
	// ghResolved are the remote.<name>.gh-resolved values: the default
	// repository `gh repo set-default` chose. Any value but "base" names a
	// repository gh uses in place of the remotes' own, such as a fork's
	// parent.
	ghResolved []string
}

// remoteRead caches one directory's remotes; ok is false when they could not
// be read.
type remoteRead struct {
	remotes repoRemotes
	ok      bool
}

// readRemotes returns the remotes of the repository dir is in, URLs as git
// resolves them (url.*.insteadOf and pushurl applied). It is a variable so
// tests can supply remotes without a repository.
var readRemotes = gitRemotes

// remoteReadTimeout bounds every git call reading one directory's remotes.
const remoteReadTimeout = 2 * time.Second

func gitRemotes(dir string) (repoRemotes, error) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteReadTimeout)
	defer cancel()
	// git runs git in dir and returns its non-empty output lines. none is an
	// exit status that means an empty answer, not a failure.
	git := func(none int, args ...string) ([]string, error) {
		full := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-C", dir}, args...)
		out, err := exec.CommandContext(ctx, "git", full...).Output()
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == none {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("git %s: %w", strings.Join(full, " "), err)
		}
		var lines []string
		for line := range strings.Lines(string(out)) {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
		return lines, nil
	}
	names, err := git(-1, "remote")
	if err != nil {
		return repoRemotes{}, err
	}
	r := repoRemotes{urls: make(map[string][]string, len(names))}
	for _, name := range names {
		var fetch, push []string
		if fetch, err = git(-1, "remote", "get-url", "--all", "--", name); err != nil {
			return repoRemotes{}, err
		}
		if push, err = git(-1, "remote", "get-url", "--push", "--all", "--", name); err != nil {
			return repoRemotes{}, err
		}
		r.urls[name] = append(fetch, push...)
	}
	// `git config --get-regexp` exits 1 when nothing matches.
	resolved, err := git(1, "config", "--get-regexp", `^remote\..*\.gh-resolved$`)
	if err != nil {
		return repoRemotes{}, err
	}
	for _, line := range resolved {
		_, value, _ := strings.Cut(line, " ")
		r.ghResolved = append(r.ghResolved, value)
	}
	return r, nil
}

// repoPlaceEnv are the variables that, set in the hook's environment (which
// the command inherits), point git or gh at a repository or host other than
// the one the call's directory and words name.
var repoPlaceEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GH_REPO", "GH_HOST"}

// repoMovingEnv are the variables that, bound anywhere in the command, change
// which program runs or which global config it reads.
var repoMovingEnv = []string{"PATH", "HOME", "XDG_CONFIG_HOME"}

// quietGit are the git subcommands that leave remotes, config, the checked-out
// branch and the repository's location as they are and write no file a caller
// names. A commit or add runs the repository's own hooks and filters, which
// were in place when the remotes were read.
var quietGit = map[string]bool{"add": true, "commit": true, "push": true, "status": true, "rev-parse": true}

// quietGitArgs reports whether the subcommands that are quiet only with some
// arguments have them: log, diff and show without --output (which git also
// takes abbreviated, `--outp=f`), and remote only listing.
func quietGitArgs(sub string, rest []string) bool {
	switch sub {
	case "log", "diff", "show":
		return !slices.ContainsFunc(rest, func(a string) bool {
			const output = "--output"
			name, _, _ := strings.Cut(a, "=")
			return len(name) > len("--o") && len(name) <= len(output) && output[:len(name)] == name
		})
	case "remote":
		return !slices.ContainsFunc(rest, func(a string) bool { return a != "-v" && a != "--verbose" })
	}
	return false
}

// quietGh are the gh commands a waived call may sit beside: the waivable ones
// and those that only read.
var quietGh = map[string]bool{
	"pr merge": true, "release create": true, "workflow run": true,
	"pr view": true, "pr checks": true, "pr status": true, "pr list": true, "pr diff": true,
	"run view": true, "run watch": true, "run list": true,
	"release view": true, "release list": true, "workflow view": true, "workflow list": true,
}

// quietCommands are the other commands a waived call may sit beside: cd, which
// moves only the shell and which the resolver follows, and commands that
// write no file whatever their arguments. Filters that can (sort -o, sed's w,
// awk's print >, tee) and rg, whose --pre runs a program, are left out.
var quietCommands = map[string]bool{
	"cd": true, "true": true, ":": true, "echo": true, "printf": true, "cat": true, "sleep": true,
	"head": true, "tail": true, "grep": true, "wc": true, "jq": true,
}

// onlyQuietCalls reports whether every call in file is one that cannot change
// a remote, git config, or a repository on disk, named without a wrapper, and
// no output goes to a file. The remotes are read before the command runs, so
// this is an allowlist: a deny-list of what may change them loses to quoting
// (`.g""it/config`), to any program that writes files, and to every script.
func onlyQuietCalls(file *syntax.File) bool {
	quiet := true
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Redirect:
			quiet = quiet && harmlessRedirect(x)
		case *syntax.CallExpr:
			quiet = quiet && quietCall(x)
		}
		return quiet
	})
	return quiet
}

func quietCall(c *syntax.CallExpr) bool {
	if len(c.Args) == 0 {
		// Assignments alone; the census rules out the variables that matter.
		return true
	}
	words, ok := shellast.ExpandBraces(c.Args)
	if !ok || !plainWord(words[0]) {
		return false
	}
	args := make([]string, len(words)-1)
	for i, w := range words[1:] {
		args[i] = shellast.WordLit(w)
	}
	switch name := shellast.WordLit(words[0]); name {
	case "git":
		at := shellast.GitSubcommandIndex(args)
		return at >= 0 && plainWord(words[at+1]) && (quietGit[args[at]] || quietGitArgs(args[at], args[at+1:]))
	case "gh":
		return len(args) > 1 && plainWord(words[1]) && plainWord(words[2]) && quietGh[args[0]+" "+args[1]]
	default:
		return quietCommands[name]
	}
}

func plainWord(w *syntax.Word) bool { return shellast.IsLiteral(w) && shellast.IsOneArgument(w) }

// fdTarget matches a `>&` target that names a file descriptor, or closes one.
var fdTarget = regexp.MustCompile(`^(\d+|-)$`)

// harmlessRedirect reports whether r reads, duplicates a descriptor, or
// writes only to /dev/null.
func harmlessRedirect(r *syntax.Redirect) bool {
	target := ""
	if r.Word != nil && shellast.IsLiteral(r.Word) {
		target = shellast.WordLit(r.Word)
	}
	switch r.Op {
	case syntax.RdrIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.DplIn:
		return true
	case syntax.DplOut:
		return fdTarget.MatchString(target)
	case syntax.RdrOut, syntax.AppOut, syntax.RdrAll, syntax.AppAll, syntax.RdrClob:
		return target == "/dev/null"
	}
	return false
}

func newRepoWaiver(req *hook.Request, file *syntax.File, vars shellast.Census) *repoWaiver {
	if len(req.Config.RepoOps) == 0 || req.Origin != hook.Direct || vars.Opaque {
		return nil
	}
	for name := range vars.Sites {
		if strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "GH_") || slices.Contains(repoMovingEnv, name) {
			return nil
		}
	}
	for _, name := range repoPlaceEnv {
		if os.Getenv(name) != "" {
			return nil
		}
	}
	if !onlyQuietCalls(file) {
		return nil
	}
	where := dangerousrm.Locate(req, file)
	if where.Redefines("git") || where.Redefines("gh") {
		return nil
	}
	return &repoWaiver{repos: req.Config.RepoOps, where: where, remotes: map[string]remoteRead{}}
}

// grants returns the operations waived for the call c to command (git or gh),
// whose words after the command name are operands, rendered as args.
func (w *repoWaiver) grants(c *syntax.CallExpr, command string, operands []*syntax.Word, args []string) grant.Ops {
	if w == nil {
		return nil
	}
	for _, o := range operands {
		if !shellast.IsLiteral(o) || !shellast.IsOneArgument(o) {
			return nil
		}
	}
	var repos []string
	var ok bool
	switch command {
	case "git":
		repos, ok = w.pushRepos(c, args)
	case "gh":
		repos, ok = w.ghRepos(c, args)
	}
	if !ok || len(repos) == 0 {
		return nil
	}
	return w.common(repos)
}

// common returns the operations listed for every one of repos.
func (w *repoWaiver) common(repos []string) grant.Ops {
	ops, listed := w.repos[repos[0]]
	if !listed {
		return nil
	}
	for _, r := range repos[1:] {
		theirs, listed := w.repos[r]
		if !listed {
			return nil
		}
		ops = slices.DeleteFunc(slices.Clone(ops), func(op grant.Op) bool { return !theirs.Has(op) })
	}
	return ops
}

// remoteName matches a configured remote's name, as opposed to a URL or a
// path, which name a repository directly.
var remoteName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// pushRepos returns the repositories `git [-C dir]... push remote ...`
// writes to: every URL of the remote, in every directory git may run in. Any
// other top-level word fails it; checkPush asks for those anyway.
func (w *repoWaiver) pushRepos(c *syntax.CallExpr, args []string) ([]string, bool) {
	at := shellast.GitSubcommandIndex(args)
	if at < 0 || args[at] != "push" {
		return nil, false
	}
	dirs, ok := w.where.Dirs(c)
	if !ok {
		return nil, false
	}
	for i := 0; i < at; i++ {
		if args[i] != "-C" || i+1 >= at {
			return nil, false
		}
		i++
		if dirs, ok = gitChdir(dirs, args[i]); !ok {
			return nil, false
		}
	}
	remote, ok := pushRemote(args[at+1:])
	if !ok || !remoteName.MatchString(remote) {
		return nil, false
	}
	var repos []string
	for _, dir := range dirs {
		r, _ := w.remotesIn(dir)
		urls := r.urls[remote]
		if len(urls) == 0 {
			return nil, false
		}
		for _, u := range urls {
			repo, ok := parseRepoURL(u)
			if !ok {
				return nil, false
			}
			repos = append(repos, repo)
		}
	}
	return repos, true
}

// pushRemote returns the first operand of push's args. Only flags without a
// value pass checkPush, so the first word that is not a flag is the remote.
func pushRemote(args []string) (string, bool) {
	for i, a := range args {
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
		if !strings.HasPrefix(a, "-") {
			return a, true
		}
	}
	return "", false
}

// gitChdir applies one `-C target` to the directories git may be in: an
// absolute target replaces them and a relative one is joined onto each. It
// fails for a target the shell may rewrite (a glob, a tilde) and for one with
// a `..`, which a symlink can send anywhere.
func gitChdir(from []string, target string) ([]string, bool) {
	if target == "" || strings.ContainsAny(target, "{}*?[]~^#$`\x00") ||
		slices.Contains(strings.Split(target, "/"), "..") {
		return nil, false
	}
	if filepath.IsAbs(target) {
		return []string{filepath.Clean(target)}, true
	}
	dirs := make([]string, len(from))
	for i, d := range from {
		dirs[i] = filepath.Join(d, target)
	}
	return dirs, true
}

// ghBoolFlags are, per waivable gh command, the flags that take no value: the
// long names and the shorthand letters. A flag not listed may take the next
// word as its value, which is what tells the guard whether a `-R` after it is
// the repository flag or that value.
var ghBoolFlags = map[string]struct {
	long  []string
	short string
}{
	"pr merge": {
		long:  []string{"--admin", "--auto", "--delete-branch", "--disable-auto", "--merge", "--rebase", "--squash"},
		short: "dmrs",
	},
	"release create": {
		long:  []string{"--draft", "--prerelease", "--generate-notes", "--verify-tag", "--latest", "--notes-from-tag"},
		short: "dp",
	},
	"workflow run": {long: []string{"--json"}},
}

// ghRepos returns the repositories a waivable gh command writes to: those its
// -R / --repo flags name, or failing that every repository any remote of the
// directory it runs in points at, since gh picks among them.
//
// gh parses flags with pflag, so `-dR o/r` is `-d -R o/r`, and `-n -R o/r`
// gives -n the value `-R`. A word that may be either fails the waiver.
func (w *repoWaiver) ghRepos(c *syntax.CallExpr, args []string) ([]string, bool) {
	if len(args) < 2 {
		return nil, false
	}
	command := args[0] + " " + args[1]
	bools, waivable := ghBoolFlags[command]
	if !waivable {
		return nil, false
	}
	takesNoValue := func(flag string) bool {
		if strings.HasPrefix(flag, "--") {
			return slices.Contains(bools.long, flag)
		}
		return strings.Trim(flag[1:], bools.short) == ""
	}
	var named []string
	ended := false
	for i := 2; i < len(args); i++ {
		a := args[i]
		// A pull request's URL names its repository itself.
		if l := strings.ToLower(a); strings.Contains(l, "://") || strings.Contains(l, "github.com/") {
			return nil, false
		}
		if ended || !strings.HasPrefix(a, "-") {
			continue
		}
		if a == "--" {
			ended = true
			continue
		}
		var value string
		switch {
		case a == "-R" || a == "--repo":
			if i+1 >= len(args) {
				return nil, false
			}
			value = args[i+1]
		case strings.HasPrefix(a, "--repo="):
			value = strings.TrimPrefix(a, "--repo=")
		case strings.HasPrefix(a, "-R"):
			value = strings.TrimPrefix(a, "-R")
		case !strings.HasPrefix(a, "--") && strings.Contains(a, "R"):
			// -dR bundles the repository flag behind a boolean.
			return nil, false
		default:
			continue
		}
		if prev := args[i-1]; i > 2 && strings.HasPrefix(prev, "-") && !strings.Contains(prev, "=") &&
			!takesNoValue(prev) {
			return nil, false
		}
		repo, ok := parseRepoArg(value)
		if !ok {
			return nil, false
		}
		named = append(named, repo)
		if a == "-R" || a == "--repo" {
			i++
		}
	}
	if len(named) > 0 {
		return named, true
	}
	dirs, ok := w.where.Dirs(c)
	if !ok {
		return nil, false
	}
	var repos []string
	for _, dir := range dirs {
		r, ok := w.remotesIn(dir)
		if !ok || len(r.urls) == 0 {
			return nil, false
		}
		// A default `gh repo set-default` chose overrides the remotes.
		if slices.ContainsFunc(r.ghResolved, func(v string) bool { return v != "base" }) {
			return nil, false
		}
		for _, urls := range r.urls {
			for _, u := range urls {
				repo, ok := parseRepoURL(u)
				if !ok {
					return nil, false
				}
				repos = append(repos, repo)
			}
		}
	}
	return repos, true
}

// remotesIn returns dir's remotes, read once; ok is false when they cannot be
// read.
func (w *repoWaiver) remotesIn(dir string) (repoRemotes, bool) {
	r, seen := w.remotes[dir]
	if !seen {
		remotes, err := readRemotes(dir)
		r = remoteRead{remotes: remotes, ok: err == nil}
		w.remotes[dir] = r
	}
	return r.remotes, r.ok
}

// repoPart matches a GitHub owner and repository name.
const repoPart = `([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)`

// repoURL matches the URL forms of a github.com repository: scp-like SSH,
// ssh:// and https://, with an optional .git and trailing slash.
var repoURL = regexp.MustCompile(`^(?:git@github\.com:|ssh://git@github\.com(?::\d+)?/|https://github\.com/)` +
	repoPart + `(?:\.git)?/?$`)

// parseRepoURL returns the lower-cased "owner/name" of a github.com remote
// URL. ok is false for any other host or form.
func parseRepoURL(u string) (string, bool) {
	m := repoURL.FindStringSubmatch(u)
	if m == nil {
		return "", false
	}
	return strings.ToLower(m[1] + "/" + m[2]), true
}

// repoArg matches gh's --repo value: OWNER/REPO or github.com/OWNER/REPO.
var repoArg = regexp.MustCompile(`^(?i:github\.com/)?` + `([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)$`)

func parseRepoArg(v string) (string, bool) {
	m := repoArg.FindStringSubmatch(v)
	if m == nil {
		return "", false
	}
	return strings.ToLower(m[1] + "/" + m[2]), true
}
