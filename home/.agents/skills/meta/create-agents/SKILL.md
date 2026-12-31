---
name: create-agents
description: Designing, authoring, and auditing Claude Code subagents — frontmatter, tool scoping, model choice, and memory. Use when creating, editing, or auditing an agent file in `.claude/agents/`.
metadata:
  author: sustinbebustin
  last_reviewed_version: 2.1.358
---

# Creating Subagents

First, call the Skill tool for "writing-for-agents". A subagent body is a document an agent consumes, so those rules govern how it is written; this skill covers the subagent-specific mechanics on top.

Author Claude Code subagents that delegate well, stay focused, and keep the main conversation clean. Subagents are specialized AI assistants that run in their own context window with a custom system prompt, scoped tool access, and independent permissions. They follow the spec at [code.claude.com/docs/en/sub-agents](https://code.claude.com/docs/en/sub-agents).

## When To Use A Subagent

| Pick subagent when | Pick something else when |
| --- | --- |
| Task produces verbose output you don't need in main context | Task needs frequent back-and-forth or iterative refinement |
| You want to enforce specific tool restrictions or permissions | Multiple phases share significant context (plan -> impl -> test) |
| Work is self-contained and only the summary matters | You're making a quick, targeted change in current context |
| You keep spawning the same kind of worker with the same instructions | Logic is reusable knowledge or workflow -> use a [skill](https://code.claude.com/docs/en/skills) |
| You want context isolation for parallel research | Workers need to message each other -> use [agent teams](https://code.claude.com/docs/en/agent-teams) |
|  | You want a guarantee that fires on a lifecycle event -> use a [hook](https://code.claude.com/docs/en/hooks) |

See [subagents-vs-alternatives.md](references/subagents-vs-alternatives.md) for a full decision matrix.

## Anatomy

Subagents are Markdown files with YAML frontmatter. The frontmatter is the configuration; the body is the system prompt.

```markdown
---
name: code-reviewer
description: Expert reviewer. Use proactively after code changes.
tools: Read, Glob, Grep, Bash
model: opus
---

You are a senior code reviewer. When invoked:
1. Run git diff to see recent changes
2. Focus on modified files
3. Provide feedback organized by severity
```

Subagents receive only this system prompt plus basic environment info (working directory). They inherit `CLAUDE.md` (or `AGENTS.md` when it loads as project instructions, v2.1.277+; skipped with `omitClaudeMd: true`) and git status from the parent, but not the parent's conversation history, its invoked skills, or the default Claude Code system prompt. List skills explicitly with the `skills:` field if you need them.

## Scope And Discovery

Higher-priority locations override lower ones when names collide. Every scope is scanned recursively, and identity comes from the `name` field alone, so keep names unique across the tree.

| Location | Scope | Priority |
| --- | --- | --- |
| Managed settings `.claude/agents/` | Org-wide | 1 (highest) |
| `--agents` CLI flag (JSON) | Current session | 2 |
| `<project>/.claude/agents/` | Current project | 3 |
| `~/.claude/agents/` | All your projects | 4 |
| `<plugin>/agents/` | Where plugin is enabled | 5 (lowest) |

Project subagents (`.claude/agents/`) live with the code and ride version control. User subagents (`~/.claude/agents/`) follow you across every project. See [scopes-and-discovery.md](references/scopes-and-discovery.md) for the `--agents` JSON form and plugin notes.

Claude Code watches `.claude/agents/` and `~/.claude/agents/`, so adding or editing a file takes effect within a few seconds — no restart. Two exceptions: `.claude/agents/` inside an `--add-dir` directory isn't watched, and sessions launched with `--disable-slash-commands` don't watch at all. As of v2.1.198 `/agents` no longer opens a creation wizard; write the file or ask Claude to.

## Frontmatter Reference

Only `name` and `description` are required. Full details in [frontmatter.md](references/frontmatter.md).

| Field | Purpose |
| --- | --- |
| `name` | Unique identifier, at most 256 characters; lowercase letters, digits, and hyphens by convention. Can't start with `-` or contain `:` (reserved for plugin scoping) — such files are skipped with a debug-log error. |
| `description` | When Claude should delegate to this subagent. Front-load trigger phrases. |
| `tools` | Allowlist of tools. If omitted, inherits all tools from parent. If no entry resolves to a tool, the subagent usually fails to launch. |
| `disallowedTools` | Denylist. Applied before `tools` resolves. A specifier entry like `Bash(git push *)` still removes the whole tool. |
| `model` | `sonnet`, `opus`, `haiku`, `fable`, a full model ID, or `inherit`. If omitted, resolves via `CLAUDE_CODE_SUBAGENT_MODEL`, then the main conversation's model. |
| `permissionMode` | `default` (alias `manual`), `acceptEdits`, `auto`, `dontAsk`, `bypassPermissions`, or `plan`. `bypassPermissions` applies only when the parent is already in it. |
| `maxTurns` | Hard cap on agentic turns before the subagent stops. Output is returned marked partial and can be resumed (v2.1.246+). |
| `autoCompactWindow` | Auto-compact window in tokens, 100000 to 1000000. Requires v2.1.296+. Can lower `CLAUDE_CODE_AUTO_COMPACT_WINDOW`, never raise it (v2.1.312+). |
| `skills` | Skills to fully preload into the subagent's context at startup (up to 32, v2.1.295+). |
| `mcpServers` | MCP servers scoped to this subagent. Inline definitions or names. |
| `hooks` | Lifecycle hooks scoped to this subagent's runtime. |
| `memory` | `user`, `project`, or `local`. Enables cross-session persistent memory. |
| `background` | `true` to stay in background even when Claude asks to wait. Redundant in interactive, VS Code, and desktop sessions with fork mode on (the default), where Claude can't wait anyway. |
| `omitClaudeMd` | `true` to launch without user, project, and local `CLAUDE.md` (managed policy files still load). Ignored when run as the main session via `--agent`. Requires v2.1.271+. |
| `effort` | `low`, `medium`, `high`, `xhigh`, `max`. Available levels depend on the model. |
| `isolation` | `worktree` to run in a temporary git worktree. |
| `color` | UI color: red, blue, green, yellow, purple, orange, pink, cyan. |
| `initialPrompt` | Auto-submitted first user turn when this agent runs as the main session via `--agent`. |
| `experimental` | Map of experimental options. Its `cacheTtl` key (`5m` or `1h`) picks the prompt-cache lifetime for this subagent's requests. Read only from subagent files. Requires v2.1.248+. |

Plugin subagents ignore `hooks`, `mcpServers`, `permissionMode`, and `initialPrompt`. Copy the file into `.claude/agents/` if you need those.

## Tool And Permission Control

Pick exactly one of these strategies, not both at once unless intentional:

- **Allowlist** with `tools: Read, Grep, Glob, Bash` -> subagent only sees these.
- **Denylist** with `disallowedTools: Edit, Write` -> subagent inherits everything else from parent.
- Both fields set: `disallowedTools` applies first, then `tools` resolves against the remainder.

Fork mode is on by default in interactive sessions (v2.1.232+) and, since v2.1.302, in `-p`, the Agent SDK, the desktop app, and VS Code; `CLAUDE_CODE_FORK_SUBAGENT=0` turns it off. Subagents start in the background by default. Claude can wait for one in `-p` and the Agent SDK, or elsewhere with fork mode off. A background subagent keeps every MCP tool but only a narrow set of built-ins: `Read`, `Grep`, `Glob`, `LSP`, `Bash`, `PowerShell`, `Edit`, `Write`, `NotebookEdit`, `WebFetch`, `WebSearch`, `TodoWrite`, `Skill`, `ToolSearch`, `EnterWorktree`, `ExitWorktree`, `Monitor`, `TaskStop`, `SendMessage`, `Artifact`, `ListPlugins`, `ListSkills`, `SearchPlugins`, `SearchSkills`, `REPL` (plus `SubagentHandback` where it reports through that). Anything else is dropped silently, whether inherited or named in `tools`, so the same definition can resolve to different tools in foreground and background. Forks are exempt.

`permissionMode` works like CLI `--permission-mode`. Parent modes `bypassPermissions`, `acceptEdits`, and `auto` always take precedence over the subagent's setting, and a subagent can't escalate into `bypassPermissions` from a parent in `default` or `dontAsk` — that value is dropped for the parent's mode (v2.1.267+). A parent in `plan` mode keeps the subagent in plan mode whatever it sets. See [tools-and-permissions.md](references/tools-and-permissions.md) for `Agent(type)` spawn restrictions and `permissions.deny` rules.

## Built-In Subagents

Claude Code already ships with several. Don't recreate these:

| Built-in | Model | Use for |
| --- | --- | --- |
| `Explore` | Inherits (capped at Opus on the Claude API) | Read-only codebase search and analysis |
| `Plan` | Inherits | Read-only research during plan mode |
| `general-purpose` | Inherits | Multi-step tasks needing both exploration and modification |
| `claude` | Inherits | Catch-all with every subagent-available tool, for tasks no specialized agent fits |
| `statusline-setup` | Sonnet | Triggered by `/statusline` |
| `claude-code-guide` | Haiku | Triggered by questions about Claude Code features |
| `web-fetch` | Haiku | Reads web pages for Claude, in claude.ai sign-in sessions |

Reach for a custom subagent when these don't fit. See [built-in-subagents.md](references/built-in-subagents.md).

## Quick Start

For most cases, copy [`templates/basic-subagent.md`](templates/basic-subagent.md) and fill in:

1. `name` (lowercase + hyphens, matches filename)
2. `description` (front-load trigger phrases; add "use proactively" if you want eager delegation)
3. `tools` or `disallowedTools` (least privilege)
4. `model` and `effort`, picked per role with the `model-routing` skill
5. System prompt body: role, when invoked, output format, written for the model you picked (`model-routing` has a prompting reference per model)

Then drop the file in `<project>/.claude/agents/<name>.md` (project) or `~/.claude/agents/<name>.md` (personal). The watcher picks it up within seconds; restart if Claude can't find it.

## Templates

| Template | Purpose |
| --- | --- |
| [basic-subagent.md](templates/basic-subagent.md) | Minimal frontmatter, custom system prompt |
| [read-only-reviewer.md](templates/read-only-reviewer.md) | Code reviewer with locked-down tools |
| [researcher.md](templates/researcher.md) | Read-only explorer with persistent memory |
| [implementer.md](templates/implementer.md) | Edit-capable specialist in a worktree |
| [domain-expert.md](templates/domain-expert.md) | Memory + preloaded skills for a domain |

## Workflows

| Workflow | Purpose |
| --- | --- |
| [create-new-subagent.md](workflows/create-new-subagent.md) | Author a new subagent end to end |
| [audit-existing-subagent.md](workflows/audit-existing-subagent.md) | Review an existing file against best practices |
| [debug-subagent.md](workflows/debug-subagent.md) | Diagnose missed delegations, runaway tools, stale memory |

## Anti-Patterns To Avoid

- **Mis-sized model or effort** -> Haiku for search and extraction workers, Opus at medium for judgement work, never Sonnet at xhigh or max (Opus at medium scores higher for the same money or less). Per-role table in the `model-routing` skill.
- **Using `bypassPermissions` to silence prompts** -> writes to `.git`, `.claude`, `.vscode` skip approval. Use `acceptEdits` or pre-approve in `permissions.allow` instead.
- **Putting reusable workflow content in a subagent** when it should be a [skill](https://code.claude.com/docs/en/skills) Claude can load in the main convo.
- **Unbounded nested spawning** -> a subagent *can* spawn its own subagents, capped at three layers below the main conversation by default (`CLAUDE_CODE_MAX_SUBAGENT_SPAWN_DEPTH` changes it; `1` turns nesting off). To stop a subagent from spawning others, omit `Agent` from its `tools` or add it to `disallowedTools`. For workers that must message each other, use [agent teams](https://code.claude.com/docs/en/agent-teams).
- **Overusing `context: fork` skills** for reference-only content -> the fork gets no task and returns nothing.
- **Editing memory's `MEMORY.md` by hand mid-session** -> the subagent owns curation. Read [memory.md](references/memory.md) for proper usage.

## Audit Checklist

- [ ] Valid YAML frontmatter, `name` matches filename
- [ ] Description says what it does and when to delegate, front-loading trigger phrases
- [ ] Tools restricted to the minimum needed, read-only work included (allowlist or denylist)
- [ ] `model` and `effort` match the role in the `model-routing` skill
- [ ] `permissionMode` set if subagent runs autonomously
- [ ] System prompt specifies role + when invoked + output format, and follows `model-routing`'s prompting reference for its model
- [ ] No reliance on parent conversation history
- [ ] `skills:` lists every skill the subagent needs (parent skills don't carry over)
- [ ] `memory:` set with right scope if cross-session learning is needed
- [ ] Plugin subagents avoid `hooks`/`mcpServers`/`permissionMode`/`initialPrompt` (silently ignored)
- [ ] Nested spawning is intentional — `Agent` is in `tools` only if the subagent should spawn its own subagents (depth capped at 3 by default)
- [ ] Subagent is committed to version control (if project-scoped and shared)

## Reference Files

Detailed guidance lives in `references/`:

- [frontmatter.md](references/frontmatter.md) - every frontmatter field, what it accepts, when it applies
- [scopes-and-discovery.md](references/scopes-and-discovery.md) - locations, priority, `--agents` JSON, managed settings
- [tools-and-permissions.md](references/tools-and-permissions.md) - tool allowlists/denylists, `Agent(type)` spawn control, permission modes
- [model-and-effort.md](references/model-and-effort.md) - model selection, effort levels, env overrides
- [memory.md](references/memory.md) - persistent memory scopes, MEMORY.md, curation tips
- [mcp-servers.md](references/mcp-servers.md) - inline definitions vs references, plugin restrictions
- [skills-preload.md](references/skills-preload.md) - `skills:` field, inverse with `context: fork`, what doesn't inherit
- [hooks.md](references/hooks.md) - frontmatter hooks vs `settings.json` lifecycle hooks
- [invocation.md](references/invocation.md) - natural language, `@`-mention, `--agent`, `agent` setting
- [built-in-subagents.md](references/built-in-subagents.md) - Explore, Plan, general-purpose, helpers
- [advanced-patterns.md](references/advanced-patterns.md) - chaining, parallel, fork mode, resumption, background, worktrees
- [subagents-vs-alternatives.md](references/subagents-vs-alternatives.md) - subagents vs skills vs agent teams vs hooks
- [best-practices.md](references/best-practices.md) - anti-patterns, audit checklist, output-format tips

## Sources

- [Create custom subagents - Official Docs](https://code.claude.com/docs/en/sub-agents)
- [Extend Claude with skills](https://code.claude.com/docs/en/skills)
- [Orchestrate teams of Claude Code sessions](https://code.claude.com/docs/en/agent-teams)
- [Extend Claude Code: features overview](https://code.claude.com/docs/en/features-overview)
- [Explore the .claude directory](https://code.claude.com/docs/en/claude-directory)
