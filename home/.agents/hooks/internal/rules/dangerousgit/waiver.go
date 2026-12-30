package dangerousgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// waiver decides whether a prompt is waived for one call. Two things waive:
//
//   - The session's grant (package grant), which names operations and not
//     targets: the user approved a skill that ends on them.
//   - The machine-local config listing the repository the call writes to for
//     that operation (config.RepoOps): `git push origin main` in a clone of a
//     listed repository, `gh pr merge 12 -R owner/name`.
//
// A guarded operation is found on a best-effort reading, but a waiver has to
// be proven: the repository is read from the call itself and from the remotes
// of the directory it runs in, so the config waives nothing when that
// directory is unknown, when the command was not parsed exactly, when it runs
// `git config` or a `git remote` that does more than list (either can repoint
// a remote before the push), when the push carries its own `-c` or
// `--git-dir`, or when GIT_* or GH_* variables that move git or gh elsewhere
// are set, in the command or in the hook's own environment.
type waiver struct {
	granted grant.Ops
	repos   map[string]grant.Ops
	// provable is false when something in the command can change which
	// repository a call writes to.
	provable bool
	remotes  map[string]remoteRead
}

// repoPlaceEnv are the variables that point git or gh at a repository or host
// other than the one the call's directory and words name.
var repoPlaceEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GH_REPO", "GH_HOST"}

func newWaiver(req *hook.Request, script shell.Script) *waiver {
	w := &waiver{
		granted:  req.Granted,
		repos:    req.Config.RepoOps,
		provable: script.Exact && len(req.Config.RepoOps) > 0,
		remotes:  map[string]remoteRead{},
	}
	for _, name := range repoPlaceEnv {
		if os.Getenv(name) != "" {
			w.provable = false
		}
	}
	for i := range script.Calls {
		switch c := &script.Calls[i]; c.Name() {
		case "git":
			if g, ok := readGit(c); !ok || g.sub == "config" || (g.sub == "remote" && !listsRemotes(g.args)) {
				w.provable = false
			}
		case "gh":
			// `gh repo set-default` changes which repository gh acts on, and
			// `gh repo fork --remote` or `rename` changes the remotes.
			if group, verb, ok := ghCommand(c); !ok || (group == "repo" && verb != "view" && verb != "list") {
				w.provable = false
			}
		}
	}
	return w
}

// listsRemotes reports whether the words after `git remote` only print the
// remotes (`git remote -v`, `get-url`, `show`), so they are the same after the
// call as before it.
func listsRemotes(args []shell.Arg) bool {
	for _, a := range args {
		switch {
		case !a.Literal:
			return false
		case a.Text == "-v" || a.Text == "--verbose":
		default:
			return a.Text == "get-url" || a.Text == "show"
		}
	}
	return true
}

// waives reports whether op needs no prompt for the call c. repos returns the
// repositories the call writes to, and false when they cannot be proven; it is
// only asked for when the session's grant does not already waive op.
func (w *waiver) waives(op grant.Op, c *shell.Call, repos func() ([]string, bool)) bool {
	if w.granted.Has(op) {
		return true
	}
	if !w.provable || c.VarsUnknown {
		return false
	}
	for _, name := range repoPlaceEnv {
		if _, set, _ := c.Var(name); set {
			return false
		}
	}
	// GIT_CONFIG_COUNT with GIT_CONFIG_KEY_n, or another config file, can
	// repoint a remote for this call alone.
	if c.SetsPrefix("GIT_CONFIG") {
		return false
	}
	targets, ok := repos()
	if !ok || len(targets) == 0 {
		return false
	}
	return !slices.ContainsFunc(targets, func(repo string) bool { return !w.repos[repo].Has(op) })
}

// remoteName matches a configured remote's name, as opposed to a URL or a
// path, which name a repository directly.
var remoteName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// pushRepos returns the repositories a push writes to: every URL of the
// remote it names, or of every remote when it names none, since which one git
// picks depends on the branch's upstream.
func (w *waiver) pushRepos(g gitCall, remote shell.Arg) ([]string, bool) {
	if g.dir == "" || g.repointed {
		return nil, false
	}
	r, ok := w.remotesIn(g.dir)
	if !ok {
		return nil, false
	}
	var urls []string
	switch {
	case remote == shell.Arg{}:
		// The branch's push remote may be a URL of its own, not a remote.
		for _, target := range r.pushRemotes {
			if _, configured := r.urls[target]; !configured {
				return nil, false
			}
		}
		for _, u := range r.urls {
			urls = append(urls, u...)
		}
	case remote.Literal && remoteName.MatchString(remote.Text):
		urls = r.urls[remote.Text]
	}
	return reposOf(urls)
}

// reposOf returns the GitHub repository each URL names, failing when any is
// something else.
func reposOf(urls []string) ([]string, bool) {
	repos := make([]string, 0, len(urls))
	for _, u := range urls {
		repo, ok := parseRepoURL(u)
		if !ok {
			return nil, false
		}
		repos = append(repos, repo)
	}
	return repos, len(repos) > 0
}

// ghFlagSpec is how one gh command's flags take values.
type ghFlagSpec struct {
	// long and short are the flags that take no value: the long names and the
	// shorthand letters. A flag in neither may take the next word as its
	// value, which is what tells the guard whether a `-R` after it is the
	// repository flag or that value.
	long  []string
	short string
	// values are the flags sure to take the next word as their value.
	values []string
}

// takesNoValue reports whether flag, long or a cluster of shorthands, leaves
// the next word alone.
func (s ghFlagSpec) takesNoValue(flag string) bool {
	if strings.HasPrefix(flag, "--") {
		return slices.Contains(s.long, flag)
	}
	return strings.Trim(flag[1:], s.short) == ""
}

// ghFlags holds the waivable gh commands.
var ghFlags = map[string]ghFlagSpec{
	"pr merge": {
		long:   []string{"--admin", "--auto", "--delete-branch", "--disable-auto", "--merge", "--rebase", "--squash"},
		short:  "dmrs",
		values: []string{"--body", "-b", "--body-file", "-F", "--subject", "-t", "--match-head-commit"},
	},
	"release create": {
		long:   []string{"--draft", "--prerelease", "--generate-notes", "--verify-tag", "--latest", "--notes-from-tag"},
		short:  "dp",
		values: []string{"--target", "--title", "-t", "--notes", "-n", "--notes-file", "-F", "--notes-start-tag"},
	},
	"workflow run": {long: []string{"--json"}},
}

// unreadValue stands in for an option value the reader could not work out.
const unreadValue = "?"

// words returns args as text when each is literal or is sure to be the value
// of an option, whatever it holds: a quoted word after a flag that takes one
// (`--target "$(git rev-parse HEAD)"`). That flag must not be the value of the
// flag before it in turn.
func (s ghFlagSpec) words(args []shell.Arg) ([]string, bool) {
	out := make([]string, len(args))
	for i, a := range args {
		if a.Literal {
			out[i] = a.Text
			continue
		}
		if !a.Whole || i == 0 || !slices.Contains(s.values, out[i-1]) {
			return nil, false
		}
		if i > 1 && strings.HasPrefix(out[i-2], "-") && !strings.Contains(out[i-2], "=") && !s.takesNoValue(out[i-2]) {
			return nil, false
		}
		out[i] = unreadValue
	}
	return out, true
}

// ghRepos returns the repositories a waivable gh command writes to: those its
// -R / --repo flags name, or failing that every repository any remote of the
// directory it runs in points at, since gh picks among them.
//
// gh parses flags with pflag, so `-dR o/r` is `-d -R o/r`, and `-n -R o/r`
// gives -n the value `-R`. A word that may be either fails the waiver, and so
// does any word that is not literal, unless it can only be an option's value.
func (w *waiver) ghRepos(c *shell.Call, command string) ([]string, bool) {
	flags, waivable := ghFlags[command]
	args, readable := flags.words(c.Args[1:])
	if !waivable || !readable {
		return nil, false
	}
	var named []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		// A pull request's URL names its repository itself.
		if l := strings.ToLower(a); strings.Contains(l, "://") || strings.Contains(l, "github.com/") {
			return nil, false
		}
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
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
		if prev := args[max(i-1, 0)]; i > 0 && strings.HasPrefix(prev, "-") && !strings.Contains(prev, "=") &&
			!flags.takesNoValue(prev) {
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
	if c.Dir == "" {
		return nil, false
	}
	r, ok := w.remotesIn(c.Dir)
	// A default `gh repo set-default` chose overrides the remotes.
	if !ok || slices.ContainsFunc(r.ghResolved, func(v string) bool { return v != "base" }) {
		return nil, false
	}
	var urls []string
	for _, u := range r.urls {
		urls = append(urls, u...)
	}
	return reposOf(urls)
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
	// pushRemotes are the remote.pushDefault and branch.<name>.pushRemote
	// values: where a push that names no remote goes. Each is a remote's name
	// or a URL.
	pushRemotes []string
}

// remoteRead caches one directory's remotes; ok is false when they could not
// be read.
type remoteRead struct {
	remotes repoRemotes
	ok      bool
}

// remotesIn returns dir's remotes, read once; ok is false when they cannot be
// read.
func (w *waiver) remotesIn(dir string) (repoRemotes, bool) {
	r, seen := w.remotes[dir]
	if !seen {
		remotes, err := readRemotes(dir)
		r = remoteRead{remotes: remotes, ok: err == nil}
		w.remotes[dir] = r
	}
	return r.remotes, r.ok
}

// readRemotes returns the remotes of the repository dir is in, URLs as git
// resolves them (url.*.insteadOf and pushurl applied). It is a variable so
// tests can supply remotes without a repository.
var readRemotes = gitRemotes

// remoteReadTimeout bounds every git call the guard makes to read a repository.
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
	// git lower-cases the section and key of a name it prints.
	pushTo, err := git(1, "config", "--get-regexp", `^(remote\.pushdefault|branch\..*\.pushremote)$`)
	if err != nil {
		return repoRemotes{}, err
	}
	for _, line := range pushTo {
		_, value, _ := strings.Cut(line, " ")
		r.pushRemotes = append(r.pushRemotes, value)
	}
	return r, nil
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
