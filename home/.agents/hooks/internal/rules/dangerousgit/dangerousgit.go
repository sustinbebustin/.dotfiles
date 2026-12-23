// Package dangerousgit asks before a git or gh call that publishes: a push to
// main or master, a forced or deleting push, a pushed tag, `gh pr merge`,
// `gh release create`, `gh workflow run`, a write through `gh api`, and the
// gh commands that change or remove a repository, release or secret.
//
// It is a tripwire for these operations written out, alone or behind a
// wrapper, a `cd`, or `bash -c '...'` (see package shell). A call it cannot
// read -- the subcommand or the branch held in a variable the command does not
// set -- is left to the harness's own checks. Local history (rebase, reset,
// branch -D) is not guarded: the reflog undoes it, and publishing the result
// is a push this rule sees.
//
// Three things waive a prompt, each for the plain form of one operation: the
// session's grant (package grant), a repository listed for the operation in
// the machine-local config (see waiver), and, for a push that names no branch,
// the branch actually checked out not being a protected one.
package dangerousgit

import (
	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// Name identifies this rule to the dispatcher.
const Name = "block-dangerous-git"

// Check returns the verdicts of every guarded git and gh call, worst first.
func Check(req *hook.Request) hook.Verdict {
	script := req.Script()
	w := newWaiver(req, script)
	var verdicts []hook.Verdict
	for i := range script.Calls {
		c := &script.Calls[i]
		var v hook.Verdict
		var hit bool
		switch c.Name() {
		case "git":
			v, hit = checkGit(c, script.Calls[:i], w)
		case "gh":
			v, hit = checkGh(c, w)
		}
		if hit {
			verdicts = append(verdicts, v)
		}
	}
	return hook.Merge(verdicts)
}

// literals returns the text of args when every one is literal.
func literals(args []shell.Arg) ([]string, bool) {
	out := make([]string, len(args))
	for i, a := range args {
		if !a.Literal {
			return nil, false
		}
		out[i] = a.Text
	}
	return out, true
}
