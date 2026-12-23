// Package rules is the registry of guards and the dispatcher that runs them.
//
// The set of guards, the tools each one inspects, and the order they run in are
// all stated here. settings.json only names the binary and the matcher that
// covers every rule (see Matcher), so adding a guard is a change to this file
// and nothing else.
//
// Every guard is a tripwire: it asks or denies when it recognises a guarded
// operation written out in the tool call, and otherwise has nothing to say.
// None of them approves a call. When no guard fires the binary stays silent
// and the harness decides as it would with no hook -- its permission rules, and
// in Claude Code's auto mode the classifier, which reads the call in context
// and through any interpreter. A guard therefore never asks because it could
// not read a command: that question belongs to the layer that can.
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
	"agent-hooks/internal/rules/supabaseremote"
)

// Rule is one guard. Check reads the Request and returns a Verdict; it never
// exits. A Bash rule reads the command through Request.Calls, which already
// holds the calls of any script handed to a nested shell.
type Rule struct {
	// Name identifies the rule on the command line and in `list` output.
	Name string
	// Tools are the tool names this rule inspects. A rule is skipped for any
	// other tool, so it contributes no verdict at all.
	Tools []string
	Check func(*hook.Request) hook.Verdict
}

// all is the registered rule set, in run order. Order is not arbitrary: it
// decides how reasons are joined when several rules land on the same decision.
var all = []Rule{
	{Name: credfiles.Name, Tools: []string{"Read", "Edit", "Write", "Bash", "Grep"}, Check: credfiles.Check},
	{Name: awscli.Name, Tools: []string{"Bash"}, Check: awscli.Check},
	{Name: supabaseremote.Name, Tools: []string{"Bash"}, Check: supabaseremote.Check},
	{Name: dangerousgit.Name, Tools: []string{"Bash"}, Check: dangerousgit.Check},
	{Name: protectgrant.Name, Tools: []string{"Edit", "Write", "Bash"}, Check: protectgrant.Check},
	{Name: dangerousrm.Name, Tools: []string{"Bash"}, Check: dangerousrm.Check},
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

// maxCommandLen caps the command the guards read. Parsing is not linear in
// every shape of command, and a hook that runs out of time is no better than
// one that says nothing; this is several times the longest command an agent
// writes. A longer one goes unread, to the harness's own checks.
const maxCommandLen = 256 << 10

// Apply runs every rule that applies to req and reduces the results to the one
// verdict the binary emits.
func Apply(rs []Rule, req *hook.Request) hook.Verdict {
	if len(req.Command) > maxCommandLen {
		return hook.Allowed()
	}
	var verdicts []hook.Verdict
	for _, r := range rs {
		if r.Applies(req.ToolName) {
			verdicts = append(verdicts, checkSafely(r, req))
		}
	}
	return hook.Merge(verdicts)
}

// checkSafely runs one rule's Check and converts a panic into a Deny.
//
// Every rule shares this process, so an unrecovered panic would take the whole
// binary down with the verdicts of the rules that did not crash. Containing it
// here means a rule that crashes blocks, loudly enough to get fixed, and the
// others still get to speak.
func checkSafely(r Rule, req *hook.Request) (v hook.Verdict) {
	defer func() {
		if p := recover(); p != nil {
			v = hook.Denied(fmt.Sprintf(
				"The %s guard failed while checking this command (%v), so the command is blocked rather "+
					"than let through unchecked. The other guards ran normally. Re-run to retry; if it repeats, "+
					"the guard has a bug on this input.", r.Name, p,
			))
		}
	}()
	return r.Check(req)
}
