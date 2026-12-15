// Package rules is the registry of guards and the dispatcher that runs them.
//
// The set of guards, the tools each one inspects, and the order they run in are
// all stated here. settings.json only names the binary and the matcher that
// covers every rule (see Matcher), so adding a guard is a change to this file
// and nothing else.
package rules

import (
	"fmt"
	"slices"
	"strings"

	"agent-hooks/internal/hook"
	"agent-hooks/internal/rules/awscli"
	"agent-hooks/internal/rules/credfiles"
	"agent-hooks/internal/rules/dangerousgit"
	"agent-hooks/internal/rules/dangerousrm"
	"agent-hooks/internal/rules/protectgrant"
	"agent-hooks/internal/rules/rootcd"
	"agent-hooks/internal/rules/supabaseremote"
)

// Rule is one guard. Check is pure: it reads the Request, returns a Verdict,
// and does no I/O and no exiting.
type Rule struct {
	// Name identifies the rule on the command line and in `list` output.
	Name string
	// Tools are the tool names this rule inspects. A rule is skipped for any
	// other tool, so it contributes no verdict at all.
	Tools []string
	// Nested reports whether the rule also runs over the scripts the command
	// hands to a nested shell (`bash -c '...'`; see hook.Request.Embedded).
	// It belongs to the rule rather than the dispatcher because a nested shell
	// changes what some guards mean: enforce-root opts out, since a `cd` in a
	// child shell is confined to it and is exactly the case that rule already
	// allows in `( ... )` form.
	Nested bool
	Check  func(*hook.Request) hook.Verdict
}

// all is the registered rule set, in run order. Order is not arbitrary: it
// decides how reasons are joined when several rules land on the same decision.
var all = []Rule{
	{Name: credfiles.Name, Tools: []string{"Read", "Edit", "Write", "Bash", "Grep"}, Nested: true, Check: credfiles.Check},
	{Name: awscli.Name, Tools: []string{"Bash"}, Nested: true, Check: awscli.Check},
	{Name: supabaseremote.Name, Tools: []string{"Bash"}, Nested: true, Check: supabaseremote.Check},
	{Name: dangerousgit.Name, Tools: []string{"Bash"}, Nested: true, Check: dangerousgit.Check},
	{Name: protectgrant.Name, Tools: []string{"Edit", "Write", "Bash"}, Nested: true, Check: protectgrant.Check},
	{Name: dangerousrm.Name, Tools: []string{"Bash"}, Nested: true, Check: dangerousrm.Check},
	{Name: rootcd.Name, Tools: []string{"Bash"}, Check: rootcd.Check},
}

// All returns the registered rules in run order.
func All() []Rule { return slices.Clone(all) }

// ByName returns the rule with the given name.
func ByName(name string) (Rule, bool) {
	for _, r := range all {
		if r.Name == name {
			return r, true
		}
	}
	return Rule{}, false
}

// Matcher is the settings.json "matcher" value covering every registered rule:
// the union of their tools, in first-seen order. The single hook entry must be
// registered with this, or a rule silently stops running.
func Matcher() string {
	var tools []string
	for _, r := range all {
		for _, t := range r.Tools {
			if !slices.Contains(tools, t) {
				tools = append(tools, t)
			}
		}
	}
	return strings.Join(tools, "|")
}

// DroidMatcher is Matcher in Factory Droid's tool names (see hook.DroidTool):
// the matcher the PreToolUse entry in .factory/settings.base.json needs.
func DroidMatcher() string {
	tools := strings.Split(Matcher(), "|")
	for i, t := range tools {
		tools[i] = hook.DroidTool(t)
	}
	return strings.Join(tools, "|")
}

// AntigravityMatcher is Matcher in Antigravity's tool names (see
// hook.AntigravityTool): the matcher the PreToolUse entry in
// .gemini/config/hooks.json needs. Tools with no Antigravity counterpart (such
// as Grep) are omitted.
func AntigravityMatcher() string {
	var tools []string
	for t := range strings.SplitSeq(Matcher(), "|") {
		if agy, ok := hook.AntigravityTool(t); ok && !slices.Contains(tools, agy) {
			tools = append(tools, agy)
		}
	}
	return strings.Join(tools, "|")
}

// Applies reports whether r inspects the given tool.
func (r Rule) Applies(toolName string) bool {
	return slices.Contains(r.Tools, toolName)
}

// Apply runs every rule that applies to req and reduces the results to the one
// verdict the binary emits. Rules marked Nested are run again over each script
// the command runs without writing it where it runs (see
// shellast.NestedScripts), so a guarded command is caught whether it is
// written out, passed to `bash -c`, eval, xargs or a function that runs its
// arguments, or held in a variable.
//
// A command longer than maxCommandLen is asked about unread.
func Apply(rs []Rule, req *hook.Request) hook.Verdict {
	if len(req.Command) > maxCommandLen {
		return hook.Asked(fmt.Sprintf("this command is %d bytes long, more than the guards read (%d), so none "+
			"of it was checked. Allow? (Put long text in a file with the Write tool, or split the command, and "+
			"each part is checked in full.)", len(req.Command), maxCommandLen))
	}
	nested, complete := req.EmbeddedWithin()

	var verdicts []hook.Verdict
	if !complete {
		// Answering on the scripts that were read would let the rest through.
		verdicts = append(verdicts, hook.Asked("part of what this command runs is unchecked: it runs commands "+
			"indirectly (through eval, a variable, a function, xargs or a shell's input) and there are more of "+
			"them, nested deeper, or put together in more steps than the guards follow. Allow? (Written out "+
			"directly, or split into smaller commands, each one is checked in full.)"))
	}
	for _, r := range rs {
		if !r.Applies(req.ToolName) {
			continue
		}
		verdicts = append(verdicts, checkSafely(r, req))
		if !r.Nested {
			continue
		}
		for _, sub := range nested {
			verdicts = append(verdicts, markNested(checkSafely(r, sub)))
		}
	}
	return hook.Merge(verdicts)
}

// maxCommandLen caps the command the guards read. Their reading is not
// linear in every shape of command, and a hook that runs out of time lets
// its command through; this is several times the longest command an agent
// writes, and far below the length where the slowest shape takes seconds.
const maxCommandLen = 64 << 10

// nestedPrefix opens the reason for a verdict a rule reached inside a command
// this one runs without writing it where it runs (see shellast.NestedScripts).
// Without it the reason describes a command the user cannot find in the tool
// call: the prompt for `bash -c 'rm -rf ~'` would report a recursive rm
// against a command whose visible words contain no rm at all.
const nestedPrefix = "Inside a command this one runs indirectly (through bash -c, eval, a function or " +
	"variable, xargs, find -exec, or a shell's input): "

// A rewrite is of the inner script alone and cannot stand in for the whole
// command, so inside a nested script it blocks instead.
func markNested(v hook.Verdict) hook.Verdict {
	switch v.Decision {
	case hook.Allow:
		return v
	case hook.Rewrite:
		return hook.Denied(nestedPrefix + "a guard asked to rewrite this script, which cannot be " +
			"done from outside it, so the command is blocked unchanged. Run the script's commands " +
			"directly rather than through `bash -c`, eval or trap.")
	}
	v.Reason = nestedPrefix + v.Reason
	return v
}

// checkSafely runs one rule's Check and converts a panic into a Deny.
//
// Every rule shares this process, so an unrecovered panic would take the whole
// binary down and emit no decision at all -- and a guard that says nothing lets
// the action through unchecked. Containing the panic here means a rule that
// crashes still blocks, and the rules that did not crash still get to speak.
func checkSafely(r Rule, req *hook.Request) (v hook.Verdict) {
	defer func() {
		if p := recover(); p != nil {
			v = hook.Denied(fmt.Sprintf(
				"The %s guard failed while checking this command (%v), so the command is blocked rather "+
					"than allowed unchecked. The other guards ran normally. Re-run to retry; if it repeats, "+
					"the guard has a bug on this input.", r.Name, p,
			))
		}
	}()
	return r.Check(req)
}
