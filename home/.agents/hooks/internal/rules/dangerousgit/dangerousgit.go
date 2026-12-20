// Package dangerousgit guards git and gh invocations. Commands that publish
// work return `ask`, so the user approves each case by case.
//
// Discarding local work is not guarded: reset --hard, clean, a forced branch
// delete, a tag delete, `git checkout -- <path>`, `git restore`, and the whole
// of `git stash`. What they throw away is local state, which was prompt
// friction the user approved without reading; publishing or deleting anything
// on a remote is a push or a gh call, which stays guarded.
//
// That holds only while the guard can read which subcommand runs and that it
// runs nothing else, so any git call asks when it sets configuration beyond
// plain data keys (`-c core.fsmonitor=...`, --config-env, --exec-path; see
// checkGitConfig), when the command binds an environment variable that names
// a command or configuration (GIT_PAGER, GIT_CONFIG_*; see commandEnv), and
// when it sits in a nested script that lost its expansions. A word before the
// subcommand that the shell may split is denied with the rewrite to quote it
// (see checkGitOptionWords).
//
// A merge runs unprompted: it changes only the local branch, `git merge
// --abort` or `git reset --hard ORIG_HEAD` undoes it, and publishing the result
// is a push, which checkPush still guards.
//
// A rebase runs unprompted, as do its --continue, --abort, and --skip steps.
// Its --exec scripts are checked by every rule as nested scripts; an
// --interactive rebase asks unless its sequence editor is a no-op. See
// checkRebase.
//
// The exception is a plain push of a literally named feature branch (`git push
// -u origin feat/x`), which runs unprompted so a branch and its PR can be
// published without a prompt. A push that could reach main or master, or that
// forces, deletes, or pushes something the guard cannot name, still asks. See
// checkPush.
//
// The gh operations that are outward-facing ask as well: gh pr merge and close,
// gh release create and delete, gh repo rename, sync, archive and edit, gh
// secret and gh variable set and delete, gh workflow run, the gh run
// subcommands that change a run, gh issue delete, and a `gh api` call
// that writes - by an explicit POST, PUT or PATCH, or by the payload flags that
// make gh choose POST on its own. See checkGhAPI.
//
// A gh call the guard cannot read asks too: one with an expansion in the two
// words that name the command (`gh repo "$verb"`), and any gh call in a nested
// script that lost its expansions. See checkCall. `gh api` is named by its
// first word alone, so an expansion may stand inside its endpoint (`gh api
// "repos/$r/tags"`) or a flag's value; one that could itself be a flag, or
// that is the method, asks. See ghAPIArgs. One that only lacks its quotes is
// denied with that rewrite, which the agent makes without a human (see
// checkGhAPI).
//
// The exception is a session that holds a grant (see package grant): the user
// approved a skill up front, so the steps that skill ends on run unprompted.
// Typing /commit-push-pr with a merge flag waives gh pr merge; a skill named in
// the machine-local config can also waive gh workflow run, gh release create
// and a plain push that names main. See checkGh and checkRefspec.
//
// The machine-local config can waive the same operations per repository: a
// call that provably writes to a GitHub repository listed under
// dangerousGit.repos runs the operations listed for it unprompted. See
// repoWaiver.
//
// A gh call with a flag where its command's name goes (`gh pr -R o/r merge`)
// asks, since gh finds the command past it and the guard reads only the first
// two words.
//
// Two operations that destroy what cannot be restored return a hard `deny`: gh
// repo delete and `gh api` with the DELETE method.
//
// The rest of `gh issue` runs unprompted so agents can file, label, link, and
// resolve tickets on their own. That includes close: it is how a ticket
// resolves, and `gh issue reopen` undoes it. Nothing undoes a delete, which is
// why it alone asks.
//
// The whole shell tree is walked, so a guarded call nested anywhere in a
// compound command is still caught, and a denied call wins over one that only
// asks wherever the two sit in the command.
package dangerousgit

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"

	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
	"agent-hooks/internal/shellast"
)

// Name identifies this rule to the dispatcher.
const Name = "block-dangerous-git"

// Check returns the first denied call's verdict, or failing that the first
// guarded call's. The whole tree is walked, so a guarded call nested in a
// pipeline, subshell, brace block, command substitution, && / || chain, or the
// body of an if/for/while/case or function is still found.
func Check(req *hook.Request) hook.Verdict {
	file, ok := req.Shell.File()
	if !ok {
		// The bash-mode parser rejects zsh syntax that still runs, and some
		// of it splits a word into a subcommand and refspecs (`git -C "${=R}"
		// status` runs `git -C x push origin main status` when R holds `x
		// push origin main`). The guard cannot say what such a command's
		// arguments are, so text naming git and then a subcommand it judges
		// or any expansion asks, and so does any text naming gh.
		if req.Shell.Status() == shellast.Unparseable {
			// The shell removes quoting before a word runs, so `git p\ush`
			// and `git pu''sh` are pushes.
			text := quoting.Replace(req.Command)
			if m := gitGuardedText.FindStringSubmatch(text); m != nil {
				return hook.Asked(fmt.Sprintf("git %s in a command the guard could not parse - allow?",
					strings.TrimSuffix(m[1], ".")))
			}
			if gitExpandedText.MatchString(text) {
				return hook.Asked("git with an expansion in a command the guard could not parse, so its " +
					"subcommand cannot be read - allow?")
			}
			if ghText.MatchString(text) {
				return hook.Asked("gh in a command the guard could not parse - allow?")
			}
		}
		return hook.Allowed()
	}
	lossy := req.Origin == hook.NestedLossy
	vars := shellast.TakeCensus(file)
	repos := newRepoWaiver(req, file, vars)
	first := hook.Allowed()
	if denied, hit := shellast.FirstCall(file, func(c *syntax.CallExpr) (hook.Verdict, bool) {
		v, guarded := checkCall(c, vars, lossy, req.Granted, repos)
		if guarded && first.Decision == hook.Allow {
			first = v
		}
		return v, guarded && v.Decision == hook.Deny
	}); hit {
		return denied
	}
	return first
}

// gitGuardedText matches text that names git and then, as a whole word, a
// subcommand checkGit judges, or an inline alias, which can stand for any of
// them. It has to list every subcommand checkGit has a case for.
var gitGuardedText = regexp.MustCompile(
	`\bgit\b[\s\S]*?\b(push|send-pack|http-push|subtree|rebase|alias\.)\b`)

// quoting deletes the characters that quote: what is left reads as the words
// the shell runs, if not always split where it splits them.
var quoting = strings.NewReplacer(`\`, "", `'`, "", `"`, "")

// gitExpandedText matches text that names git and then an expansion, which
// may split into words that put any subcommand where the guard reads one.
var gitExpandedText = regexp.MustCompile(`\bgit\b[\s\S]*?\$`)

// ghText matches text that names gh as a whole word.
var ghText = regexp.MustCompile(`\bgh\b`)

// guardedCommandText matches a word that names git or gh.
var guardedCommandText = regexp.MustCompile(`\b(git|gh)\b`)

// checkCall judges one call. vars are the whole command's variable bindings
// (see ghAPIArgs). lossy marks a nested script whose text had the outer
// shell's expansions dropped from it. granted are the prompts the session's
// grant waives (see checkGh and checkRefspec), to which repos adds those the
// repository the call writes to has listed.
//
// Brace lists are written out first, since the checks read arguments by
// position and `gh {pr,close} 3` runs `gh pr close 3`.
func checkCall(
	c *syntax.CallExpr, vars shellast.Census, lossy bool, granted grant.Ops, repos *repoWaiver,
) (hook.Verdict, bool) {
	words, ok := shellast.ExpandBraces(c.Args)
	if !ok {
		if slices.ContainsFunc(words, func(w *syntax.Word) bool {
			return guardedCommandText.MatchString(shellast.WordLit(w))
		}) {
			return hook.Asked("git or gh with a brace expansion too long for the guard to follow - allow?"), true
		}
		return hook.Verdict{}, false
	}

	name, operands := shellast.Invocation(words, shellast.WordLit)
	args := make([]string, len(operands))
	literals := make([]bool, len(operands))
	params := make([]bool, len(operands))
	// exact reports that args are the text the command receives: no expansion
	// to guess at, nothing for the shell to split or glob.
	exact := !lossy
	for i, a := range operands {
		args[i] = shellast.WordLit(a)
		literals[i] = shellast.IsLiteral(a)
		params[i] = shellast.IsParamWord(a)
		exact = exact && literals[i] && shellast.IsOneArgument(a)
	}

	switch shellast.CommandName(name) {
	case "git":
		// The word where the subcommand goes decides how every word after it
		// is read. One that is not plain text renders as less than it is --
		// `git "$sub" origin main` reads as `git "" origin main` -- and could
		// be any subcommand; so could a glob.
		at := shellast.GitSubcommandIndex(args)
		if at >= 0 && (!literals[at] || !shellast.IsOneArgument(operands[at])) {
			return hook.Asked("git with a shell expansion where its subcommand goes - allow?"), true
		}
		// A lossy script hides where its expansions stood: `bash -c "git $X
		// clean"` arrives as `git clean`, and X may have held `-C . push
		// origin main --repo`. As for gh, no git call in one is read as safe.
		if lossy {
			return hook.Asked("git inside a nested script whose text lost the outer shell's expansions - allow?"), true
		}
		if name := commandEnv(vars); name != "" {
			return hook.Asked(fmt.Sprintf("git with %s set, which names a command or config git runs - allow?",
				name)), true
		}
		wrappers := words[:max(len(words)-len(operands)-1, 0)]
		granted = slices.Concat(granted, repos.grants(c, "git", operands, args))
		v, guarded := checkGit(args, literals, params, noopSequenceEditor(c.Assigns, wrappers),
			granted.Has(grant.PushMain))
		if guarded {
			return v, true
		}
		prefix := operands
		if at >= 0 {
			prefix = operands[:at]
		}
		return checkGitOptionWords(prefix, vars)
	case "gh":
		// gh finds its command past flags -- `gh pr -R o/r merge 12` merges
		// -- so a flag where a command word goes, with words after it, hides
		// which command runs. Past `api`, the words are api's own.
		if i := slices.IndexFunc(args[:min(len(args), 2)], isFlagWord); i >= 0 && (i == 0 || args[0] != "api") &&
			slices.ContainsFunc(args[i+1:], func(a string) bool { return !isFlagWord(a) }) {
			return hook.Asked(fmt.Sprintf("gh with %s before the words that name its command - allow?", args[i])), true
		}
		var v hook.Verdict
		var guarded bool
		if len(args) > 0 && literals[0] && args[0] == "api" {
			// `api` is a command name on its own: the words after it are its
			// arguments, and checkGhAPI reads each for what it can be.
			v, guarded = checkGhAPI(operands[1:], vars, exact)
		} else {
			// The first two words name any other gh command (`repo delete`).
			// One that is not plain text renders as less than it is -- `gh
			// repo "$verb"` reads as `gh repo` -- and could be any command, a
			// denied one included. So could a glob: `gh a*` is `gh api` beside
			// a file of that name.
			if slices.ContainsFunc(operands[:min(len(operands), 2)], func(w *syntax.Word) bool {
				return !shellast.IsLiteral(w) || !shellast.IsOneArgument(w)
			}) {
				return hook.Asked("gh with a shell expansion in the words that name its command - allow?"), true
			}
			// named reports that those words are the text gh receives, which
			// is all a grant needs to know (see checkGh).
			named := !lossy && len(literals) > 1
			v, guarded = checkGh(args, named, slices.Concat(granted, repos.grants(c, "gh", operands, args)))
		}
		if guarded {
			return v, true
		}
		// A lossy script hides the same thing differently: the expansion is
		// gone from the text, so `bash -c "gh repo $verb o/r"` arrives as `gh
		// repo o/r`, and a call that reads as unguarded may not be.
		if lossy && len(args) > 0 {
			return hook.Asked("gh inside a nested script whose text lost the outer shell's expansions - allow?"), true
		}
		return hook.Verdict{}, false
	}
	return hook.Verdict{}, false
}

func isFlagWord(a string) bool { return strings.HasPrefix(a, "-") }

// gitCommandEnv are the environment variables that hand git a command to run
// or configuration that can name one (an alias, core.fsmonitor, core.pager),
// which no rule reads.
var gitCommandEnv = []string{
	"GIT_ASKPASS", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_SYSTEM", "GIT_EXEC_PATH", "GIT_EXTERNAL_DIFF", "GIT_PAGER", "GIT_PROXY_COMMAND",
	"GIT_SSH", "GIT_SSH_COMMAND",
}

// commandEnv returns a gitCommandEnv variable, or a GIT_CONFIG_KEY_n or
// GIT_CONFIG_VALUE_n one, that the command binds anywhere, or "". A variable
// the hook inherits is the user's own setting and is not counted.
func commandEnv(vars shellast.Census) string {
	for _, name := range slices.Sorted(maps.Keys(vars.Sites)) {
		if slices.Contains(gitCommandEnv, name) ||
			strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			return name
		}
	}
	return ""
}

// checkGitOptionWords stops a git call whose words before the subcommand the
// shell may split or glob: with X='. push origin main --repo', `git -C $X
// clean` runs `git -C . push origin main --repo clean`. One that double quotes
// would keep whole is denied with that rewrite; any other asks.
func checkGitOptionWords(prefix []*syntax.Word, vars shellast.Census) (hook.Verdict, bool) {
	var loose []string
	for _, w := range prefix {
		if vars.Arg(w).Kind >= shellast.ArgOne {
			continue
		}
		if vars.ArgIfQuoted(w).Kind < shellast.ArgOne {
			return hook.Asked("git with a top-level option the shell may split or glob into several words, " +
				"one of which could be push - allow?"), true
		}
		loose = append(loose, wordSource(w))
	}
	if len(loose) == 0 {
		return hook.Verdict{}, false
	}
	return hook.Denied(fmt.Sprintf(reasonQuoteGitOption, strings.Join(loose, "  "))), true
}

// reasonQuoteGitOption takes the unquoted words, as written.
const reasonQuoteGitOption = "Blocked: this git call has an unquoted shell expansion before its subcommand: %s. " +
	"The shell may turn such a word into several, and one of them could be push, so the guard cannot tell " +
	"what the call does. Nothing ran. Put each of those words in double quotes, as in `git -C \"$dir\" " +
	"status`, and the call is judged again."

// gitDataConfig are the `-c` keys, lower-cased, that set data and never name a
// command git runs; a key ending in a dot covers its whole section. Any other
// key asks: core.fsmonitor, core.pager, core.sshCommand, core.hooksPath,
// include.path and many more run or load something.
var gitDataConfig = []string{
	"advice.", "color.", "commit.gpgsign", "core.quotepath", "gc.auto", "init.defaultbranch",
	"maintenance.auto", "rerere.enabled", "tag.gpgsign", "user.email", "user.name",
}

// checkGitConfig judges the configuration a git call sets on its command line.
// prefix are its words before the subcommand, and literals[i] whether
// prefix[i] was plain text.
func checkGitConfig(prefix []string, literals []bool) (hook.Verdict, bool) {
	for i, a := range prefix {
		switch {
		case a == "-c" && i+1 < len(prefix):
			key, _, _ := strings.Cut(strings.ToLower(prefix[i+1]), "=")
			if strings.HasPrefix(key, "alias.") {
				return hook.Asked("git -c alias.* defines an ad-hoc alias - allow?"), true
			}
			if !literals[i+1] || !slices.ContainsFunc(gitDataConfig, func(k string) bool {
				return key == k || (strings.HasSuffix(k, ".") && strings.HasPrefix(key, k))
			}) {
				return hook.Asked(fmt.Sprintf("git -c %s may name a command git runs - allow?", key)), true
			}
		case a == "--config-env" || strings.HasPrefix(a, "--config-env="):
			return hook.Asked("git --config-env sets configuration from the environment, which can define " +
				"an alias or a command git runs - allow?"), true
		case strings.HasPrefix(a, "--exec-path="):
			return hook.Asked("git --exec-path runs git's subcommands from another directory - allow?"), true
		}
	}
	return hook.Verdict{}, false
}

// sequenceEditorVar names the program git hands an interactive rebase's plan
// to. It outranks sequence.editor and core.editor.
const sequenceEditorVar = "GIT_SEQUENCE_EDITOR="

// noopSequenceEditor reports whether a call runs with GIT_SEQUENCE_EDITOR set,
// on the call itself, to a program that exits without touching the plan (see
// noopPrograms), which makes `rebase -i` an ordinary rebase that applies
// --autosquash. The last setting wins, as it does for the shell: the prefix
// assignments, then any `env NAME=value` among wrappers, the words before the
// command word.
//
// The only wrapper allowed between the assignment and git is a flagless env.
// Any other could drop the variable on the way -- `env -u`, `env -i`, sudo's
// env_reset, `exec -c` -- and git would fall back to sequence.editor or
// core.editor, which `git -c` can point anywhere.
func noopSequenceEditor(assigns []*syntax.Assign, wrappers []*syntax.Word) bool {
	noop := false
	for _, a := range assigns {
		if a.Name != nil && a.Name.Value+"=" == sequenceEditorVar {
			noop = a.Value != nil && shellast.IsLiteral(a.Value) && noopPrograms[shellast.WordLit(a.Value)]
		}
	}
	for _, w := range wrappers {
		tok := shellast.WordLit(w)
		value, assigns := strings.CutPrefix(tok, sequenceEditorVar)
		switch {
		case assigns:
			noop = shellast.IsLiteral(w) && noopPrograms[value]
		case tok == "env" || isEnvAssignment(tok):
		default:
			return false
		}
	}
	return noop
}

// noopPrograms are the exact editor strings that exit without touching the
// plan. Git runs the editor through the shell, so the match is on the whole
// string: a trailing `/true` on a command line, or a script named true in the
// working directory, is not a no-op.
var noopPrograms = map[string]bool{":": true, "true": true, "/bin/true": true, "/usr/bin/true": true}

// isEnvAssignment reports a `NAME=value` word as env takes it.
func isEnvAssignment(tok string) bool {
	name, _, ok := strings.Cut(tok, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

// checkGit judges one git call. literals[i] reports whether args[i] was plain
// text, with no expansion the guard cannot read, and params[i] whether it was
// a lone variable (see shellast.IsParamWord). noopEditor reports a sequence
// editor that leaves an interactive rebase's plan as it is. mainGranted waives
// the prompt for a push that names a protected branch (see checkRefspec).
//
// A call in a nested script that lost the outer shell's expansions never gets
// here: checkCall asks for it.
func checkGit(args []string, literals, params []bool, noopEditor, mainGranted bool) (hook.Verdict, bool) {
	// A top-level flag with an expansion in its own word (`-C$R`) renders as
	// the bare flag, so the guard would take the next word as its value and
	// misread the subcommand.
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			break
		}
		if !literals[i] {
			return hook.Asked(fmt.Sprintf("git with an expansion inside its top-level option %q - allow?", a)), true
		}
	}
	sub, rest := shellast.GitSubcommand(args)
	var prefix []string
	if sub != "" {
		prefix = args[:len(args)-len(rest)-1]
	}
	// An alias defined inline runs under a name no case below matches (`git
	// -c alias.p='push origin main' p`), and other keys name commands.
	if v, stop := checkGitConfig(prefix, literals[:len(prefix)]); stop {
		return v, true
	}

	switch sub {
	case "push":
		n := len(prefix)
		return checkPush(prefix, rest, literals[:n], params[:n], allLiteral(literals[n:]), mainGranted)
	case "send-pack", "http-push":
		return hook.Asked(fmt.Sprintf("git %s pushes refs to a remote - allow?", sub)), true
	case "subtree":
		if len(rest) > 0 && rest[0] == "push" {
			return hook.Asked("git subtree push detected - allow?"), true
		}
	case "rebase":
		return checkRebase(rest, allLiteral(literals[len(args)-len(rest):]), noopEditor)
	}
	return hook.Verdict{}, false
}

// checkRebase lets a rebase run unprompted: it rewrites only local history,
// `git reset --hard ORIG_HEAD` or the reflog undoes it, and publishing the
// result is a force push, which checkPush still guards.
//
// --exec (-x) scripts are not judged here: every nested rule checks them as
// scripts handed to a shell (see shellast.NestedScripts), so `-x 'go test'`
// runs and `-x 'git push --force'` asks. --interactive (-i) asks, since it
// hands the plan to an editor, unless that editor is a no-op (see
// noopSequenceEditor). Rebase arguments the guard cannot read literally ask
// too: they could hide -i, and an exec script built from them has no text to
// check. Expansions before the subcommand (`git -C "$dir" rebase`) cannot, so
// they do not count.
//
// rest are the tokens following `rebase`; literal reports whether all of them
// were plain text.
func checkRebase(rest []string, literal, noopEditor bool) (hook.Verdict, bool) {
	if !literal {
		return hook.Asked("git rebase with a shell expansion in its arguments - allow?"), true
	}
	if shellast.ParseRebase(rest).Interactive && !noopEditor {
		return hook.Asked("git rebase -i detected - allow?"), true
	}
	return hook.Verdict{}, false
}

// checkGh judges one gh call other than `gh api` (see checkGhAPI). args are
// the tokens following `gh`.
//
// granted lets `gh pr merge`, `gh release create` and `gh workflow run` run
// unprompted where the session's grant names them: the user approved the
// skill that ends on them (see package grant), which is the approval the
// prompt would have asked for. named reports that the two words naming the
// command (`pr merge`) are plain text in a script that lost no expansions. The
// rest may hold expansions -- a PR number in a variable, `--target "$(git
// rev-parse HEAD)"` -- because a grant waives the operation whatever it is
// pointed at, and a command an expansion runs is judged as its own call.
func checkGh(args []string, named bool, granted grant.Ops) (hook.Verdict, bool) {
	if len(args) == 0 {
		return hook.Verdict{}, false
	}
	waived := func(op grant.Op) bool { return named && granted.Has(op) }
	switch args[0] {
	case "pr":
		if len(args) > 1 {
			switch args[1] {
			case "merge":
				if waived(grant.PRMerge) {
					return hook.Verdict{}, false
				}
				return hook.Asked("gh pr merge merges and may delete the branch - allow?"), true
			case "close":
				return hook.Asked("gh pr close closes the pull request, and with --delete-branch " +
					"deletes its branch - allow?"), true
			}
		}
	case "issue":
		if len(args) > 1 && args[1] == "delete" {
			return hook.Asked("gh issue delete removes the issue for good - allow?"), true
		}
	case "release":
		if len(args) > 1 {
			switch args[1] {
			case "create":
				if waived(grant.ReleaseCreate) {
					return hook.Verdict{}, false
				}
				return hook.Asked("gh release create publishes a release and tag - allow?"), true
			case "delete":
				return hook.Asked("gh release delete removes a published release and its assets - allow?"), true
			}
		}
	case "repo":
		if len(args) > 1 {
			switch args[1] {
			case "delete":
				return hook.Denied("[BLOCKED] gh repo delete not allowed"), true
			case "rename":
				return hook.Asked("gh repo rename changes the repository's name and URL - allow?"), true
			case "sync":
				return hook.Asked("gh repo sync can update (or with --force reset) a branch - allow?"), true
			case "archive":
				return hook.Asked("gh repo archive makes the repository read-only - allow?"), true
			case "edit":
				return hook.Asked("gh repo edit changes the repository's settings, which can make it " +
					"public - allow?"), true
			}
		}
	case "secret", "variable":
		if len(args) > 1 {
			switch args[1] {
			case "set":
				return hook.Asked(fmt.Sprintf("gh %s set changes a value workflows run with - allow?", args[0])), true
			case "delete", "remove":
				return hook.Asked(fmt.Sprintf("gh %s %s removes a value workflows run with - allow?",
					args[0], args[1])), true
			}
		}
	case "workflow":
		if len(args) > 1 && args[1] == "run" {
			if waived(grant.WorkflowRun) {
				return hook.Verdict{}, false
			}
			return hook.Asked("gh workflow run dispatches a workflow (may trigger a deploy) - allow?"), true
		}
	case "run":
		if len(args) > 1 {
			switch args[1] {
			case "cancel", "rerun", "delete":
				return hook.Asked(fmt.Sprintf("gh run %s mutates a workflow run - allow?", args[1])), true
			}
		}
	}
	return hook.Verdict{}, false
}

// ghAPIArg is one word after `gh api`, as the flag scan reads it.
type ghAPIArg struct {
	// text is the word as gh receives it when fixed is set, and only what
	// the guard could read of it otherwise.
	text string
	// fixed reports a word the guard can read: plain text the shell passes
	// on as one argument.
	fixed bool
	// whole reports an unread word that still reaches gh as exactly one
	// argument, which is all a flag's value has to be.
	whole bool
	// operand reports an unread word that can only be operands whatever it
	// expands to: each argument it yields starts with literal text other than
	// a dash, and gh takes a flag only from a leading dash.
	operand bool
}

// ghAPIArgs reads the words after `gh api` with read, which is
// shellast.Census.Arg or its ArgIfQuoted. An expansion does not make the call
// unreadable by itself: quoted, it stays inside its word, so `gh api
// "repos/$r/tags"` passes one endpoint and `--jq ".[] | select(.n == \"$n\")"`
// one filter, whatever the variables hold. What the guard has to know is the
// method and whether a payload is sent, and those sit in words it can still
// read. Unquoted, a variable's value may split into several words, any of
// them a flag, and a glob may match a file named like one.
func ghAPIArgs(words []*syntax.Word, read func(*syntax.Word) shellast.Arg) []ghAPIArg {
	args := make([]ghAPIArg, len(words))
	for i, w := range words {
		a := read(w)
		args[i] = ghAPIArg{
			text:    a.Text,
			fixed:   a.Kind == shellast.ArgFixed,
			whole:   a.Kind >= shellast.ArgOne,
			operand: a.Kind >= shellast.ArgGlobbed && a.Lead != "" && !strings.HasPrefix(a.Lead, "-"),
		}
	}
	return args
}

// checkGhAPI stops `gh api` calls that write: a DELETE is denied, any other
// write asks. An explicit method flag settles the question on its own. Failing
// that, gh switches the request to POST as soon as a payload is supplied - a
// request parameter (-f/--raw-field, -F/--field) or a body (--input) - so those
// are writes carrying no method flag at all. An explicit non-mutating method
// keeps a payload harmless, since gh then sends parameters as a query string,
// so a payload only counts when no method was given. Both behaviours were
// confirmed against gh 2.97.0 by observing the method it sent to a local
// server.
//
// The one POST that runs unprompted is a GraphQL read (see readsGraphQL), which
// has no other way to travel.
//
// A call with an expansion that hides the method, or that could be any flag,
// asks (see ghAPICall.unread) -- unless quoting is all it lacks. Where the
// same words in double quotes would run unprompted, the call is denied with
// that rewrite as the reason: the agent can make it without a human, and the
// call it sends next is judged afresh.
//
// words are the words following `api`, and exact whether they are the text gh
// will receive.
func checkGhAPI(words []*syntax.Word, vars shellast.Census, exact bool) (hook.Verdict, bool) {
	asWritten := ghAPIArgs(words, vars.Arg)
	v, guarded, unread := judgeGhAPI(asWritten, exact)
	if !unread {
		return v, guarded
	}
	quoted := ghAPIArgs(words, vars.ArgIfQuoted)
	if _, stops, _ := judgeGhAPI(quoted, exact); stops {
		return v, true
	}
	var loose []string
	for i, w := range words {
		if asWritten[i] != quoted[i] {
			loose = append(loose, wordSource(w))
		}
	}
	return hook.Denied(fmt.Sprintf(reasonQuoteGhAPI, strings.Join(loose, "  "))), true
}

// reasonQuoteGhAPI takes the unquoted words, as written.
const reasonQuoteGhAPI = "Blocked: this gh api call has an unquoted shell expansion or glob character: %s. " +
	"The shell may turn such a word into several, and any of them could be a flag such as -X DELETE, " +
	"so the guard cannot tell what the call does. Nothing else about it needs approval. Put each of " +
	"those words in double quotes, as in `gh api \"repos/o/r/commits/$SHA\"`, and this gh api call " +
	"needs no approval."

// wordSource returns w as it is written in the command.
func wordSource(w *syntax.Word) string {
	var sb strings.Builder
	if err := syntax.NewPrinter().Print(&sb, w); err != nil {
		return shellast.WordLit(w)
	}
	return sb.String()
}

// judgeGhAPI is checkGhAPI for one reading of the words. unread reports that
// the verdict is the ask for an expansion the scan could not place.
func judgeGhAPI(args []ghAPIArg, exact bool) (v hook.Verdict, guarded, unread bool) {
	var call ghAPICall
	call.scan(args)

	posts := call.method == methodPost || (call.method == "" && call.payload != "")
	switch {
	case call.method == methodDelete:
		return hook.Denied("[BLOCKED] gh api DELETE not allowed"), true, false
	case call.unread:
		return hook.Asked("gh api with a shell expansion that could be a flag, or that is its method - allow? " +
			"(An expansion inside a quoted endpoint or flag value runs unprompted.)"), true, true
	case posts && exact && call.readsGraphQL():
	case posts && call.endpoint == graphQLEndpoint:
		return hook.Asked("gh api graphql may run a mutation: only a query written out in a literal " +
			"`-f query=...` runs unprompted - allow?"), true, false
	case isWritingMethod(call.method):
		return hook.Asked(fmt.Sprintf("gh api %s writes to GitHub - allow?", call.method)), true, false
	case posts:
		return hook.Asked(fmt.Sprintf(
			"gh api sends POST when %s is supplied, which writes to GitHub - allow? "+
				"(A read needs `--method GET`.)", call.payload,
		)), true, false
	}
	return hook.Verdict{}, false, false
}

// ghAPICall is what the flag scan needs to remember about one `gh api` call:
// the method it asks for, the kind of payload it carries, and what decides
// whether it is a GraphQL read.
type ghAPICall struct {
	method  string
	payload string
	// endpoint is the first operand and operands how many there are. gh takes
	// exactly one.
	endpoint string
	operands int
	// queries are the values of the raw `query` fields.
	queries []string
	// opaqueQuery marks a query the scan cannot read: one from a typed field,
	// which may name a file, or one spelled as a nested key.
	opaqueQuery bool
	// body marks a request body, which replaces the fields.
	body bool
	// unread marks an expansion the scan cannot place: a word that may be a
	// flag or several words, or the value of the method flag. The method and
	// payload read from the other words then say nothing certain.
	unread bool
}

const (
	payloadParam = "a request parameter"
	payloadBody  = "a request body"

	methodPost   = "POST"
	methodDelete = "DELETE"

	graphQLEndpoint = "graphql"
	queryField      = "query"
)

// writingOperations are the GraphQL operation keywords that are not a query. A
// document has to spell one out to do anything but read.
var writingOperations = []string{"mutation", "subscription"}

// readsGraphQL reports whether the call is a GraphQL request that can only
// read: its endpoint is `graphql`, its document comes from raw `query` fields
// alone, and no document contains a writing operation's keyword anywhere, not
// even inside a string or comment. Every other field of a GraphQL call is a
// variable or the operation name, neither of which can turn a query into a
// mutation.
func (g *ghAPICall) readsGraphQL() bool {
	if g.endpoint != graphQLEndpoint || g.operands != 1 || g.body || g.opaqueQuery || len(g.queries) == 0 {
		return false
	}
	for _, q := range g.queries {
		for _, keyword := range writingOperations {
			if strings.Contains(q, keyword) {
				return false
			}
		}
	}
	return true
}

// field records one request parameter, `key=value`. raw reports that gh sends
// the value as written (-f/--raw-field) and does not interpret it
// (-F/--field, where `@file` reads a file).
func (g *ghAPICall) field(param string, raw bool) {
	g.payload = payloadParam
	key, value, _ := strings.Cut(param, "=")
	name, _, nested := strings.Cut(key, "[")
	switch {
	case name != queryField:
	case raw && !nested:
		g.queries = append(g.queries, value)
	default:
		g.opaqueQuery = true
	}
}

// ghAPIValueLongFlags are the `gh api` long flags that take a value. They are
// listed so a value is never mistaken for the flag that follows it: in
// `gh api /x --jq -f` the `-f` is jq's expression, not a request parameter.
var ghAPIValueLongFlags = map[string]bool{
	"method": true, "field": true, "raw-field": true, "input": true,
	"header": true, "jq": true, "template": true, "hostname": true,
	"cache": true, "preview": true,
}

// ghAPIValueShorthands are the shorthand spellings of those flags. gh parses
// its flags with pflag, so shorthands bundle: `-if title=bug` is `--include`
// followed by `--raw-field title=bug`, and only the last letter of a bundle can
// take a value. Every value-taking shorthand must be here: one left out is
// read as a switch and its value as more flags (`-pXGET` as a GET method).
const ghAPIValueShorthands = "XFfHqtp"

// scan reads the method and payload flags out of the tokens following
// `gh api`, following pflag's rules: a shorthand's value is the rest of its
// token or the next one, an `=` directly after a shorthand is dropped
// (`-X=POST` is `-X POST`), and `--` ends the flags. Operands after `--` are
// counted but not read, so the endpoint of such a call stays unknown.
//
// A word the guard cannot read (see ghAPIArg) is taken only where what it
// holds cannot matter: as an operand, or as the value of a flag other than the
// method. Anywhere else it marks the call unread, and the scan goes on, so a
// DELETE spelled out beside it is still found.
func (g *ghAPICall) scan(args []ghAPIArg) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !a.fixed && !a.operand:
			g.unread = true
			// What can be read of it may still spell DELETE: `-XDELETE"$e"`.
			var spelled ghAPICall
			spelled.scan([]ghAPIArg{{text: a.text, fixed: true}})
			if spelled.method == methodDelete {
				g.method = methodDelete
			}
		case !a.fixed:
			g.operand(a.text)
		case a.text == "--":
			g.operands += len(args) - i - 1
			return
		case strings.HasPrefix(a.text, "--"):
			name, val, attached := strings.Cut(a.text[2:], "=")
			read := true
			if !attached && ghAPIValueLongFlags[name] && i+1 < len(args) {
				i++
				val, read = g.value(args[i])
			}
			switch name {
			case "method":
				g.setMethod(val, read)
			case "field":
				g.field(val, false)
			case "raw-field":
				g.field(val, true)
			case "input":
				g.payload, g.body = payloadBody, true
			}
		case len(a.text) > 1 && strings.HasPrefix(a.text, "-"):
			i += g.scanShorthands(a.text[1:], args[i+1:])
		default:
			g.operand(a.text)
		}
	}
}

// operand counts one operand; the first is the endpoint.
func (g *ghAPICall) operand(text string) {
	if g.operands == 0 {
		g.endpoint = text
	}
	g.operands++
}

// value takes a as the value of the flag before it. read is false when the
// guard cannot read it. A value that may not stay one argument could spill
// into flags of its own, so it marks the call unread.
func (g *ghAPICall) value(a ghAPIArg) (text string, read bool) {
	if !a.fixed && !a.whole {
		g.unread = true
	}
	return a.text, a.fixed
}

// scanShorthands reads one bundle of shorthand flags, returning how many of the
// following words it consumed as a flag value.
func (g *ghAPICall) scanShorthands(bundle string, next []ghAPIArg) (consumed int) {
	for bundle != "" {
		flag := bundle[0]
		bundle = bundle[1:]
		if !strings.ContainsRune(ghAPIValueShorthands, rune(flag)) {
			// A boolean shorthand; the rest of the bundle is more flags.
			continue
		}

		val, read := strings.TrimPrefix(bundle, "="), true
		bundle = ""
		if val == "" && len(next) > 0 {
			val, read = g.value(next[0])
			consumed = 1
		}

		switch flag {
		case 'X':
			g.setMethod(val, read)
		case 'f':
			g.field(val, true)
		case 'F':
			g.field(val, false)
		}
		// The remaining value-taking shorthands (-H, -q, -t, -p) say nothing about
		// whether the call writes; their value is consumed above so it is not
		// read as a flag of its own.
	}
	return consumed
}

// setMethod records an explicit method. An empty value is a method flag gh
// rejects outright, and must not erase a method given earlier in the command.
// One the guard cannot read may be any method, DELETE included, and is DELETE
// where that is what its readable text spells (`-X DELETE"$e"`).
func (g *ghAPICall) setMethod(val string, read bool) {
	switch {
	case !read:
		g.unread = true
		if strings.EqualFold(val, methodDelete) {
			g.method = methodDelete
		}
	case val != "":
		g.method = strings.ToUpper(val)
	}
}

// isWritingMethod reports a method that changes something and that a human may
// approve. DELETE is not among them: checkGhAPI denies it.
func isWritingMethod(m string) bool {
	switch m {
	case "PUT", methodPost, "PATCH":
		return true
	}
	return false
}

func allLiteral(literals []bool) bool {
	for _, l := range literals {
		if !l {
			return false
		}
	}
	return true
}
