package dangerousgit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// protectedBranches are the branch names a push must never reach unprompted.
var protectedBranches = []string{"main", "master"}

// gitValueOptions are git's own options, before the subcommand, that take the
// next word as their value.
var gitValueOptions = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
	"--super-prefix": true, "--config-env": true, "--exec-path": true, "--attr-source": true,
}

// gitPlainOptions are git's own options that leave the repository and its
// configuration as the directory has them.
var gitPlainOptions = map[string]bool{
	"-C": true, "--no-pager": true, "-P": true, "-p": true, "--paginate": true,
	"--no-optional-locks": true, "--no-replace-objects": true, "--literal-pathspecs": true,
	"--attr-source": true,
}

// gitConfigOptions give the call configuration of its own, which can repoint
// a remote but leaves the repository and its checked-out branch alone.
var gitConfigOptions = map[string]bool{"-c": true, "--config-env": true}

// gitCall is a git call with its own options read.
type gitCall struct {
	// dir is where git runs once every -C is applied, or "" when unknown.
	dir  string
	sub  string
	args []shell.Arg
	// repointed is set when an option before the subcommand can give the call
	// other remotes than the directory's own: one-off config (`-c`), another
	// git dir, or an option this reader does not know.
	repointed bool
	// elsewhere is set when such an option can make the call work on another
	// repository altogether (`--git-dir`), so dir says nothing about the
	// branch checked out.
	elsewhere bool
}

// readGit finds the subcommand of a git call. It fails when a word before the
// subcommand is unreadable, since any of them could be it.
func readGit(c *shell.Call) (gitCall, bool) {
	g := gitCall{dir: c.Dir}
	args := c.Args[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			return gitCall{}, false
		}
		if !strings.HasPrefix(a.Text, "-") {
			g.sub, g.args = a.Text, args[i+1:]
			return g, true
		}
		flag, _, attached := strings.Cut(a.Text, "=")
		if !gitPlainOptions[flag] {
			g.repointed = true
			g.elsewhere = g.elsewhere || !gitConfigOptions[flag]
		}
		if !gitValueOptions[flag] || attached {
			continue
		}
		i++
		if flag == "-C" {
			if i >= len(args) {
				return gitCall{}, false
			}
			g.dir = chdir(g.dir, args[i])
		}
	}
	return gitCall{}, false
}

// chdir applies `-C target` to dir.
func chdir(dir string, target shell.Arg) string {
	switch {
	case !target.Literal || target.Text == "":
		return ""
	case filepath.IsAbs(target.Text):
		return filepath.Clean(target.Text)
	case dir == "":
		return ""
	}
	return filepath.Join(dir, target.Text)
}

// checkGit judges one git call. prior are the calls the command makes before
// it, which can change the branch a push writes.
func checkGit(c *shell.Call, prior []shell.Call, w *waiver) (hook.Verdict, bool) {
	g, ok := readGit(c)
	if !ok {
		return hook.Verdict{}, false
	}
	switch g.sub {
	case "push":
		return checkPush(c, g, prior, w)
	case "subtree":
		// `git subtree push --prefix=x` and `git subtree -P x push`.
		for _, a := range g.args {
			if a.Literal && a.Text == "push" {
				return hook.Asked("git subtree push publishes to a remote - allow?"), true
			}
		}
	}
	return hook.Verdict{}, false
}

// pushOptions are the long options of `git push`, by what they mean here. git
// accepts any unambiguous prefix of one (`--del`, `--force-w`).
var pushOptions = map[string]pushOption{
	"--force": pushForce, "--force-with-lease": pushForce, "--force-if-includes": pushForce,
	"--delete": pushDelete,
	"--mirror": pushBroad, "--all": pushBroad, "--branches": pushBroad, "--tags": pushBroad, "--prune": pushBroad,
	"--dry-run":     pushDryRun,
	"--repo":        pushRepo,
	"--push-option": pushValue, "--receive-pack": pushValue, "--exec": pushValue, "--recurse-submodules": pushValue,
	"--follow-tags": pushPlain, "--set-upstream": pushPlain, "--porcelain": pushPlain, "--progress": pushPlain,
	"--thin": pushPlain, "--no-thin": pushPlain, "--verify": pushPlain, "--no-verify": pushPlain,
	"--signed": pushPlain, "--no-signed": pushPlain, "--atomic": pushPlain, "--no-atomic": pushPlain,
	"--ipv4": pushPlain, "--ipv6": pushPlain, "--verbose": pushPlain, "--quiet": pushPlain,
}

type pushOption int

const (
	pushPlain pushOption = iota
	// pushForce overwrites history on the remote.
	pushForce
	// pushDelete removes a remote ref.
	pushDelete
	// pushBroad pushes more than the refspecs name.
	pushBroad
	// pushDryRun sends nothing.
	pushDryRun
	// pushRepo names the repository in place of the remote operand.
	pushRepo
	// pushValue takes the next word as its value.
	pushValue
)

// readPushOption returns the option a long flag stands for. A prefix that
// fits several counts when they all mean the same here, as `--forc` does.
func readPushOption(flag string) (name string, kind pushOption) {
	if exact, ok := pushOptions[flag]; ok {
		return flag, exact
	}
	matches := 0
	for full, k := range pushOptions {
		if !strings.HasPrefix(full, flag) {
			continue
		}
		if matches > 0 && k != kind {
			return flag, pushPlain
		}
		name, kind = full, k
		matches++
	}
	if matches == 0 {
		return flag, pushPlain
	}
	return name, kind
}

// pushTakesValue reports an option of `git push` that takes the next word.
func pushTakesValue(option string) bool {
	_, kind := readPushOption(option)
	return option == "-o" || kind == pushRepo || kind == pushValue
}

// checkPush asks for a push that is forced, deletes a ref, pushes more than it
// names, pushes a tag, or writes a protected branch. A push that names no
// branch writes the one checked out, so that is looked up (see checkedOut).
// A refspec the reader could not work out is skipped, and a dry run is left
// alone.
func checkPush(c *shell.Call, g gitCall, prior []shell.Call, w *waiver) (hook.Verdict, bool) {
	var (
		operands []shell.Arg
		danger   string
		dryRun   bool
		repo     bool
	)
	flag := func(reason string) {
		if danger == "" {
			danger = reason
		}
	}
	for i := 0; i < len(g.args); i++ {
		a := g.args[i]
		// An unreadable word is as written, quotes included, which still shows
		// the option it starts with: `--force-with-lease="$B:$S"`.
		text := a.Text
		if !a.Literal {
			text = strings.TrimLeft(text, `"'`)
		}
		switch {
		case !strings.HasPrefix(text, "-"):
			operands = append(operands, a)
		case a.Literal && text == "--":
			operands = append(operands, g.args[i+1:]...)
			i = len(g.args)
		case strings.HasPrefix(text, "--"):
			written, _, attached := strings.Cut(text, "=")
			name, kind := readPushOption(written)
			switch kind {
			case pushForce:
				flag(fmt.Sprintf("git push %s overwrites the remote branch's history - allow?", name))
			case pushDelete:
				flag("git push --delete removes a remote ref - allow?")
			case pushBroad:
				flag(fmt.Sprintf("git push %s pushes more than one named branch - allow?", name))
			case pushDryRun:
				dryRun = true
			case pushRepo, pushValue:
				repo = repo || kind == pushRepo
				if !attached {
					i++
				}
			case pushPlain:
			}
		case a.Literal:
			for j := 1; j < len(text); j++ {
				switch text[j] {
				case 'f':
					flag("git push -f overwrites the remote branch's history - allow?")
				case 'd':
					flag("git push -d removes a remote ref - allow?")
				case 'n':
					dryRun = true
				case 'o':
					// The rest of the word is the push option, or the next one is.
					if j == len(text)-1 {
						i++
					}
					j = len(text)
				}
			}
		}
	}
	switch {
	case dryRun || asksForHelp(g.args, pushTakesValue):
		return hook.Verdict{}, false
	case danger != "":
		return hook.Asked(danger), true
	}

	var remote shell.Arg
	if len(operands) > 0 {
		remote = operands[0]
		operands = operands[1:]
	}
	mainWaived := func() bool {
		// --repo names where the push goes, in place of the configured remotes.
		return !repo && w.waives(grant.PushMain, c, func() ([]string, bool) { return w.pushRepos(g, remote) })
	}

	head := func(what string) (hook.Verdict, bool) { return checkedOut(c, g, prior, what, mainWaived) }
	if len(operands) == 0 {
		return head("git push with no branch named")
	}
	made := tagsMade(prior)
	for _, spec := range operands {
		if src, _, _ := strings.Cut(strings.TrimPrefix(spec.Text, "+"), ":"); spec.Literal && made[src] {
			return hook.Asked(fmt.Sprintf("git push of %q, a tag this command creates, which may start a release - allow?", src)), true
		}
		if v, hit := checkRefspec(spec, head, mainWaived); hit {
			return v, true
		}
	}
	return hook.Verdict{}, false
}

// plainRef matches a ref name or pattern with nothing for a shell to expand.
var plainRef = regexp.MustCompile(`^[A-Za-z0-9._/@*-]+$`)

// checkRefspec judges one refspec. head judges a push of whatever is checked
// out, which is what `HEAD` names.
func checkRefspec(spec shell.Arg, head func(what string) (hook.Verdict, bool), mainWaived func() bool) (hook.Verdict, bool) {
	text := spec.Text
	if !spec.Literal {
		// `"$SHA":main` writes its destination out even though the source
		// cannot be read, and so does `"$SHA:main"`, whose closing quote is
		// part of the word as written.
		text = strings.Trim(text, `"'`)
		if strings.HasPrefix(text, "refs/tags/") || strings.HasPrefix(text, "tags/") {
			return hook.Asked("git push of a tag, which may start a release - allow?"), true
		}
		i := strings.LastIndex(text, ":")
		if i < 0 || !plainRef.MatchString(text[i+1:]) {
			return hook.Verdict{}, false
		}
		return checkRef(text[i+1:], "git push "+text, head, mainWaived)
	}
	switch {
	case strings.HasPrefix(text, "+"):
		return hook.Asked(fmt.Sprintf("git push with forced refspec %q overwrites the remote branch's history - allow?", text)), true
	case strings.HasPrefix(text, ":"):
		return hook.Asked(fmt.Sprintf("git push deleting remote ref %q - allow?", text[1:])), true
	case text == "tag":
		return hook.Asked("git push of a tag, which may start a release - allow?"), true
	}
	src, dst, mapped := strings.Cut(text, ":")
	if !mapped {
		dst = src
	} else if isTag(src) {
		return hook.Asked(fmt.Sprintf("git push of %q, which may be a tag and start a release - allow?", src)), true
	}
	return checkRef(dst, "git push "+text, head, mainWaived)
}

// checkRef judges the ref a refspec writes on the remote.
func checkRef(dst, what string, head func(what string) (hook.Verdict, bool), mainWaived func() bool) (hook.Verdict, bool) {
	switch {
	case isTag(dst):
		return hook.Asked(fmt.Sprintf("git push of %q, which may be a tag and start a release - allow?", dst)), true
	case strings.Contains(dst, "*"):
		return hook.Asked(fmt.Sprintf("git push of %q pushes every ref the pattern matches - allow?", dst)), true
	case dst == "HEAD" || dst == "@":
		return head(what)
	}
	branch := strings.TrimPrefix(strings.TrimPrefix(dst, "refs/"), "heads/")
	if isProtected(branch) && !mainWaived() {
		return hook.Asked(fmt.Sprintf("git push to %s detected - allow?", branch)), true
	}
	return hook.Verdict{}, false
}

// isTag reports a ref that names a tag: under tags/, or a bare version number.
// A branch with a version in its path (release/1.2, feat/v2) is a branch.
func isTag(name string) bool {
	return strings.HasPrefix(name, "refs/tags/") || strings.HasPrefix(name, "tags/") ||
		(!strings.Contains(name, "/") && versionName.MatchString(name))
}

// repoDirEnv are the variables that make git work on another repository than
// the directory's own.
var repoDirEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"}

// checkedOut judges a push of whatever is checked out where the call runs,
// once the prior calls have run. Where the branch can be read and is not
// protected there is nothing to ask. Where it cannot -- the directory is
// unknown or not there yet, the call is pointed at another repository, or an
// earlier call switches to a branch the reader could not work out -- the push
// still asks: the operation is plain, and only the fact that would clear it
// is missing.
func checkedOut(c *shell.Call, g gitCall, prior []shell.Call, what string, mainWaived func() bool) (hook.Verdict, bool) {
	// The directory the call runs in may not be there: the `cd` into it then
	// failed, and the push runs wherever the command was before. A missing
	// `-C` target is git's own error.
	branch, known := "", g.dir != "" && !g.elsewhere && (c.Dir == "" || dirExists(c.Dir))
	for _, name := range repoDirEnv {
		if _, set, _ := c.Var(name); set || os.Getenv(name) != "" {
			known = false
		}
	}
	if known {
		if to, switched, readable := switchedTo(prior, g.dir); switched {
			branch, known = to, readable
		} else if branch, known = currentBranch(g.dir); !known && !createsRepo(prior) {
			// Not in a repository, or on a detached HEAD: the push fails by itself.
			return hook.Verdict{}, false
		}
	}
	onto := ""
	if known && !isProtected(branch) {
		// A branch set to push to its upstream, or mapped by the remote's push
		// refspec, may write main under another name.
		if to, mapped := pushTarget(g.dir, branch); mapped && isProtected(to) {
			onto = to
		}
	}
	switch {
	case known && !isProtected(branch) && onto == "", mainWaived():
		return hook.Verdict{}, false
	case onto != "":
		return hook.Asked(fmt.Sprintf("%s pushes the checked-out branch, %s, which is set up to push to %s - allow?", what, branch, onto)), true
	case known:
		return hook.Asked(fmt.Sprintf("%s pushes the checked-out branch, %s - allow?", what, branch)), true
	}
	return hook.Asked(what + " pushes whatever is checked out, which could be main, and the branch could not " +
		"be read from the command - allow? (Name the branch in the push and it is checked.)"), true
}

// createsRepo reports a `git clone` or `git init` among calls: the repository
// a later push runs in may not exist yet, so its branch cannot be read now.
func createsRepo(calls []shell.Call) bool {
	for i := range calls {
		if c := &calls[i]; c.Name() == "git" {
			if g, ok := readGit(c); ok && (g.sub == "clone" || g.sub == "init") {
				return true
			}
		}
	}
	return false
}

// switchedTo returns the branch the last `git switch`, `git checkout` or
// `git branch -m` among calls leaves checked out in dir. switched is false
// when none of them changes the branch; readable is false when one does and
// the branch cannot be read.
//
// A call in another directory may still be in the same repository, so it
// counts only against the push: when it switches to a protected branch, or to
// one that cannot be read from a directory that cannot be read either.
func switchedTo(calls []shell.Call, dir string) (branch string, switched, readable bool) {
	for i := range calls {
		c := &calls[i]
		if c.Name() != "git" {
			continue
		}
		g, ok := readGit(c)
		if !ok || (g.sub != "checkout" && g.sub != "switch" && g.sub != "branch") {
			continue
		}
		to, changes, known := switchTarget(g)
		switch {
		case !changes:
		case g.dir == dir, known && isProtected(to), !known && g.dir == "":
			branch, switched, readable = to, true, known
		}
	}
	return branch, switched, readable
}

// branchCreators are the checkout and switch options whose value is a new
// branch, which the call always ends up on.
var branchCreators = map[string]bool{
	"-b": true, "-B": true, "-c": true, "-C": true, "--orphan": true, "--create": true, "--force-create": true,
}

// switchTarget returns the branch a checkout, switch or branch call leaves
// checked out. changes is false when it leaves the branch as it was; known is
// false when it changes it to one the reader cannot work out.
func switchTarget(g gitCall) (branch string, changes, known bool) {
	if g.sub == "branch" {
		return renameTarget(g.args)
	}
	var positional []string
	track := false
	for i := 0; i < len(g.args); i++ {
		a := g.args[i]
		if !a.Literal {
			return "", true, false
		}
		flag, value, attached := strings.Cut(a.Text, "=")
		switch {
		case a.Text == "--" && i == len(g.args)-1:
			// Nothing follows: the word before it is a branch, not a path.
		case a.Text == "--":
			// A tree-ish before it, paths to restore after it.
			return "", false, false
		case a.Text == "-":
			return "", true, false
		case !strings.HasPrefix(a.Text, "-"):
			positional = append(positional, a.Text)
		case branchCreators[flag] && attached:
			return value, true, true
		case branchCreators[a.Text]:
			if i+1 >= len(g.args) || !g.args[i+1].Literal {
				return "", true, false
			}
			return g.args[i+1].Text, true, true
		case a.Text == "--detach":
			return "", true, false
		case flag == "--track":
			track = true
		case strings.HasPrefix(a.Text, "--"):
		default:
			// A cluster of short options; one that creates a branch has its
			// name attached (`-Bmain`) or in the next word (`-qb name`).
			for j := 1; j < len(a.Text); j++ {
				switch short := "-" + a.Text[j:j+1]; {
				case branchCreators[short] && j+1 < len(a.Text):
					return a.Text[j+1:], true, true
				case branchCreators[short]:
					if i+1 >= len(g.args) || !g.args[i+1].Literal {
						return "", true, false
					}
					return g.args[i+1].Text, true, true
				case short == "-d":
					return "", true, false
				case short == "-t":
					track = true
				}
			}
		}
	}
	switch {
	case len(positional) == 0:
		return "", false, false
	case len(positional) > 1 && g.sub == "checkout":
		// A tree-ish and the paths to restore from it.
		return "", false, false
	}
	name := positional[0]
	switch {
	case strings.HasPrefix(name, "@"):
		return "", true, false
	case track:
		// `--track origin/main` creates and checks out `main`.
		_, branch, ok := strings.Cut(name, "/")
		return branch, true, ok
	case g.sub == "switch" || isProtected(name):
		return name, true, true
	case g.dir != "" && plainRef.MatchString(name) && !strings.Contains(name, "*") && branchExists(g.dir, name):
		return name, true, true
	}
	// `git checkout X` where X is no branch restores a path or detaches, and
	// either way the branch currentBranch reports is the one to judge.
	return "", false, false
}

// renameTarget reads `git branch -m [old] new`, which renames the branch
// checked out when it names one branch, and may when it names two.
func renameTarget(args []shell.Arg) (branch string, changes, known bool) {
	move, unreadable := false, false
	var names []string
	for _, a := range args {
		switch {
		case !a.Literal:
			unreadable = true
		case a.Text == "--move" || (strings.HasPrefix(a.Text, "-") && !strings.HasPrefix(a.Text, "--") && strings.ContainsAny(a.Text, "mM")):
			move = true
		case !strings.HasPrefix(a.Text, "-"):
			names = append(names, a.Text)
		}
	}
	switch {
	case !move || (len(names) == 0 && !unreadable):
		return "", false, false
	case unreadable:
		return "", true, false
	}
	to := names[len(names)-1]
	if len(names) == 1 || isProtected(to) {
		return to, true, true
	}
	return "", false, false
}

// dirExists reports whether dir is a directory. It is a variable so tests can
// answer without a filesystem.
var dirExists = func(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// branchExists reports whether name is a branch in dir's repository, local or
// remote-tracking, which is what makes `git checkout name` switch to it. It
// is a variable so tests can answer without a repository.
var branchExists = func(dir, name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), remoteReadTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", dir, "for-each-ref",
		"--format=%(refname)", "refs/heads/"+name, "refs/remotes/*/"+name).Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// currentBranch returns the branch checked out in dir, and false when dir is
// not in a repository or is on a detached HEAD. It is a variable so tests can
// answer without a repository.
var currentBranch = func(dir string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteReadTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", dir,
		"symbolic-ref", "--short", "-q", "HEAD").Output()
	branch := strings.TrimSpace(string(out))
	return branch, err == nil && branch != ""
}

// pushTarget returns the remote branch a push of branch with no refspec
// writes in dir's repository, as git resolves `branch@{push}`. It is false
// when git cannot settle on one, which is also when such a push fails. It is
// a variable so tests can answer without a repository.
var pushTarget = func(dir, branch string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteReadTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", dir,
		"rev-parse", "--abbrev-ref", "--symbolic-full-name", branch+"@{push}").Output()
	// The answer is `remote/branch`.
	_, to, ok := strings.Cut(strings.TrimSpace(string(out)), "/")
	return to, err == nil && ok && to != ""
}

// tagsMade returns the names of the tags the `git tag` calls among calls
// create, so a later push of one is known for a tag whatever it is called.
func tagsMade(calls []shell.Call) map[string]bool {
	made := map[string]bool{}
	for i := range calls {
		c := &calls[i]
		if c.Name() != "git" {
			continue
		}
		g, ok := readGit(c)
		if !ok || g.sub != "tag" {
			continue
		}
		if name, creates := tagCreated(g.args); creates {
			made[name] = true
		}
	}
	return made
}

// tagValueOptions are the `git tag` options whose value is the next word.
var tagValueOptions = map[string]bool{
	"-m": true, "--message": true, "-F": true, "--file": true, "-u": true, "--local-user": true,
	"--cleanup": true, "--trailer": true,
}

// tagCreated reads `git tag [options] name [commit]`: the first name given,
// unless the call lists, deletes or verifies tags.
func tagCreated(args []shell.Arg) (name string, creates bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !a.Literal:
			return "", false
		case tagValueOptions[a.Text]:
			i++
		case strings.HasPrefix(a.Text, "--"):
			switch flag, _, _ := strings.Cut(a.Text, "="); flag {
			case "--list", "--delete", "--verify", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at":
				return "", false
			}
		case strings.HasPrefix(a.Text, "-"):
			if strings.ContainsAny(a.Text, "ldvn") {
				return "", false
			}
		default:
			return a.Text, true
		}
	}
	return "", false
}

// versionName matches a release tag's name: v and a number (v1), or a dotted
// version with or without the v and an optional pre-release or build suffix
// (1.2, v1.2.3, v2.0.0-rc1).
var versionName = regexp.MustCompile(`^(v\d+|v?\d+(\.\d+)+([-+][0-9A-Za-z.]+)?)$`)

func isProtected(branch string) bool {
	for _, p := range protectedBranches {
		if strings.EqualFold(branch, p) {
			return true
		}
	}
	return false
}
