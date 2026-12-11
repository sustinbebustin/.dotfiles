# Subagent Frontmatter Reference

Every field a subagent's YAML frontmatter accepts. Source: [code.claude.com/docs/en/sub-agents](https://code.claude.com/docs/en/sub-agents).

## Required

### `name`

Unique identifier. Lowercase letters and hyphens only. Identity comes from this field, not the filename; matching the filename (without `.md`) is a convention, not a requirement. Used in `@`-mentions, `tools: Agent(name)` allowlists, and `permissions.deny: Agent(name)` rules.

A name can't start with `-` or contain `:` — the colon is reserved for plugin-scoped identifiers like `my-plugin:reviewer`, and since v2.1.218 Claude Code skips such files and logs an error to the debug log. Files are also skipped silently when there's no `name`, no `description`, the opening `---` isn't the first line, or the YAML doesn't parse. Run `claude plugin validate .claude/agents` (or `~/.claude/agents`) to find unparseable frontmatter (v2.1.233+); it won't flag a file that parses but has no `name`. A project or plugin agent whose frontmatter is over 64 KB doesn't load; `/status` names the file (v2.1.340+).

```yaml
name: code-reviewer
```

### `description`

When Claude should delegate to this subagent. Front-load trigger phrases. To encourage proactive delegation, include phrases like "use proactively" or "use immediately after X".

```yaml
description: Expert code review specialist. Use proactively after writing or modifying code. Reviews for quality, security, maintainability.
```

## Tool And Permission Control

### `tools`

Allowlist of tools. If omitted, the subagent inherits ALL tools from the parent (including MCP tools). If set, only listed tools are available. If no entry resolves to a tool (e.g. all misspelled), Claude Code usually refuses to launch the subagent and names the unresolved entries (v2.1.208+).

Accepts a comma-separated string OR a YAML list:

```yaml
tools: Read, Glob, Grep, Bash
```

```yaml
tools:
  - Read
  - Glob
  - Grep
  - Bash
```

To restrict which subagent types this agent can spawn (only applies when running as main thread via `--agent`), use `Agent(type)`:

```yaml
tools: Agent(worker, researcher), Read, Bash
```

`Agent` without parentheses allows any subagent. Omitting `Agent` entirely blocks all subagent spawning.

### `disallowedTools`

Denylist. Subagent inherits everything except these tools. Applied BEFORE `tools` resolves.

```yaml
disallowedTools: Edit, Write
```

If both `tools` and `disallowedTools` are set: deny is applied first, then `tools` resolves against the remaining pool. A tool listed in both is removed.

An entry with a specifier, such as `Bash(git push *)`, still removes the whole tool. To keep Bash and block specific commands, add the rule to `permissions.deny` in settings instead.

### `permissionMode`

Controls permission prompting. Inherits from parent unless overridden.

| Mode | Behavior |
| --- | --- |
| `default` | Standard permission checking with prompts. `manual` is an alias (v2.1.200+) |
| `acceptEdits` | Auto-accept file edits and common filesystem commands in working dir / `additionalDirectories` |
| `auto` | Background classifier reviews commands and protected-directory writes |
| `dontAsk` | Auto-deny permission prompts (explicitly allowed tools still work) |
| `bypassPermissions` | Skip permission prompts entirely (DANGEROUS - allows writes to `.git`, `.claude`, etc.). Honored only when the parent is already in this mode |
| `plan` | Plan mode (read-only exploration) |

Parent precedence: if parent uses `bypassPermissions`, `acceptEdits`, or `auto`, that takes precedence and CANNOT be overridden by the subagent's frontmatter.

A subagent can't escalate INTO `bypassPermissions` either: when the parent is in `default`, `dontAsk`, or `plan`, a subagent declaring `bypassPermissions` keeps the parent's mode (v2.1.267+). It runs in that mode only when the parent already does. Likewise `permissionMode: auto` keeps the parent's mode when auto mode is unavailable (v2.1.292+).

Plugin subagents IGNORE this field.

### `maxTurns`

Hard cap on agentic turns before the subagent stops.

```yaml
maxTurns: 20
```

When the cap is hit, Claude Code returns the output marked partial (v2.1.246+) and, for subagents that return an agent ID, notes that Claude can message the subagent to continue from where it stopped.

## Model

### `model`

Which AI model the subagent uses. Pick per role with the `model-routing` skill.

| Value | Meaning |
| --- | --- |
| `haiku` | Haiku 5.5. Fastest and cheapest. |
| `sonnet` | Sonnet 5.5. Fast. |
| `opus` | Opus 5.5. Default for most roles. |
| `fable` | Fable model alias; resolves to Fable 5.2 as of v2.1.321 (Fable 5 in Claude apps gateway sessions). |
| `claude-opus-4-8` (full ID) | Pin a specific model. |
| `inherit` | Use the same model as the main conversation. |

Omitting `model` is not the same as `inherit`: it falls through to `CLAUDE_CODE_SUBAGENT_MODEL` before the main conversation's model.

Resolution order when invoking:

1. Per-invocation `model` parameter (when Claude calls Agent tool)
2. The subagent's `model` frontmatter
3. `CLAUDE_CODE_SUBAGENT_MODEL` env var (setting it to `inherit` is the same as leaving it unset, v2.1.196+)
4. Main conversation's model

Before v2.1.251 the env var came first and overrode the other two. Set `CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1` (v2.1.257+) to make it override them again, across subagents, teammates, and workflow agents — see [model-and-effort.md](model-and-effort.md).

### `effort`

Effort level when this subagent is active. Overrides the session effort. Available levels depend on the model.

```yaml
effort: xhigh
```

Options: `low`, `medium`, `high`, `xhigh`, `max`.

## Skills And MCP

### `skills`

Skills to fully preload into the subagent's context at startup. Subagents do NOT inherit skills from the parent conversation.

```yaml
skills:
  - api-conventions
  - error-handling-patterns
```

At most 32 distinct skills are preloaded (v2.1.295+). You CANNOT preload a skill that sets `disable-model-invocation: true` — which since v2.1.215 includes the bundled `/verify` and `/code-review`. Missing or disabled skills are skipped with a debug-log warning.

### `mcpServers`

MCP servers available to this subagent. Each entry is a string (referencing an already-configured server) OR an inline definition.

```yaml
mcpServers:
  - playwright:
      type: stdio
      command: pnpm
      args: ["dlx", "@playwright/mcp@latest"]
  - github
```

Inline defs use the same schema as `.mcp.json`. They connect when the subagent starts and disconnect when it finishes. Use this to keep an MCP server out of the main conversation entirely.

Plugin subagents IGNORE this field.

## Lifecycle And State

### `hooks`

Hooks scoped to this subagent's lifecycle. All [hook events](https://code.claude.com/docs/en/hooks#hook-events) are supported.

```yaml
hooks:
  PreToolUse:
    - matcher: "Bash"
      hooks:
        - type: command
          command: "./scripts/validate-readonly-query.sh"
```

`Stop` hooks are auto-converted to `SubagentStop` at runtime. Plugin subagents IGNORE this field.

### `memory`

Persistent memory directory that survives across conversations.

| Scope | Location |
| --- | --- |
| `user` | `~/.claude/agent-memory/<name>/` |
| `project` | `.claude/agent-memory/<name>/` |
| `local` | `.claude/agent-memory-local/<name>/` |

When set, Read/Write/Edit are auto-enabled and `MEMORY.md` (first 200 lines or 25KB, whichever first) is injected into the subagent's system prompt.

```yaml
memory: project
```

### `autoCompactWindow`

Token window at which this subagent auto-compacts, 100000 to 1000000. Also accepted in `--agents` JSON. Requires v2.1.296+. Since v2.1.312 it can lower `CLAUDE_CODE_AUTO_COMPACT_WINDOW` but never raise it.

```yaml
autoCompactWindow: 200000
```

### `omitClaudeMd`

`true` to launch without the user, project, and local `CLAUDE.md` files. Managed policy files still load, except for managed subagents. Use for subagents that take everything they need from the delegation prompt. Ignored when the agent runs as the main session via `--agent` or the `agent` setting. Requires v2.1.271+.

```yaml
omitClaudeMd: true
```

### `background`

`true` to always run as a background task, even when Claude needs the result right away. Where [fork mode](advanced-patterns.md) is on — the default since v2.1.232 interactively and v2.1.302 in `-p`, the Agent SDK, the desktop app, and VS Code — Claude Code already backgrounds every subagent Claude spawns, so the field only matters where fork mode is off (`CLAUDE_CODE_FORK_SUBAGENT=0`). Claude Code refuses to spawn an agent-team teammate's subagent whose definition sets `background: true`.

```yaml
background: true
```

A background subagent's permission prompts surface in your main session and name the asking subagent (v2.1.186+): approve to continue, or Esc to deny that one call without stopping the subagent. Background runs also lose most non-core built-in tools — see [tools-and-permissions.md](tools-and-permissions.md).

Inspect, attach to, rename, or stop background subagents from the **Agent View** dashboard: run `claude agents` (v2.1.139). Press `Ctrl+T` to pin a session so it survives idle/restart and is shed last under memory pressure (v2.1.147). `claude agents --json` lists live sessions for scripting.

A backgrounded agent now preserves the `permissionMode`, `model`, and `effort` it had when sent to the background, including across the daemon retire→wake cycle (v2.1.141/v2.1.143). You no longer need to re-set those after `/bg` or `←←`.

### `isolation`

`worktree` to run in a temporary git worktree (isolated copy of the repo), branched by default from the repo's default branch rather than the parent session's `HEAD`. Auto-cleaned if the subagent makes no changes.

```yaml
isolation: worktree
```

## UI And Entry

### `color`

Display color in the task list and transcript. Accepts `red`, `blue`, `green`, `yellow`, `purple`, `orange`, `pink`, or `cyan`.

```yaml
color: blue
```

### `initialPrompt`

Auto-submitted as the first user turn when this agent runs as the MAIN session (via `--agent` or the `agent` setting). Commands and skills are processed; prepended to any user-provided prompt.

```yaml
initialPrompt: "Analyze the project structure and report key entry points."
```

### `experimental`

Map of experimental options. Only `cacheTtl` is defined: set it to `5m` or `1h` to choose the [prompt cache lifetime](https://code.claude.com/docs/en/prompt-caching) for this subagent's requests. Any other value is ignored, `1h` is ignored while the subscription is on usage credits, and the field is read only from subagent files (not `--agents` JSON). Requires v2.1.248+.

```yaml
experimental:
  cacheTtl: 1h
```

Write `cacheTtl` inside the map, not at the top level.

## Field Compatibility

Unrecognized fields (typically misspellings; names are camelCase and exact) are silently ignored. `claude --debug` logs `does not recognize or apply` for them (v2.1.296+).

Plugin subagents silently IGNORE: `hooks`, `mcpServers`, `permissionMode`. If you need them, copy the file into `.claude/agents/` or `~/.claude/agents/`.

`Agent(type)` syntax in `tools` only restricts *which types* can be spawned when the agent runs as the main thread via `--agent`. In a subagent definition, listing `Agent` enables nested spawning but the type list inside the parentheses is ignored; omit `Agent` or add it to `disallowedTools` to block a subagent from spawning others. Nesting is capped at three layers by default (`CLAUDE_CODE_MAX_SUBAGENT_SPAWN_DEPTH`).
