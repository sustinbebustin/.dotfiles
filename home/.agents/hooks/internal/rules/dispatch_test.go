package rules

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"agent-hooks/internal/hook"
)

func rule(name string, tools []string, check func(*hook.Request) hook.Verdict) Rule {
	return Rule{Name: name, Tools: tools, Check: check}
}

func allow(*hook.Request) hook.Verdict { return hook.Allowed() }

// TestApplySkipsRulesThatDoNotMatchTheTool pins per-rule tool filtering: a rule
// that does not list the tool is not consulted, so it cannot contribute a
// verdict. The single settings.json matcher is the union of every rule's tools,
// so rules do see tools they did not ask for.
func TestApplySkipsRulesThatDoNotMatchTheTool(t *testing.T) {
	ran := false
	rs := []Rule{rule("bash-only", []string{"Bash"}, func(*hook.Request) hook.Verdict {
		ran = true
		return hook.Denied("should not be reached")
	})}

	got := Apply(rs, hook.NewRequest("Read", "/etc/hosts", "", ""))
	if ran {
		t.Error("a rule ran for a tool it does not list")
	}
	if got.Decision != hook.Allow {
		t.Errorf("decision = %q, want allow", got.Decision)
	}
}

func TestApplyMergesApplicableRules(t *testing.T) {
	rs := []Rule{
		rule("a", []string{"Bash"}, func(*hook.Request) hook.Verdict { return hook.Asked("ask-reason") }),
		rule("b", []string{"Bash"}, allow),
		rule("c", []string{"Bash"}, func(*hook.Request) hook.Verdict { return hook.Denied("deny-reason") }),
		rule("d", []string{"Read"}, func(*hook.Request) hook.Verdict { return hook.Denied("wrong tool") }),
	}

	got := Apply(rs, hook.NewRequest("Bash", "", "", "ls"))
	if got.Decision != hook.Deny {
		t.Fatalf("decision = %q, want deny", got.Decision)
	}
	if got.Reason != "deny-reason" {
		t.Errorf("reason = %q, want only the winning rule's reason", got.Reason)
	}
}

// TestPanickingRuleDeniesAndDoesNotSilenceTheRest is the reason checkSafely
// exists: every rule shares one process, and an unrecovered panic would emit no
// decision at all, which lets the command through unchecked.
func TestPanickingRuleDeniesAndDoesNotSilenceTheRest(t *testing.T) {
	after := false
	rs := []Rule{
		rule("boom", []string{"Bash"}, func(*hook.Request) hook.Verdict {
			panic("index out of range")
		}),
		rule("after", []string{"Bash"}, func(*hook.Request) hook.Verdict {
			after = true
			return hook.Allowed()
		}),
	}

	got := Apply(rs, hook.NewRequest("Bash", "", "", "ls"))
	if got.Decision != hook.Deny {
		t.Fatalf("decision = %q, want deny -- a guard that crashed must not allow the command", got.Decision)
	}
	if !strings.Contains(got.Reason, "boom") {
		t.Errorf("reason does not name the failing guard: %s", got.Reason)
	}
	if !strings.Contains(got.Reason, "index out of range") {
		t.Errorf("reason does not carry the panic value: %s", got.Reason)
	}
	if !after {
		t.Error("a rule after the panicking one did not run")
	}
}

// TestPanickingRuleLosesToARealDeny keeps the containment message from crowding
// out a guard that actually has something to say.
func TestPanickingRuleLosesToARealDeny(t *testing.T) {
	rs := []Rule{
		rule("boom", []string{"Bash"}, func(*hook.Request) hook.Verdict { panic("boom") }),
		rule("real", []string{"Bash"}, func(*hook.Request) hook.Verdict { return hook.Denied("[BLOCKED] rm -rf /") }),
	}

	got := Apply(rs, hook.NewRequest("Bash", "", "", "ls"))
	if !strings.Contains(got.Reason, "[BLOCKED] rm -rf /") {
		t.Errorf("the real deny reason was lost: %s", got.Reason)
	}
}

func TestByName(t *testing.T) {
	for _, r := range All() {
		got, ok := ByName(r.Name)
		if !ok {
			t.Errorf("ByName(%q) did not find a registered rule", r.Name)
			continue
		}
		if got.Name != r.Name {
			t.Errorf("ByName(%q) returned %q", r.Name, got.Name)
		}
	}
	if _, ok := ByName("no-such-rule"); ok {
		t.Error("ByName found a rule that is not registered")
	}
}

// TestAllReturnsACopy guards the registry against a caller that reorders or
// overwrites the slice it gets back.
func TestAllReturnsACopy(t *testing.T) {
	got := All()
	if len(got) == 0 {
		t.Fatal("no rules registered")
	}
	original := got[0].Name
	got[0] = Rule{Name: "clobbered"}
	if All()[0].Name != original {
		t.Error("All() exposes the registry; a caller can overwrite it")
	}
}

func TestEveryRuleIsUsable(t *testing.T) {
	for _, r := range All() {
		if r.Name == "" {
			t.Error("a rule has no name")
		}
		if len(r.Tools) == 0 {
			t.Errorf("rule %q lists no tools, so it never runs", r.Name)
		}
		if r.Check == nil {
			t.Errorf("rule %q has no Check", r.Name)
		}
	}
}

// TestApplyRunsNestedRulesOverEmbeddedScripts is the reason Rule.Nested exists:
// a guarded command handed to `bash -c` is invisible to a walk of the outer
// tree, where the whole script is one quoted word.
func TestApplyRunsNestedRulesOverEmbeddedScripts(t *testing.T) {
	var seen []string
	rs := []Rule{rule("nested", []string{"Bash"}, func(req *hook.Request) hook.Verdict {
		seen = append(seen, req.Command)
		return hook.Allowed()
	})}
	rs[0].Nested = true

	Apply(rs, hook.NewRequest("Bash", "", "", `bash -c 'rm -rf ~'`))

	want := []string{`bash -c 'rm -rf ~'`, "rm -rf ~"}
	if !slices.Equal(seen, want) {
		t.Errorf("rule saw %q, want %q", seen, want)
	}
}

// TestApplyAsksWhenScriptsGoUnread pins the fail-closed end of the cap on
// nested scripts: a command that hands out more than are read is not waved
// through on the ones that were.
func TestApplyAsksWhenScriptsGoUnread(t *testing.T) {
	rs := []Rule{rule("nested", []string{"Bash"}, func(*hook.Request) hook.Verdict { return hook.Allowed() })}
	rs[0].Nested = true

	// Each word a relay is handed starts a script of its own.
	handed := func(words int) string {
		var sb strings.Builder
		sb.WriteString(`try() { "$@"; }; try`)
		for i := range words {
			sb.WriteString(" w" + strconv.Itoa(i))
		}
		return sb.String()
	}
	if got := Apply(rs, hook.NewRequest("Bash", "", "", handed(50))); got.Decision != hook.Allow {
		t.Errorf("a command with few nested scripts = %s, want allow (reason: %s)", got.Decision, got.Reason)
	}
	if got := Apply(rs, hook.NewRequest("Bash", "", "", handed(5000))); got.Decision != hook.Ask {
		t.Errorf("a command with more nested scripts than are read = %s, want ask", got.Decision)
	}
}

// TestApplyAsksAboutACommandTooLongToRead pins the cap on the command itself:
// past it no rule runs, and the command is not waved through unread.
func TestApplyAsksAboutACommandTooLongToRead(t *testing.T) {
	ran := false
	rs := []Rule{rule("any", []string{"Bash"}, func(*hook.Request) hook.Verdict {
		ran = true
		return hook.Allowed()
	})}
	fits := "echo " + strings.Repeat("a", maxCommandLen-len("echo "))
	if got := Apply(rs, hook.NewRequest("Bash", "", "", fits)); got.Decision != hook.Allow || !ran {
		t.Errorf("a command of the longest length read = %s (rule ran: %v), want allow by the rule", got.Decision, ran)
	}
	ran = false
	if got := Apply(rs, hook.NewRequest("Bash", "", "", fits+"a")); got.Decision != hook.Ask || ran {
		t.Errorf("a command one byte longer = %s (rule ran: %v), want ask with no rule run", got.Decision, ran)
	}
}

// TestApplySkipsEmbeddedScriptsForRulesThatOptOut keeps enforce-root's
// behaviour: a `cd` in a child shell is confined to it, so the rule must not be
// handed the child's script.
func TestApplySkipsEmbeddedScriptsForRulesThatOptOut(t *testing.T) {
	var seen []string
	rs := []Rule{rule("flat", []string{"Bash"}, func(req *hook.Request) hook.Verdict {
		seen = append(seen, req.Command)
		return hook.Allowed()
	})}

	Apply(rs, hook.NewRequest("Bash", "", "", `bash -c 'cd /tmp'`))

	if want := []string{`bash -c 'cd /tmp'`}; !slices.Equal(seen, want) {
		t.Errorf("rule saw %q, want %q", seen, want)
	}
}

// TestNestedVerdictSaysWhereItCameFrom keeps the prompt honest: the reason
// describes a command the user cannot find in the words of the tool call, so it
// has to say that it came from a nested shell.
func TestNestedVerdictSaysWhereItCameFrom(t *testing.T) {
	rs := []Rule{rule("nested", []string{"Bash"}, func(req *hook.Request) hook.Verdict {
		if req.Command == "rm -rf ~" {
			return hook.Denied("recursive rm")
		}
		return hook.Allowed()
	})}
	rs[0].Nested = true

	got := Apply(rs, hook.NewRequest("Bash", "", "", `bash -c 'rm -rf ~'`))
	if got.Decision != hook.Deny {
		t.Fatalf("decision = %q, want deny", got.Decision)
	}
	if !strings.HasPrefix(got.Reason, nestedPrefix) {
		t.Errorf("reason = %q, want it to open with %q", got.Reason, nestedPrefix)
	}
	if !strings.HasSuffix(got.Reason, "recursive rm") {
		t.Errorf("reason = %q, want it to carry the rule's own words", got.Reason)
	}
}

// TestNestedRewriteBlocks keeps a rewrite of an inner script from standing in
// for the whole command, which would run the inner script alone.
func TestNestedRewriteBlocks(t *testing.T) {
	rs := []Rule{rule("nested", []string{"Bash"}, func(req *hook.Request) hook.Verdict {
		if req.Command == "ls" {
			return hook.Rewritten("(ls)", "note")
		}
		return hook.Allowed()
	})}
	rs[0].Nested = true

	got := Apply(rs, hook.NewRequest("Bash", "", "", `bash -c 'ls'`))
	if got.Decision != hook.Deny || got.Command != "" {
		t.Fatalf("got %q with command %q, want a deny with none", got.Decision, got.Command)
	}
}

// TestRepeatedFindingIsReportedOnce keeps one rule's several verdicts -- one per
// nested script -- from reading as several different problems.
func TestRepeatedFindingIsReportedOnce(t *testing.T) {
	rs := []Rule{rule("nested", []string{"Bash"}, func(req *hook.Request) hook.Verdict {
		if req.Command == "aws s3 ls" {
			return hook.Asked("AWS CLI command detected.")
		}
		return hook.Allowed()
	})}
	rs[0].Nested = true

	got := Apply(rs, hook.NewRequest("Bash", "", "", `bash -c 'aws s3 ls'; sh -c 'aws s3 ls'`))
	if n := strings.Count(got.Reason, "AWS CLI"); n != 1 {
		t.Errorf("reason names the finding %d times, want 1: %s", n, got.Reason)
	}
}
