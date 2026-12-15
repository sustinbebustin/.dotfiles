package hook

import (
	"slices"
	"strings"
	"testing"

	"agent-hooks/internal/shellast"
)

// TestEncodeWireFormat pins the exact bytes Claude Code receives, down to the
// omitted reason on an allow and the trailing newline json.Encoder adds.
func TestEncodeWireFormat(t *testing.T) {
	cases := []struct {
		name    string
		verdict Verdict
		want    string
	}{
		{
			name:    "allow carries no reason",
			verdict: Allowed(),
			want:    `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"}}` + "\n",
		},
		{
			name:    "allow drops a reason that was set anyway",
			verdict: Verdict{Decision: Allow, Reason: "ignored"},
			want:    `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"}}` + "\n",
		},
		{
			name:    "ask carries its reason",
			verdict: Asked("git push detected - allow?"),
			want: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask",` +
				`"permissionDecisionReason":"git push detected - allow?"}}` + "\n",
		},
		{
			name:    "deny carries its reason",
			verdict: Denied("[BLOCKED] gh repo delete not allowed"),
			want: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",` +
				`"permissionDecisionReason":"[BLOCKED] gh repo delete not allowed"}}` + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Encode(tc.verdict, NewRequest("Bash", "", "", "ls"))
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("bytes mismatch\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

// TestEncodeRewrite pins the rewrite on the wire: an allow carrying the whole
// tool input with only the command replaced, since updatedInput replaces the
// input object outright, and the note as context for the model.
func TestEncodeRewrite(t *testing.T) {
	stdin := `{"tool_name":"Bash","tool_input":{"command":"cd /a; ls","description":"List","timeout":5000}}`
	req, err := Read(strings.NewReader(stdin))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	got, err := Encode(Rewritten("(\ncd /a; ls\n)", "ran confined"), req)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow",` +
		`"updatedInput":{"command":"(\ncd /a; ls\n)","description":"List","timeout":5000},` +
		`"additionalContext":"ran confined"}}` + "\n"
	if string(got) != want {
		t.Errorf("bytes mismatch\n got: %q\nwant: %q", got, want)
	}

	asked := Verdict{Decision: Ask, Reason: "push?", Command: "(\ncd /a; ls\n)", Note: "ran confined"}
	got, err = Encode(asked, req)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	want = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask",` +
		`"permissionDecisionReason":"push?",` +
		`"updatedInput":{"command":"(\ncd /a; ls\n)","description":"List","timeout":5000},` +
		`"additionalContext":"ran confined"}}` + "\n"
	if string(got) != want {
		t.Errorf("ask with a rewrite: bytes mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestMerge(t *testing.T) {
	cases := []struct {
		name     string
		in       []Verdict
		decision Decision
		reason   string
		command  string
		note     string
	}{
		{
			name:     "no applicable rule is an allow",
			in:       nil,
			decision: Allow,
		},
		{
			name:     "all allow is an allow",
			in:       []Verdict{Allowed(), Allowed()},
			decision: Allow,
		},
		{
			name:     "a single ask wins over allows",
			in:       []Verdict{Allowed(), Asked("a"), Allowed()},
			decision: Ask,
			reason:   "a",
		},
		{
			name:     "deny beats ask whatever the order",
			in:       []Verdict{Asked("a"), Denied("d")},
			decision: Deny,
			reason:   "d",
		},
		{
			name:     "deny beats ask when the deny comes first",
			in:       []Verdict{Denied("d"), Asked("a")},
			decision: Deny,
			reason:   "d",
		},
		{
			name:     "reasons at the winning level are joined in order",
			in:       []Verdict{Denied("first"), Asked("skipped"), Denied("second")},
			decision: Deny,
			reason:   "first second",
		},
		{
			name:     "asks join too",
			in:       []Verdict{Asked("one"), Asked("two")},
			decision: Ask,
			reason:   "one two",
		},
		{
			name:     "an empty reason at the winning level is skipped",
			in:       []Verdict{{Decision: Deny}, Denied("real")},
			decision: Deny,
			reason:   "real",
		},
		{
			name:     "a rewrite wins over allows",
			in:       []Verdict{Allowed(), Rewritten("(ls)", "note")},
			decision: Rewrite,
			command:  "(ls)",
			note:     "note",
		},
		// Approving the original would run it unrewritten, so the ask carries
		// the rewrite and the user approves the command that will run.
		{
			name:     "an ask beats a rewrite but keeps its command",
			in:       []Verdict{Rewritten("(ls)", "note"), Asked("a")},
			decision: Ask,
			reason:   "a",
			command:  "(ls)",
			note:     "note",
		},
		{
			name:     "a deny drops the rewrite",
			in:       []Verdict{Rewritten("(ls)", "note"), Denied("d")},
			decision: Deny,
			reason:   "d",
		},
		{
			name:     "two identical rewrites agree",
			in:       []Verdict{Rewritten("(ls)", "note"), Rewritten("(ls)", "note")},
			decision: Rewrite,
			command:  "(ls)",
			note:     "note",
		},
		{
			name:     "two different rewrites deny",
			in:       []Verdict{Rewritten("(ls)", "a"), Rewritten("(pwd)", "b")},
			decision: Deny,
			reason:   conflictingRewrites,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Merge(tc.in)
			if got.Decision != tc.decision {
				t.Errorf("decision = %q, want %q", got.Decision, tc.decision)
			}
			if got.Reason != tc.reason {
				t.Errorf("reason = %q, want %q", got.Reason, tc.reason)
			}
			if got.Command != tc.command {
				t.Errorf("command = %q, want %q", got.Command, tc.command)
			}
			if got.Note != tc.note {
				t.Errorf("note = %q, want %q", got.Note, tc.note)
			}
		})
	}
}

// TestReadDecodesCwd covers the field the rm guard resolves relative paths
// against. A payload without one, or with one of the wrong type, must still
// decode: the rules that use Cwd fall back to prompting, and the rest are
// unaffected.
func TestReadDecodesCwd(t *testing.T) {
	cases := []struct {
		name  string
		stdin string
		want  string
	}{
		{
			name:  "cwd is read",
			stdin: `{"tool_name":"Bash","cwd":"/repo","tool_input":{"command":"ls"}}`,
			want:  "/repo",
		},
		{
			name:  "an absent cwd is empty",
			stdin: `{"tool_name":"Bash","tool_input":{"command":"ls"}}`,
			want:  "",
		},
		{
			name:  "a wrong-typed cwd is empty",
			stdin: `{"tool_name":"Bash","cwd":42,"tool_input":{"command":"ls"}}`,
			want:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := Read(strings.NewReader(tc.stdin))
			if err != nil {
				t.Fatalf("Read() error = %v, want nil", err)
			}
			if req.Cwd != tc.want {
				t.Errorf("Cwd = %q, want %q", req.Cwd, tc.want)
			}
			if req.Command != "ls" {
				t.Errorf("Command = %q, want %q -- cwd must not take its neighbours with it",
					req.Command, "ls")
			}
		})
	}
}

// TestEmbeddedCwd pins that a nested shell's script is placed in the payload's
// cwd only while the parent cannot have moved before starting it.
func TestEmbeddedCwd(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{`bash -c 'rm -rf build'`, "/repo"},
		{`cd /repo && bash -c 'rm -rf build'`, "/repo"},
		{`cd / && bash -c 'rm -rf home'`, ""},
		{`cd "$D" && bash -c 'rm -rf build'`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			req := NewRequest("Bash", "", "", tc.cmd)
			req.Cwd = "/repo"
			subs := req.Embedded()
			if len(subs) != 1 {
				t.Fatalf("Embedded() returned %d requests, want 1", len(subs))
			}
			if subs[0].Cwd != tc.want {
				t.Errorf("Cwd = %q, want %q", subs[0].Cwd, tc.want)
			}
		})
	}
}

// TestEmbeddedRebaseExec pins that a rebase's exec script is checked as a
// nested script, and never in the session cwd: git runs it at the top of the
// worktree, wherever that is.
func TestEmbeddedRebaseExec(t *testing.T) {
	req := NewRequest("Bash", "", "", `git rebase -x 'rm -rf build' main`)
	req.Cwd = "/repo"
	subs := req.Embedded()
	if len(subs) != 1 {
		t.Fatalf("Embedded() returned %d requests, want 1", len(subs))
	}
	if subs[0].Command != "rm -rf build" || subs[0].Cwd != "" {
		t.Errorf("Embedded()[0] = %q in %q, want %q in %q", subs[0].Command, subs[0].Cwd, "rm -rf build", "")
	}
}

// TestEmbeddedOrigin pins that a nested script is marked as one, and as lossy
// when the parent interpolated into its text, including a script nested inside
// a lossy one.
func TestEmbeddedOrigin(t *testing.T) {
	cases := []struct {
		cmd  string
		want []Origin
	}{
		{`bash -c 'rm -rf /tmp/x'`, []Origin{Nested}},
		{`bash -c "rm -rf /tmp$X/home"`, []Origin{NestedLossy}},
		{`bash -c "bash -c 'rm -rf /tmp/x' $X"`, []Origin{NestedLossy, NestedLossy}},
		{`git rebase -x 'rm -rf build' main`, []Origin{Nested}},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			if got := NewRequest("Bash", "", "", tc.cmd).Origin; got != Direct {
				t.Errorf("parent Origin = %d, want Direct", got)
			}
			subs := NewRequest("Bash", "", "", tc.cmd).Embedded()
			got := make([]Origin, len(subs))
			for i, sub := range subs {
				got[i] = sub.Origin
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Origins = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadMalformedInput(t *testing.T) {
	for _, in := range []string{"", "not json at all", "{", "[]"} {
		if _, err := Read(strings.NewReader(in)); err == nil {
			t.Errorf("Read(%q) succeeded; a payload that cannot be decoded must report an error "+
				"so the caller can fall back to an allow", in)
		}
	}
}

// TestReadKeepsUsableFieldsBesideBrokenOnes is the point of decoding tool_input
// field by field. tool_input is filled in by the model, so a wrong-typed field
// is reachable from the thing being guarded: if one of them failed the whole
// payload, the Request would come back empty and every rule would allow.
func TestReadKeepsUsableFieldsBesideBrokenOnes(t *testing.T) {
	cases := []struct {
		name     string
		stdin    string
		tool     string
		command  string
		filePath string
	}{
		{
			name:    "a wrong-typed file_path does not hide the command",
			stdin:   `{"tool_name":"Bash","tool_input":{"command":"rm -rf /etc","file_path":123}}`,
			tool:    "Bash",
			command: "rm -rf /etc",
		},
		{
			name:     "a wrong-typed path does not hide file_path",
			stdin:    `{"tool_name":"Read","tool_input":{"file_path":".env","path":42}}`,
			tool:     "Read",
			filePath: ".env",
		},
		{
			name:    "a null field reads as not supplied",
			stdin:   `{"tool_name":"Bash","tool_input":{"command":"ls","file_path":null}}`,
			tool:    "Bash",
			command: "ls",
		},
		{
			name:  "tool_input that is not an object yields no fields",
			stdin: `{"tool_name":"Bash","tool_input":"rm -rf /"}`,
			tool:  "Bash",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Read(strings.NewReader(tc.stdin))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got.ToolName != tc.tool {
				t.Errorf("ToolName = %q, want %q", got.ToolName, tc.tool)
			}
			if got.Command != tc.command {
				t.Errorf("Command = %q, want %q", got.Command, tc.command)
			}
			if got.FilePath != tc.filePath {
				t.Errorf("FilePath = %q, want %q", got.FilePath, tc.filePath)
			}
		})
	}
}

func TestNewRequestParsesShellForBashOnly(t *testing.T) {
	bash := NewRequest("Bash", "", "", "ls -la")
	if _, ok := bash.Shell.File(); !ok {
		t.Error("Bash command was not parsed")
	}

	// A command field on another tool is not a shell command.
	read := NewRequest("Read", "", "", "ls -la")
	if _, ok := read.Shell.File(); ok {
		t.Error("a non-Bash payload's command field was parsed as shell")
	}
	if got := read.Shell.Status(); got != shellast.Absent {
		t.Errorf("non-Bash shell status = %v, want Absent", got)
	}
}

func TestNewRequestFallsBackToPathField(t *testing.T) {
	// Grep names its argument `path`; the file tools name it `file_path`.
	if got := NewRequest("Grep", "", "/repo/secrets.yaml", "").FilePath; got != "/repo/secrets.yaml" {
		t.Errorf("FilePath = %q, want the path field to fill it", got)
	}
	// file_path wins when both are present.
	if got := NewRequest("Read", "/a", "/b", "").FilePath; got != "/a" {
		t.Errorf("FilePath = %q, want %q", got, "/a")
	}
}

func TestUnparseableCommandIsDistinctFromAbsent(t *testing.T) {
	// credfiles depends on telling these apart: it fails closed on a command it
	// could not parse, but allows one that was never there.
	if got := NewRequest("Bash", "", "", `echo "unterminated`).Shell.Status(); got != shellast.Unparseable {
		t.Errorf("status = %v, want Unparseable", got)
	}
	if got := NewRequest("Bash", "", "", "").Shell.Status(); got != shellast.Absent {
		t.Errorf("status = %v, want Absent", got)
	}
}

func TestReadAntigravity(t *testing.T) {
	cases := []struct {
		name      string
		stdin     string
		tool      string
		command   string
		filePath  string
		cwd       string
		sessionID string
	}{
		{
			name:      "run_command maps to Bash with CommandLine",
			stdin:     `{"toolCall":{"id":"t1","name":"run_command","args":{"CommandLine":"git status","WaitMsBeforeAsync":5000}},"cwd":"/repo","conversationId":"conv-1"}`,
			tool:      "Bash",
			command:   "git status",
			cwd:       "/repo",
			sessionID: "conv-1",
		},
		{
			name:     "read_file maps to Read with Path",
			stdin:    `{"toolCall":{"name":"read_file","args":{"Path":"/repo/.env"}},"cwd":"/repo"}`,
			tool:     "Read",
			filePath: "/repo/.env",
			cwd:      "/repo",
		},
		{
			name:     "write_file maps to Write",
			stdin:    `{"toolCall":{"name":"write_file","args":{"Path":"/repo/a.txt","Content":"hi"}}}`,
			tool:     "Write",
			filePath: "/repo/a.txt",
		},
		{
			name:     "edit_file maps to Edit",
			stdin:    `{"toolCall":{"name":"edit_file","args":{"Path":"/repo/a.txt","Target":"x","Replacement":"y"}}}`,
			tool:     "Edit",
			filePath: "/repo/a.txt",
		},
		{
			name:    "wrong-typed Path does not hide CommandLine",
			stdin:   `{"toolCall":{"name":"run_command","args":{"CommandLine":"rm -rf /etc","Path":123}}}`,
			tool:    "Bash",
			command: "rm -rf /etc",
		},
		{
			name:  "malformed toolCall still selects Antigravity format",
			stdin: `{"toolCall":"bad"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Read(strings.NewReader(tc.stdin))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got.Format != FormatAntigravity {
				t.Errorf("Format = %v, want FormatAntigravity", got.Format)
			}
			if got.ToolName != tc.tool {
				t.Errorf("ToolName = %q, want %q", got.ToolName, tc.tool)
			}
			if got.Command != tc.command {
				t.Errorf("Command = %q, want %q", got.Command, tc.command)
			}
			if got.FilePath != tc.filePath {
				t.Errorf("FilePath = %q, want %q", got.FilePath, tc.filePath)
			}
			if got.Cwd != tc.cwd {
				t.Errorf("Cwd = %q, want %q", got.Cwd, tc.cwd)
			}
			if got.SessionID != tc.sessionID {
				t.Errorf("SessionID = %q, want %q", got.SessionID, tc.sessionID)
			}
		})
	}
}

func TestEncodeAntigravityWireFormat(t *testing.T) {
	req := &Request{Format: FormatAntigravity}
	cases := []struct {
		name    string
		verdict Verdict
		want    string
	}{
		{
			name:    "allow carries no reason",
			verdict: Allowed(),
			want:    `{"decision":"allow"}` + "\n",
		},
		{
			name:    "ask uses force_ask so cached allow rules cannot bypass guards",
			verdict: Asked("git reset detected"),
			want:    `{"decision":"force_ask","reason":"git reset detected"}` + "\n",
		},
		{
			name:    "deny carries reason",
			verdict: Denied("[BLOCKED] secret file"),
			want:    `{"decision":"deny","reason":"[BLOCKED] secret file"}` + "\n",
		},
		{
			name:    "rewrite sends allow with CommandLine overwrite",
			verdict: Rewritten("(\ncd /a; ls\n)", "confined"),
			want:    `{"decision":"allow","overwrite":{"CommandLine":"(\ncd /a; ls\n)"}}` + "\n",
		},
		{
			name:    "ask with rewrite sends force_ask and CommandLine overwrite",
			verdict: Verdict{Decision: Ask, Reason: "push?", Command: "(\ncd /a; git push\n)", Note: "confined"},
			want:    `{"decision":"force_ask","reason":"push?","overwrite":{"CommandLine":"(\ncd /a; git push\n)"}}` + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Encode(tc.verdict, req)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("bytes mismatch\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}
