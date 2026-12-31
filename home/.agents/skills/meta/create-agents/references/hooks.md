# Hooks In Subagents

Two ways to wire hooks for a subagent: in the subagent's frontmatter, or in `settings.json` for the main session.

## Frontmatter Hooks (Subagent-Scoped)

Defined in the subagent's markdown file. Run only while THAT specific subagent is active. Cleaned up when it finishes.

All [hook events](https://code.claude.com/docs/en/hooks#hook-events) are supported. Common ones for subagents:

| Event | Matcher input | When it fires |
| --- | --- | --- |
| `PreToolUse` | Tool name | Before the subagent uses a tool |
| `PostToolUse` | Tool name | After the subagent uses a tool |
| `Stop` | (none) | When the subagent finishes (auto-converted to `SubagentStop`) |

```yaml
---
name: code-reviewer
description: Review code changes with automatic linting
hooks:
  PreToolUse:
    - matcher: "Bash"
      hooks:
        - type: command
          command: "./scripts/validate-command.sh"
  PostToolUse:
    - matcher: "Edit|Write"
      hooks:
        - type: command
          command: "./scripts/run-linter.sh"
---
```

When the agent runs as the MAIN SESSION (via `--agent` or the `agent` setting), frontmatter hooks fire ALONGSIDE hooks in `settings.json`.

When it runs as a SUBAGENT, `Stop` hooks in frontmatter are auto-converted to `SubagentStop` events.

Not every event takes every hook type: `Setup` accepts only `command`, `SessionStart` only `command` and `mcp_tool`, and `SubagentStart` no `prompt` or `agent` hooks.

Plugin subagents IGNORE the `hooks` field.

## Hook Config Forms

Each hook entry uses one of two forms:

**Shell form** (no `args`) — `command` runs through the shell, which expands variables and interprets pipes and redirects.

```yaml
- type: command
  command: "./scripts/validate.sh --strict"
```

**Exec form** (`args` set, v2.1.139) — `command` is the executable, spawned without a shell; each `args` element is one argument, so paths with spaces need no quoting.

```yaml
- type: command
  command: "${CLAUDE_PROJECT_DIR}/scripts/validate.sh"
  args: ["--strict"]
```

Prefer the exec form for any hook that references a path placeholder. Use the shell form when you want shell features. Either way the event data arrives as JSON on stdin.

## Project-Level Hooks (Main Session)

Configure in `settings.json` to react to subagent lifecycle events from the parent's perspective.

| Event | Matcher input | When it fires |
| --- | --- | --- |
| `SubagentStart` | Agent type name | When a subagent begins execution |
| `SubagentStop` | Agent type name | When a subagent completes |

Both events support matchers to target specific agent types by name.

```json
{
  "hooks": {
    "SubagentStart": [
      {
        "matcher": "db-agent",
        "hooks": [
          { "type": "command", "command": "./scripts/setup-db-connection.sh" }
        ]
      }
    ],
    "SubagentStop": [
      {
        "hooks": [
          { "type": "command", "command": "./scripts/cleanup-db-connection.sh" }
        ]
      }
    ]
  }
}
```

## Conditional Validation Pattern

`PreToolUse` is the right hook for "allow some uses of a tool but not others". Common case: read-only DB access.

```yaml
---
name: db-reader
description: Execute read-only database queries
tools: Bash
hooks:
  PreToolUse:
    - matcher: "Bash"
      hooks:
        - type: command
          command: "./scripts/validate-readonly-query.sh"
---
```

The validation script reads JSON from stdin and exits with code 2 to block:

```bash
#!/bin/bash
INPUT=$(cat)
COMMAND=$(echo "$INPUT" | jq -r '.tool_input.command // empty')

# Block SQL write operations (case-insensitive)
if echo "$COMMAND" | grep -iE '\b(INSERT|UPDATE|DELETE|DROP|CREATE|ALTER|TRUNCATE)\b' > /dev/null; then
  echo "Blocked: Only SELECT queries are allowed" >&2
  exit 2
fi

exit 0
```

Make the script executable on macOS/Linux:

```bash
chmod +x ./scripts/validate-readonly-query.sh
```

On Windows, write the validation script in PowerShell and add `shell: powershell` to the hook entry.

## Hook Output

### Exit codes

- Exit 0 -> allow
- Exit 2 -> BLOCK and feed stderr back to Claude
- Other non-zero exits -> log error but allow, unless the hook sets `onFailure: "block"` (v2.1.295+)

`PreToolUse` and `PostToolUse` both receive JSON via stdin. The full schema is at [hooks.md](https://code.claude.com/docs/en/hooks#pretooluse-input).

### Hook stdin payload additions

- `effort.level` — current effort (`low` | `medium` | `high` | `xhigh` | `max`). Also surfaced as `$CLAUDE_EFFORT` in the env so a script can branch on it without parsing JSON.
- `Stop` / `SubagentStop` inputs now include `background_tasks` and `session_crons` (v2.1.145). Inspect these before deciding the agent is "done" — a stop hook that intends to clean up should usually defer when background work is still pending.

### JSON output channels (advanced)

Instead of just exit code + stderr, a hook can print a JSON object to stdout with `hookSpecificOutput` to control more behavior:

- `updatedToolOutput` — `PostToolUse` only. Replaces what Claude sees as the tool's result. Originally MCP-only; now works for any tool (Week 18). Useful for redacting secrets or post-processing output before it reaches the model.

Prompt hooks also take a `continueOnBlock: true` config field (not JSON output): on `PreToolUse` and `PostToolUse` it feeds an `ok: false` reason back to Claude and continues instead of ending the turn.

### Notifications without a terminal

Hooks no longer have terminal access (v2.1.139) — writing to stdout/stderr will not paint the UI and can't prompt the user. To emit a desktop notification, window title change, or bell, return a `terminalSequence` field in the hook's JSON output (v2.1.141). The harness applies the sequence on the hook's behalf.

### Stop-hook block cap

A `Stop` / `SubagentStop` hook that repeatedly exits 2 to keep the turn alive is capped at **8 consecutive blocks** (v2.1.143). After that the turn ends with a warning. Raise the cap with `CLAUDE_CODE_STOP_HOOK_BLOCK_CAP=<n>` if you have a legitimate reason to block more times — usually you should rethink the hook.

## When Hooks Beat System-Prompt Instructions

A line like "never delete files" in the subagent body is a request - the model can ignore it. A `PreToolUse` hook that exits 2 on `rm` is enforcement. Use hooks for:

- Hard guardrails (no writes to `.env`, no SQL writes, no network calls to certain hosts)
- Mandatory side effects (run linter after every Edit)
- Audit logging
