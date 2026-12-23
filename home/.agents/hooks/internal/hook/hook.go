// Package hook holds the parts of a PreToolUse hook that are the same across
// every rule: decoding the tool payload into a Request, reducing the rules'
// verdicts into one (see Merge), and rendering it onto stdout.
package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"agent-hooks/internal/config"
	"agent-hooks/internal/grant"
	"agent-hooks/internal/shell"
)

// Decision is the verdict a rule reaches. Rules return one of these. They are
// ordered by severity, which is how Merge picks the winner.
type Decision int

const (
	// Allow means the rule found nothing to act on. It is not an approval:
	// the guard then says nothing, and the harness decides as it would have
	// with no hook at all (see Encode).
	Allow Decision = iota
	// Ask means the action is risky enough that a human should approve it
	// case by case.
	Ask
	// Deny means the action is not permitted at all.
	Deny
)

// String names a Decision. "ask" and "deny" are also wire values. A value
// outside the enum renders as Decision(n), which no consumer accepts -- it is a
// bug signal, not a wire value.
func (d Decision) String() string {
	switch d {
	case Allow:
		return "allow"
	case Ask:
		return "ask"
	case Deny:
		return "deny"
	}
	return fmt.Sprintf("Decision(%d)", int(d))
}

// Verdict is a Decision plus the reason shown to the user and the model. Reason
// is required for Ask and Deny and ignored otherwise.
type Verdict struct {
	Decision Decision
	Reason   string
}

// Allowed is the verdict for "nothing to act on here".
func Allowed() Verdict { return Verdict{Decision: Allow} }

// Asked is the verdict for "a human should approve this".
func Asked(reason string) Verdict { return Verdict{Decision: Ask, Reason: reason} }

// Denied is the verdict for "this is not permitted".
func Denied(reason string) Verdict { return Verdict{Decision: Deny, Reason: reason} }

// Format identifies which harness wire protocol a hook payload used, so Encode
// renders the matching response shape. The zero value is Claude Code (shared
// with Factory Droid).
type Format int

const (
	// FormatClaude is the wire format shared by Claude Code and Factory Droid.
	FormatClaude Format = iota
	// FormatAntigravity is Google Antigravity's camelCase hook wire format.
	FormatAntigravity
)

// input is the subset of the PreToolUse payload the rules read. tool_input
// varies by tool, so the fields the rules look at are pulled out of it
// individually.
//
// Everything is held as raw JSON and decoded field by field on purpose. A
// single typed struct decodes all-or-nothing, so one field of an unexpected
// type -- and tool_input is filled in by the model -- would fail the whole
// payload and hand the rules an empty Request, which no rule acts on.
type input struct {
	ToolName  json.RawMessage `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
	Cwd       json.RawMessage `json:"cwd"`
	SessionID json.RawMessage `json:"session_id"`

	// Antigravity fields: camelCase with the tool name and args nested under
	// toolCall. Presence of toolCall selects FormatAntigravity.
	ToolCall       json.RawMessage `json:"toolCall"`
	ConversationID json.RawMessage `json:"conversationId"`
}

// jsonString decodes raw as a JSON string. A field that is absent, null, or of
// some other type yields "", which reads as "not supplied" -- the fields are
// independent, so an unusable one must not take its neighbours with it.
func jsonString(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// toolInputFields decodes tool_input into its raw fields. A tool_input that is
// not an object yields no fields rather than an error.
func toolInputFields(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return fields
}

// droidTools maps Factory Droid's tool names onto the Claude Code tools they
// stand in for, so one rule set guards both harnesses. Droid's payload has the
// same shape under its own names: Execute carries tool_input.command like Bash,
// Create carries file_path like Write. Read, Edit and Grep share their names.
// ApplyPatch has no counterpart -- it carries patch text and no file_path -- so
// it is not matched and its edits go unguarded.
var droidTools = map[string]string{"Execute": "Bash", "Create": "Write"}

// antigravityTools maps Antigravity's tool names onto the Claude Code tools
// they stand in for, so one rule set guards Claude Code, Factory Droid, and
// Antigravity. Antigravity has no separate Grep tool (search runs through
// run_command).
var antigravityTools = map[string]string{
	"run_command": "Bash",
	"read_file":   "Read",
	"write_file":  "Write",
	"edit_file":   "Edit",
}

// CanonicalTool returns the Claude Code name for a tool, translating a Droid
// or Antigravity name and passing every other name through.
func CanonicalTool(name string) string {
	if canonical, ok := droidTools[name]; ok {
		return canonical
	}
	if canonical, ok := antigravityTools[name]; ok {
		return canonical
	}
	return name
}

// DroidTool returns the name Droid uses for a Claude Code tool: the inverse of
// CanonicalTool.
func DroidTool(name string) string {
	for droid, canonical := range droidTools {
		if canonical == name {
			return droid
		}
	}
	return name
}

// AntigravityTool returns the name Antigravity uses for a Claude Code tool, or
// false when Antigravity has no counterpart tool (such as Grep).
func AntigravityTool(name string) (string, bool) {
	for agy, canonical := range antigravityTools {
		if canonical == name {
			return agy, true
		}
	}
	return "", false
}

// output is the Claude Code / Factory Droid PreToolUse wire format.
type output struct {
	HookSpecificOutput struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
	} `json:"hookSpecificOutput"`
}

// antigravityOutput is Antigravity's PreToolUse wire format.
type antigravityOutput struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// Request is one decoded PreToolUse payload.
type Request struct {
	ToolName string
	// FilePath is tool_input.file_path, falling back to tool_input.path for
	// the tools that name the field that way (Grep).
	FilePath string
	// Glob is tool_input.glob, the file pattern Grep narrows its search to.
	Glob    string
	Command string
	// Cwd is the directory the agent ran the tool in, which is what a
	// relative path in the command is relative to. It is empty when the payload
	// carried none; a rule that resolves paths must still work without it.
	Cwd string
	// Home is the user's home directory, which `~` and `$HOME` in a command
	// stand for. Empty means the process's own (os.UserHomeDir); tests set it.
	Home string
	// Config is the machine-local configuration, attached by the binary after
	// decoding. It is deliberately not a NewRequest parameter: the rule tests
	// that need it set it directly, and the rest get the zero value, which is
	// the no-config state.
	Config config.Config
	// SessionID is the harness session the tool call belongs to. It is empty
	// when the payload carried none.
	SessionID string
	// Granted are the prompts the session's grant waives (see package grant).
	// Like Config it is attached by the binary after decoding, since finding
	// out reads the filesystem; the zero value is the no-grant state.
	Granted grant.Ops
	// Format records which harness wire format Read decoded, so Encode emits
	// the matching response shape.
	Format Format

	script *shell.Script
}

// NewRequest builds a Request from already-decoded fields. It is the seam the
// rule tests construct payloads through. Cwd and Config are set as fields
// rather than passed here, so this does not grow into a row of interchangeable
// string parameters.
func NewRequest(toolName, filePath, path, command string) *Request {
	if filePath == "" {
		filePath = path
	}
	return &Request{ToolName: toolName, FilePath: filePath, Command: command}
}

// HomeDir returns the directory `~` stands for in this request, or "" when it
// is not known.
func (r *Request) HomeDir() string {
	if r.Home != "" {
		return r.Home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// Script returns the command read as shell (see package shell), parsed once on
// first use. It is empty for any tool but Bash: nothing in the payload
// guarantees the tool is what the matcher said, and a `command` field on
// another tool is not a shell command.
func (r *Request) Script() shell.Script {
	if r.script == nil {
		var s shell.Script
		if r.ToolName == "Bash" {
			s = shell.Parse(r.Command, r.Cwd, r.HomeDir())
		}
		r.script = &s
	}
	return *r.script
}

// Calls returns the calls the command plainly makes.
func (r *Request) Calls() []shell.Call { return r.Script().Calls }

// Read decodes the hook payload from stdin. A Droid tool name is translated to
// its Claude Code counterpart (see CanonicalTool), so the rules see one
// vocabulary.
//
// Only a payload that is not JSON at all is an error, and it is reported as "no
// usable input" rather than as a hard failure: a hook that cannot read its input
// has no grounds to block anything, and the caller treats this as an Allow.
// Within a payload that does parse, a field of the wrong type is dropped on its
// own and the rest is still checked.
func Read(r io.Reader) (*Request, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("reading hook input from stdin: %w", err)
	}
	var in input
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("decoding hook input as JSON: %w", err)
	}
	if len(in.ToolCall) > 0 && len(in.ToolName) == 0 {
		tc := toolInputFields(in.ToolCall)
		fields := toolInputFields(tc["args"])
		req := NewRequest(
			CanonicalTool(jsonString(tc["name"])),
			jsonString(fields["Path"]),
			"",
			jsonString(fields["CommandLine"]),
		)
		req.Format = FormatAntigravity
		req.Cwd = jsonString(in.Cwd)
		req.SessionID = jsonString(in.ConversationID)
		return req, nil
	}
	fields := toolInputFields(in.ToolInput)
	req := NewRequest(
		CanonicalTool(jsonString(in.ToolName)),
		jsonString(fields["file_path"]),
		jsonString(fields["path"]),
		jsonString(fields["command"]),
	)
	req.Glob = jsonString(fields["glob"])
	req.Cwd = jsonString(in.Cwd)
	req.SessionID = jsonString(in.SessionID)
	return req, nil
}

// Encode renders v as the PreToolUse wire bytes, including the trailing
// newline json.Encoder writes. It does no I/O, so tests can pin the exact
// bytes without running a binary. req may be nil, which means Claude Code's
// format.
//
// An Allow in Claude Code's format is no bytes at all. A hook that answers
// "allow" approves the call: Claude Code then skips its own permission rules'
// prompt and, in auto mode, the classifier that reviews every other call. A
// guard that only looks for a few operations has no business approving the
// rest, so it stays silent and the harness decides as if no hook had run.
//
// Antigravity is answered "allow" as before: what its silence means is not
// documented, so the reply it is known to accept is kept.
func Encode(v Verdict, req *Request) ([]byte, error) {
	if req != nil && req.Format == FormatAntigravity {
		return encodeAntigravity(v)
	}
	if v.Decision == Allow {
		return nil, nil
	}
	var out output
	out.HookSpecificOutput.HookEventName = "PreToolUse"
	out.HookSpecificOutput.PermissionDecision = v.Decision.String()
	out.HookSpecificOutput.PermissionDecisionReason = v.Reason

	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeAntigravity renders v in Antigravity's PreToolUse wire format.
//
// Ask maps to "force_ask" rather than "ask" so cached "Always Allow" command
// rules (such as command(git)) cannot silently bypass a safety guard prompt.
func encodeAntigravity(v Verdict) ([]byte, error) {
	var out antigravityOutput
	switch v.Decision {
	case Allow:
		out.Decision = Allow.String()
	case Ask:
		out.Decision = "force_ask"
		out.Reason = v.Reason
	default:
		out.Decision = v.Decision.String()
		out.Reason = v.Reason
	}

	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Render writes v, reached on req, to stdout as a PreToolUse decision and
// exits: 0 when the decision was written, 2 when it could not be. It never
// returns. req may be nil (see Encode).
func Render(name string, req *Request, v Verdict) {
	raw, err := Encode(v, req)
	if err == nil {
		_, err = os.Stdout.Write(raw)
	}
	if err != nil {
		// An ask or deny that cannot be written would reach the harness as
		// silence, which lets the call through to its own checks. So this
		// fails closed: exit 2 blocks the tool call on PreToolUse and hands
		// stderr to the model as the reason.
		//
		// This covers a genuine write failure on the target (a full disk, EIO).
		// It does not cover stdout being closed outright: the Go runtime reopens
		// closed standard descriptors onto /dev/null before main runs, so the
		// write reports success and the decision is silently discarded. That
		// branch is therefore unreachable from a closed stdout and is left
		// unverified.
		fatalf(name, "could not write the hook decision (%v). Blocking this action rather than "+
			"letting it through unchecked; retry once stdout works.%s", err, reasonTail(v.Reason))
	}
	os.Exit(0)
}

func reasonTail(reason string) string {
	if reason == "" {
		return ""
	}
	return " Original reason: " + reason
}

// fatalf reports a hook-level failure on stderr and exits 2, which blocks the
// tool call on PreToolUse.
func fatalf(name, format string, args ...any) {
	fmt.Fprintf(os.Stderr, name+": "+format+"\n", args...)
	os.Exit(2)
}
