// Package hook holds the parts of a PreToolUse hook that are the same across
// every rule: decoding the tool payload into a Request, reducing the rules'
// verdicts into one (see Merge), and rendering it onto stdout.
package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"

	"agent-hooks/internal/config"
	"agent-hooks/internal/grant"
	"agent-hooks/internal/shellast"
)

// Decision is the verdict a rule reaches. Rules return one of these. They are
// ordered by severity, which is how Merge picks the winner.
type Decision int

const (
	// Allow means the rule found nothing to act on.
	Allow Decision = iota
	// Rewrite means the action may run, but only as the rule's replacement
	// command: an equivalent the guards allow.
	Rewrite
	// Ask means the action is risky enough that a human should approve it
	// case by case.
	Ask
	// Deny means the action is not permitted at all.
	Deny
)

// String names a Decision. Every name but "rewrite" is also its wire value; a
// rewrite goes out as an allow carrying the new input (see Encode). A value
// outside the enum renders as Decision(n), which no consumer accepts -- it is a
// bug signal, not a wire value.
func (d Decision) String() string {
	switch d {
	case Allow:
		return "allow"
	case Rewrite:
		return "rewrite"
	case Ask:
		return "ask"
	case Deny:
		return "deny"
	}
	return fmt.Sprintf("Decision(%d)", int(d))
}

// Verdict is a Decision plus the reason shown to the user and the model. Reason
// is required for Ask and Deny and ignored otherwise.
//
// Command and Note come from a rewrite: the replacement command, and what the
// model is told about it, since it sees only the result. A Rewrite always has
// them; an Ask may keep them from a rewrite it outranked (see Merge); an Allow
// or Deny never does.
type Verdict struct {
	Decision Decision
	Reason   string
	Command  string
	Note     string
}

// Allowed is the verdict for "nothing to act on here".
func Allowed() Verdict { return Verdict{Decision: Allow} }

// Rewritten is the verdict for "run command in place of the one sent".
func Rewritten(command, note string) Verdict {
	return Verdict{Decision: Rewrite, Command: command, Note: note}
}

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
// payload and hand the rules an empty Request. That is an allow, which means
// `{"command":"rm -rf /","file_path":123}` would walk past every guard.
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
		HookEventName            string                     `json:"hookEventName"`
		PermissionDecision       string                     `json:"permissionDecision"`
		PermissionDecisionReason string                     `json:"permissionDecisionReason,omitempty"`
		UpdatedInput             map[string]json.RawMessage `json:"updatedInput,omitempty"`
		AdditionalContext        string                     `json:"additionalContext,omitempty"`
	} `json:"hookSpecificOutput"`
}

// antigravityOutput is Antigravity's PreToolUse wire format.
type antigravityOutput struct {
	Decision  string                     `json:"decision"`
	Reason    string                     `json:"reason,omitempty"`
	Overwrite map[string]json.RawMessage `json:"overwrite,omitempty"`
}

// Origin is where a Request's command comes from.
type Origin int

const (
	// Direct is the tool call as sent.
	Direct Origin = iota
	// Nested is a script the tool call hands to a nested shell. That shell's
	// functions, aliases and PATH come from the parent, which this Request
	// cannot see, so a command name in it may not be the command it names.
	Nested
	// NestedLossy is a Nested script whose text had the parent's expansions
	// dropped from it (see shellast.NestedScripts): a path in it may name
	// something other than what it reads as.
	NestedLossy
)

// Request is one decoded PreToolUse payload. Shell is parsed once here rather
// than separately by each rule that needs it.
type Request struct {
	ToolName string
	// FilePath is tool_input.file_path, falling back to tool_input.path for
	// the tools that name the field that way (Grep).
	FilePath string
	Command  string
	Shell    shellast.Shell
	// Cwd is the directory the agent ran the tool in, which is what a
	// relative path in the command is relative to. It is empty when the payload
	// carried none; a rule that resolves paths must still work without it.
	Cwd string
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
	// out reads the filesystem and the rules do no I/O; the zero value is the
	// no-grant state.
	Granted grant.Ops
	// Origin says whether Command is the tool call itself or a script it hands
	// to a nested shell (see Embedded).
	Origin Origin
	// Format records which harness wire format Read decoded, so Encode emits
	// the matching response shape.
	Format Format
	// toolInput is tool_input as sent, field by field. A rewrite must hand
	// back the whole input object, so the fields no rule reads are kept too.
	toolInput map[string]json.RawMessage
}

// NewRequest builds a Request from already-decoded fields. It is the seam the
// rule tests construct payloads through. Cwd and Config are set as fields
// rather than passed here, so this does not grow into a row of interchangeable
// string parameters.
//
// A Request is passed around by pointer: it carries the parsed shell tree and
// the configuration, and copying that into every rule is waste the rules have
// no use for. Nothing mutates it after this returns.
//
// The command is parsed as shell only for Bash. Nothing in the payload
// guarantees the tool is what the matcher said, and a `command` field on a
// non-Bash tool is not a shell command.
func NewRequest(toolName, filePath, path, command string) *Request {
	if filePath == "" {
		filePath = path
	}
	r := &Request{ToolName: toolName, FilePath: filePath, Command: command}
	if toolName == "Bash" {
		r.Shell = shellast.Parse(command)
	}
	return r
}

// Embedded returns one derived Request per script this command hands to a
// nested shell (see shellast.EmbeddedScripts), so a rule can check `bash -c
// 'rm -rf ~'` by running over the inner script as if it had arrived on its own.
// It returns nothing for a non-Bash tool, an unparsed command, or a command
// that starts no nested shell.
//
// Each derived Request carries the inner script as its Command and Shell, and
// keeps the rest of the payload -- tool, cwd, config -- from its parent. Giving
// the inner script its own Shell rather than splicing it into the parent tree is
// what keeps node positions meaningful: the rules that compare offsets, and the
// one that slices the reason out of Command, would both read a spliced subtree
// against the wrong text.
//
// The derived shell is a separate process from the parent's, and the parent's
// variables are not resolved into it. That is the safe direction for a target
// written inside the script, which reads as unresolved and prompts; one the
// parent interpolated into the script text is dropped instead, and the derived
// Request is marked NestedLossy so rules stop trusting its paths. Its
// functions, aliases and PATH come from the parent too, which is what Nested
// tells a rule. Its directory is whatever the
// parent was in when it started it, so the derived Request keeps the cwd only
// when the parent cannot have moved (see shellast.WorkDirs); otherwise it gets
// none, and relative paths in it go unplaced. A rebase's exec scripts never
// keep it: git runs them at the top of the worktree.
func (r *Request) Embedded() []*Request {
	subs, _ := r.EmbeddedWithin()
	return subs
}

// EmbeddedWithin is Embedded with its limit shown: complete is false when the
// command holds more scripts than are read (shellast.MaxNestedScripts), so
// the Requests returned are not all of them.
func (r *Request) EmbeddedWithin() (subs []*Request, complete bool) {
	file, ok := r.Shell.File()
	if !ok {
		return nil, true
	}
	scripts, complete := shellast.ReadNested(file)
	if len(scripts) == 0 {
		return nil, complete
	}
	cwd := r.Cwd
	if dirs, known := shellast.WorkDirs(file, r.Cwd); !known || len(dirs) != 1 {
		cwd = ""
	}
	out := make([]*Request, 0, len(scripts))
	for _, n := range scripts {
		sub := *r
		sub.Cwd = cwd
		if n.OwnDir {
			sub.Cwd = ""
		}
		sub.Origin = Nested
		if n.Lossy {
			sub.Origin = NestedLossy
		}
		sub.Command = n.Script
		sub.Shell = shellast.Parse(n.Script)
		out = append(out, &sub)
	}
	return out, complete
}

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
		req.toolInput = fields
		return req, nil
	}
	fields := toolInputFields(in.ToolInput)
	req := NewRequest(
		CanonicalTool(jsonString(in.ToolName)),
		jsonString(fields["file_path"]),
		jsonString(fields["path"]),
		jsonString(fields["command"]),
	)
	req.Cwd = jsonString(in.Cwd)
	req.SessionID = jsonString(in.SessionID)
	req.toolInput = fields
	return req, nil
}

// Encode renders v as the PreToolUse wire bytes, including the trailing
// newline json.Encoder writes. It does no I/O, so tests can pin the exact
// bytes without running a binary.
//
// A rewrite goes out as an allow, or as an ask when it was outranked by one, so
// the prompt shows the command that will actually run. Its updatedInput is req's
// tool input with the command replaced: Claude Code swaps in the whole object,
// so every other field is carried over as sent. The note goes to the model as
// additionalContext. req may be nil when v carries no rewrite.
func Encode(v Verdict, req *Request) ([]byte, error) {
	if req != nil && req.Format == FormatAntigravity {
		return encodeAntigravity(v)
	}
	var out output
	out.HookSpecificOutput.HookEventName = "PreToolUse"
	switch v.Decision {
	case Allow:
		out.HookSpecificOutput.PermissionDecision = v.Decision.String()
	case Rewrite:
		out.HookSpecificOutput.PermissionDecision = Allow.String()
	default:
		out.HookSpecificOutput.PermissionDecision = v.Decision.String()
		out.HookSpecificOutput.PermissionDecisionReason = v.Reason
	}
	if v.Command != "" && v.Decision != Deny {
		command, err := json.Marshal(v.Command)
		if err != nil {
			return nil, err
		}
		fields := map[string]json.RawMessage{}
		if req != nil {
			maps.Copy(fields, req.toolInput)
		}
		fields["command"] = command
		out.HookSpecificOutput.UpdatedInput = fields
		out.HookSpecificOutput.AdditionalContext = v.Note
	}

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
// Overwrite is a shallow top-level merge in Antigravity, so a rewrite only
// sends the replaced CommandLine key.
func encodeAntigravity(v Verdict) ([]byte, error) {
	var out antigravityOutput
	switch v.Decision {
	case Allow, Rewrite:
		out.Decision = Allow.String()
	case Ask:
		out.Decision = "force_ask"
		out.Reason = v.Reason
	default:
		out.Decision = v.Decision.String()
		out.Reason = v.Reason
	}
	if v.Command != "" && v.Decision != Deny {
		command, err := json.Marshal(v.Command)
		if err != nil {
			return nil, err
		}
		out.Overwrite = map[string]json.RawMessage{"CommandLine": command}
	}

	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Render writes v, reached on req, to stdout as a PreToolUse decision and
// exits: 0 when the decision was written, 2 when it could not be. It never
// returns. req may be nil when v is not a rewrite (see Encode).
func Render(name string, req *Request, v Verdict) {
	raw, err := Encode(v, req)
	if err == nil {
		_, err = os.Stdout.Write(raw)
	}
	if err != nil {
		// A failed write would leave Claude Code with no decision at all, and a
		// guard that says nothing lets the action through unchecked. So this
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
			"allowing it unchecked; retry once stdout works.%s", err, reasonTail(v.Reason))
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
