package hook

import (
	"strings"
	"testing"
)

// TestEncodeWireFormat pins the exact bytes Claude Code receives, down to the
// trailing newline json.Encoder adds -- and that an allow is no bytes at all.
func TestEncodeWireFormat(t *testing.T) {
	cases := []struct {
		name    string
		verdict Verdict
		want    string
	}{
		// An explicit allow would approve the call past the harness's own
		// permission rules and classifier.
		{
			name:    "allow says nothing",
			verdict: Allowed(),
			want:    "",
		},
		{
			name:    "allow says nothing even with a reason set",
			verdict: Verdict{Decision: Allow, Reason: "ignored"},
			want:    "",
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
			for _, req := range []*Request{NewRequest("Bash", "", "", "ls"), nil} {
				got, err := Encode(tc.verdict, req)
				if err != nil {
					t.Fatalf("Encode: %v", err)
				}
				if string(got) != tc.want {
					t.Errorf("bytes mismatch\n got: %q\nwant: %q", got, tc.want)
				}
			}
		})
	}
}

func TestMerge(t *testing.T) {
	cases := []struct {
		name     string
		in       []Verdict
		decision Decision
		reason   string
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
			name:     "a repeated reason is said once",
			in:       []Verdict{Asked("one"), Asked("two"), Asked("one")},
			decision: Ask,
			reason:   "one two",
		},
		{
			name:     "an empty reason at the winning level is skipped",
			in:       []Verdict{{Decision: Deny}, Denied("real")},
			decision: Deny,
			reason:   "real",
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
		})
	}
}

// TestReadDecodesCwd covers the field relative paths are resolved against. A
// payload without one, or with one of the wrong type, must still decode: the
// rules that use Cwd treat the place as unknown, and the rest are unaffected.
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

func TestReadMalformedInput(t *testing.T) {
	for _, in := range []string{"", "not json at all", "{", "[]"} {
		if _, err := Read(strings.NewReader(in)); err == nil {
			t.Errorf("Read(%q) succeeded; a payload that cannot be decoded must report an error "+
				"so the caller can stay silent", in)
		}
	}
}

// TestReadKeepsUsableFieldsBesideBrokenOnes is the point of decoding tool_input
// field by field. tool_input is filled in by the model, so a wrong-typed field
// is reachable from the thing being guarded: if one of them failed the whole
// payload, the Request would come back empty and no rule would fire.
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
		{
			name:    "a Droid tool name is translated",
			stdin:   `{"tool_name":"Execute","tool_input":{"command":"ls"}}`,
			tool:    "Bash",
			command: "ls",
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

func TestScriptIsReadForBashOnly(t *testing.T) {
	bash := NewRequest("Bash", "", "", "cd /repo && ls -la")
	calls := bash.Calls()
	if len(calls) != 2 || calls[1].Name() != "ls" || calls[1].Dir != "/repo" {
		t.Errorf("Bash calls = %+v, want cd then ls in /repo", calls)
	}

	// A command field on another tool is not a shell command.
	if calls := NewRequest("Read", "", "", "ls -la").Calls(); len(calls) != 0 {
		t.Errorf("a non-Bash payload's command field was read as shell: %+v", calls)
	}
}

// TestScriptUsesRequestPlace pins that the payload's cwd and the request's
// home reach the reader, which is what relative and `~` paths resolve against.
func TestScriptUsesRequestPlace(t *testing.T) {
	req := NewRequest("Bash", "", "", "cd ~/src && ls; (cd sub && pwd)")
	req.Cwd, req.Home = "/repo", "/home/u"
	var got []string
	for _, c := range req.Calls() {
		got = append(got, c.Name()+"@"+c.Dir)
	}
	want := "cd@/repo ls@/home/u/src cd@/home/u/src pwd@/home/u/src/sub"
	if strings.Join(got, " ") != want {
		t.Errorf("calls = %q, want %q", strings.Join(got, " "), want)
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
