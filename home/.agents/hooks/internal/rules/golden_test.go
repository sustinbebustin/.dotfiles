package rules_test

import (
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"agent-hooks/internal/hook"
	"agent-hooks/internal/rules"
)

// testdata/decisions.json is a corpus of PreToolUse payloads and the decision
// the full rule set reaches on each. It exists because the per-rule unit tests
// cannot see what the rules do together: which one wins when two fire on the
// same command, and how their reasons are joined.
//
// A diff here is the point. Any change to a rule that moves a decision or
// rewords a reason shows up as a concrete before/after on real payloads, so an
// intended change is reviewable and an unintended one is caught. Regenerate
// with `make golden` and read the diff before committing.

// update rewrites the corpus instead of asserting against it.
var update = flag.Bool("update", false, "rewrite testdata/decisions.json from the current rules")

const goldenPath = "testdata/decisions.json"

type goldenCase struct {
	Name  string `json:"name"`
	Stdin string `json:"stdin"`
	// Decision and Reason are what the rules currently produce, not an
	// independent specification -- they are only as good as the review of the
	// diff that introduced them.
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	// Command and Note are a rewrite's replacement command and what the model
	// is told about it, carried by a rewrite or an ask that outranked one.
	Command string `json:"command,omitempty"`
	Note    string `json:"note,omitempty"`
}

func loadGolden(t *testing.T) []goldenCase {
	t.Helper()
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("reading %s: %v", goldenPath, err)
	}
	var cases []goldenCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("decoding %s: %v", goldenPath, err)
	}
	if len(cases) == 0 {
		t.Fatalf("%s is empty; there is nothing to compare against", goldenPath)
	}
	return cases
}

// decide runs the whole rule set over one recorded payload, the same way the
// binary does.
func decide(stdin string) hook.Verdict {
	req, err := hook.Read(strings.NewReader(stdin))
	if err != nil {
		// A payload that cannot be read is no grounds to block anything, which
		// is what the zero Request produces.
		req = &hook.Request{}
	}
	return rules.Apply(rules.All(), req)
}

// unsetAWSEnv removes every AWS_* variable for the test. block-aws-cli reads
// the hook's own environment (AWS_PROFILE, endpoint and credential variables),
// so without this the corpus would record whatever the developer's shell holds.
func unsetAWSEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "AWS_") {
			t.Setenv(k, "") // registers the restore of the original value
			if err := os.Unsetenv(k); err != nil {
				t.Fatalf("unsetting %s: %v", k, err)
			}
		}
	}
}

func TestDecisions(t *testing.T) {
	unsetAWSEnv(t)
	cases := loadGolden(t)

	if *update {
		for i := range cases {
			v := decide(cases[i].Stdin)
			cases[i].Decision, cases[i].Reason = v.Decision.String(), v.Reason
			cases[i].Command, cases[i].Note = v.Command, v.Note
		}
		raw, err := json.MarshalIndent(cases, "", "  ")
		if err != nil {
			t.Fatalf("encoding %s: %v", goldenPath, err)
		}
		if err := os.WriteFile(goldenPath, append(raw, '\n'), 0o644); err != nil {
			t.Fatalf("writing %s: %v", goldenPath, err)
		}
		t.Logf("rewrote %s with %d cases; review the diff", goldenPath, len(cases))
		return
	}

	seen := make(map[string]bool, len(cases))
	for _, tc := range cases {
		if seen[tc.Name] {
			t.Errorf("duplicate case name %q; names must be unique to be addressable", tc.Name)
		}
		seen[tc.Name] = true

		t.Run(tc.Name, func(t *testing.T) {
			got := decide(tc.Stdin)
			if got.Decision.String() != tc.Decision {
				t.Fatalf("decision = %q, want %q\n  payload: %s\n   reason: %s",
					got.Decision, tc.Decision, tc.Stdin, got.Reason)
			}
			if got.Reason != tc.Reason {
				t.Fatalf("reason mismatch\n got: %q\nwant: %q", got.Reason, tc.Reason)
			}
			if got.Command != tc.Command || got.Note != tc.Note {
				t.Fatalf("rewrite mismatch\n got: %q, %q\nwant: %q, %q", got.Command, got.Note, tc.Command, tc.Note)
			}
		})
	}
}

// TestEveryDecisionIsExercised keeps the corpus honest. A golden that only ever
// records allows would pass no matter how the guards broke.
func TestEveryDecisionIsExercised(t *testing.T) {
	counts := map[string]int{}
	for _, tc := range loadGolden(t) {
		counts[tc.Decision]++
	}
	for _, want := range []string{"allow", "rewrite", "ask", "deny"} {
		if counts[want] == 0 {
			t.Errorf("no payload in the corpus produces %q", want)
		}
	}
}

// TestReasonAccompaniesEveryBlock pins the wire contract at corpus scale: an ask
// or a deny with no reason gives the user nothing to act on, and a rewrite
// without its command and note runs nothing new and tells the model nothing.
func TestReasonAccompaniesEveryBlock(t *testing.T) {
	for _, tc := range loadGolden(t) {
		blocks := tc.Decision == "ask" || tc.Decision == "deny"
		if blocks && strings.TrimSpace(tc.Reason) == "" {
			t.Errorf("%s: %s carries no reason", tc.Name, tc.Decision)
		}
		if !blocks && tc.Reason != "" {
			t.Errorf("%s: %s carries a reason (%q), which is dropped on the wire", tc.Name, tc.Decision, tc.Reason)
		}
		switch {
		case tc.Decision == "rewrite" && (tc.Command == "" || tc.Note == ""):
			t.Errorf("%s: rewrite without a command and a note", tc.Name)
		case (tc.Decision == "allow" || tc.Decision == "deny") && tc.Command != "":
			t.Errorf("%s: %s carries command %q, which only a rewrite or an ask applies", tc.Name, tc.Decision, tc.Command)
		}
	}
}

// wiring is the registered rule set, written out independently of the registry.
// Deriving it from rules.All() would make the test vacuous: the point is that a
// rule quietly losing a tool, or the order changing, fails here rather than
// silently going unguarded. Order matters because it decides how reasons join.
//
// nested is pinned for the same reason: a rule that loses it stops looking
// inside `bash -c '...'`, and every payload that does not use a nested shell
// goes on passing.
var wiring = []struct {
	name   string
	tools  []string
	nested bool
}{
	{"block-credential-files", []string{"Read", "Edit", "Write", "Bash", "Grep"}, true},
	{"block-aws-cli", []string{"Bash"}, true},
	{"block-supabase-remote", []string{"Bash"}, true},
	{"block-dangerous-git", []string{"Bash"}, true},
	{"protect-grants", []string{"Edit", "Write", "Bash"}, true},
	{"block-dangerous-rm", []string{"Bash"}, true},
	// enforce-root is not nested: a `cd` inside a child shell is confined to
	// it, which is the case the rule deliberately allows.
	{"enforce-root", []string{"Bash"}, false},
}

func TestRegistryWiring(t *testing.T) {
	all := rules.All()
	if len(all) != len(wiring) {
		t.Fatalf("registry has %d rules, want %d", len(all), len(wiring))
	}
	for i, r := range all {
		if r.Name != wiring[i].name {
			t.Errorf("rule %d is %q, want %q -- order decides how reasons are joined",
				i, r.Name, wiring[i].name)
		}
		if !slices.Equal(r.Tools, wiring[i].tools) {
			t.Errorf("%s tools = %v, want %v", r.Name, r.Tools, wiring[i].tools)
		}
		if r.Nested != wiring[i].nested {
			t.Errorf("%s nested = %v, want %v", r.Name, r.Nested, wiring[i].nested)
		}
	}
}

// guardCmd is the command every harness registers the guard binary as.
const guardCmd = "$HOME/.agents/hooks/agent-guard-bin"

// settingsBases are the tracked settings bases that register the guard,
// relative to this package, with the matcher each harness needs; `dot stow`
// merges each into the settings.json beside it. They live in the same repo, so
// the test can read the real files rather than copies that could drift.
var settingsBases = []struct {
	path    string
	matcher func() string
}{
	{"../../../../.claude/settings.base.json", rules.Matcher},
	{"../../../../.factory/settings.base.json", rules.DroidMatcher},
}

// TestSettingsMatcherMatchesRegistry pins the one thing that cannot be checked
// from inside the binary: the matcher written in each settings file. The
// harness invokes the hook only for tools named there, so a tool that is in the
// registry but not in the matcher is a rule that silently stops guarding, with
// nothing in the Go build or the test suite to notice.
//
// Comparing against rules.Matcher() alone would be a tautology -- it is defined
// as the union of every rule's tools. The files are the independent side.
func TestSettingsMatcherMatchesRegistry(t *testing.T) {
	for _, base := range settingsBases {
		t.Run(base.path, func(t *testing.T) {
			raw, err := os.ReadFile(base.path)
			if err != nil {
				t.Fatalf("reading %s: %v. This test compares the registry against the "+
					"real hook registration; if the file moved, update settingsBases.", base.path, err)
			}

			var settings struct {
				Hooks struct {
					PreToolUse []struct {
						Matcher string `json:"matcher"`
						Hooks   []struct {
							Command string `json:"command"`
						} `json:"hooks"`
					} `json:"PreToolUse"`
				} `json:"hooks"`
			}
			if err := json.Unmarshal(raw, &settings); err != nil {
				t.Fatalf("decoding %s: %v", base.path, err)
			}

			entries := settings.Hooks.PreToolUse
			if len(entries) != 1 {
				t.Fatalf("%s has %d PreToolUse entries, want exactly 1 -- "+
					"every rule is dispatched by the single agent-guard binary", base.path, len(entries))
			}
			if got, want := entries[0].Matcher, base.matcher(); got != want {
				t.Errorf("matcher = %q, registry needs %q. "+
					"Tools missing from the matcher are never sent to the hook.", got, want)
			}

			cmds := entries[0].Hooks
			if len(cmds) != 1 || cmds[0].Command != guardCmd {
				t.Errorf("PreToolUse command = %v, want exactly [%q]", cmds, guardCmd)
			}
		})
	}
}

// TestAntigravityHooksMatcherMatchesRegistry pins the Antigravity hooks.json
// PreToolUse matcher against rules.AntigravityMatcher, the same way
// TestSettingsMatcherMatchesRegistry pins Claude Code and Factory Droid.
func TestAntigravityHooksMatcherMatchesRegistry(t *testing.T) {
	const path = "../../../../.gemini/config/hooks.json"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	var cfg map[string]struct {
		PreToolUse []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"PreToolUse"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decoding %s: %v", path, err)
	}

	guard, ok := cfg["agent-guard"]
	if !ok {
		t.Fatalf("%s has no agent-guard entry", path)
	}
	if len(guard.PreToolUse) != 1 {
		t.Fatalf("%s agent-guard has %d PreToolUse entries, want 1", path, len(guard.PreToolUse))
	}
	if got, want := guard.PreToolUse[0].Matcher, rules.AntigravityMatcher(); got != want {
		t.Errorf("matcher = %q, registry needs %q", got, want)
	}
	cmds := guard.PreToolUse[0].Hooks
	if len(cmds) != 1 || cmds[0].Command != guardCmd {
		t.Errorf("PreToolUse command = %v, want exactly [%q]", cmds, guardCmd)
	}
}
