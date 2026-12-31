---
name: create-skills
description: Author and improve Claude Code skills and slash commands — structure, frontmatter, invocation, and best practices. Use when creating, editing, or auditing a SKILL.md or command file.
metadata:
  author: sustinbebustin
  last_reviewed_version: 2.1.358
---

# Creating Skills & Commands

First, call the Skill tool for "writing-for-agents". It governs how the skill body is written, including description wording and progressive disclosure; this skill covers the structure, frontmatter, and invocation mechanics around it.

## Commands and Skills Are the Same Thing

Custom slash commands have been merged into skills. A file at `.claude/commands/review.md` and a skill at `.claude/skills/review/SKILL.md` both create `/review` and work the same way; if both exist, the skill takes precedence. A command file suits a single-file workflow; a skill directory adds supporting files (references, scripts, templates). Both use the same frontmatter and a markdown body with standard headings.

## Frontmatter Reference

All fields are optional. Only `description` is recommended.

Frontmatter is read only when the opening `---` is the file's first line; otherwise the whole file, markers included, is treated as content. Boolean fields accept `yes`/`no`/`on`/`off`/`1`/`0` in any case as well as `true`/`false` (v2.1.218+). A project or plugin skill, command, or agent whose frontmatter exceeds 64 KB doesn't load; `/status` names the file (v2.1.340+).

| Field | Required | Description |
|-------|----------|-------------|
| `name` | No | Command name in the `/` menu. Lowercase letters, numbers, hyphens (max 64 chars). Defaults to directory name, which still invokes the skill. |
| `description` | Recommended | What it does AND when to use it. Claude uses this for auto-discovery. Front-load the key use case: combined `description` + `when_to_use` is truncated at 1,536 chars in the skill listing. |
| `when_to_use` | No | Extra trigger context (phrases, example requests). Appended to `description`; counts toward the 1,536-char cap. |
| `argument-hint` | No | Hint shown during autocomplete. Example: `[issue-number]` |
| `arguments` | No | Named positional arguments for `$name` substitution. Names map to positions in order — `arguments: [issue, branch]` makes `$issue` the first arg and `$branch` the second. Space-separated string or YAML list. Only the first 64 names, each up to 64 chars, are used (v2.1.301+). |
| `disable-model-invocation` | No | Set `true` to prevent Claude auto-loading. Use for manual workflows like `/deploy`, `/commit`. Also blocks preloading into subagents via their `skills:` field (a subagent preloads at most 32 skills, v2.1.295+), and (v2.1.196+) blocks a scheduled task from firing with the skill as its prompt. Default: `false`. |
| `user-invocable` | No | Set `false` to hide from `/` menu; typing `/name` doesn't run it. Use for background knowledge. Default: `true`. |
| `allowed-tools` | No | Tools Claude can use without per-use approval while the skill is active. Space/comma-separated string or YAML list. Does *not* restrict other tools — add deny rules in `/permissions` for that. Example: `Read, Bash(git *)`. Ignored in project and personal skills when managed settings set `allowManagedPermissionRulesOnly` (v2.1.282+); `/status` lists the skills affected. |
| `disallowed-tools` | No | Tools whose calls are denied while the skill is active. Use for autonomous skills that should never call a tool (e.g. `AskUserQuestion` in a background loop). Without `context: fork`, the restriction lasts for the rest of the turn. Space/comma-separated string or YAML list. |
| `model` | No | Model for the turn when you run the skill with `/name`; when Claude runs it, the session keeps its model. Accepts an alias (`haiku`, `sonnet`, `opus`, `fable`), a full model ID (e.g. `claude-opus-5-6`), or `inherit`. The session model resumes on the next prompt. A value your org's `availableModels` allowlist excludes is ignored, as is a model auto mode doesn't support while in auto mode. On Bedrock, Google Cloud's Agent Platform, and Foundry, `opus`/`sonnet`/`haiku` use the session's version of that family (v2.1.354+). With `context: fork` the value sets the forked subagent's model instead. Without `context: fork` a model switch misses the session's prompt cache, so prefer a fork when a skill needs a different model. Pick per role with the `model-routing` skill. |
| `effort` | No | Effort level for the rest of the turn. Options: `low`, `medium`, `high`, `xhigh`, `max`; available levels depend on the model. Overrides session effort but not `CLAUDE_CODE_EFFORT_LEVEL`. With `context: fork`, sets the forked subagent's effort. Pick with the `model-routing` skill. |
| `context` | No | Set `fork` to run in isolated subagent context. |
| `agent` | No | Subagent type when `context: fork`. Options: `Explore`, `Plan`, `general-purpose`, or custom agent name. Defaults to `general-purpose`. |
| `background` | No | Only with `context: fork`. Default `true` — the fork runs in the background and its result arrives later. Set `false` to block the invoking turn (and keep the full tool set). Requires v2.1.218+. |
| `hooks` | No | Hooks registered when the skill is invoked; they keep running for the rest of the session (see the `once` option in the hooks docs). |
| `paths` | No | Glob patterns scoping auto-activation. When set, Claude loads the skill automatically only when working with matching files. Comma-separated string or YAML list. Patterns are relative to the primary working directory (the current directory for subagents and outside a Git repo); files outside it don't match. |
| `shell` | No | `bash` or `powershell` for shell-injection blocks. Defaults to `bash`, or `powershell` on Windows without Git Bash. `powershell` needs the PowerShell tool enabled — on by default on Windows without Git Bash; elsewhere set `CLAUDE_CODE_USE_POWERSHELL_TOOL=1`. |
| `metadata` | No | Free-form YAML map for your own tooling (e.g. `last_reviewed`). Claude Code never acts on it; a non-map value is dropped. Don't reuse frontmatter field names as keys. |
| `license` | No | Agent Skills spec field. Accepted but not acted on. |
| `compatibility` | No | Agent Skills spec field for environment requirements (string, max 500 chars). Accepted but not acted on. |

Files in `.claude/commands/` accept the same frontmatter except `name` and `paths`, which are ignored there.

### Portability Outside Claude Code

Claude Code skills at any level, plugins included, may use every field above. claude.ai uploads, the Skills API, and `package_skill.py` accept only the six [Agent Skills](https://agentskills.io) spec fields — `name`, `description`, `license`, `compatibility`, `metadata`, `allowed-tools` — and reject anything else with a hard error rather than ignoring it. Body features like dynamic context injection are Claude Code-only. Enabling a personal skill for Cowork or cloud sessions uploads it to claude.ai, so the same restriction applies.

### Invocation Control

| Frontmatter | User can invoke | Claude can invoke | When loaded |
|-------------|----------------|-------------------|-------------|
| (default) | Yes | Yes | Description always in context, full content loads when invoked |
| `disable-model-invocation: true` | Yes | No | Description not in context, loads only when user invokes |
| `user-invocable: false` | No | Yes | Description always in context, loads when relevant |

**Use `disable-model-invocation: true`** for workflows with side effects: `/deploy`, `/commit`, `/triage-prs`, `/send-slack-message`. You don't want Claude deciding to deploy because your code looks ready.

With `disable-model-invocation: true`, writing `/name` mid-message (a separate word, no punctuation attached) doesn't run the skill but permits Claude to run it for that message. Leave off the slash to mention a skill without permitting a run.

**Use `user-invocable: false`** for background knowledge that isn't a meaningful user action: coding conventions, domain context, legacy system docs.

## Dynamic Features

### Arguments

Use `$ARGUMENTS` placeholder for user input. If no placeholder receives an argument, arguments are appended automatically.

```yaml
---
name: fix-issue
description: Fix a GitHub issue
disable-model-invocation: true
---

Fix GitHub issue $ARGUMENTS following our coding standards.
```

Skills stack at the start of a message: `/write-tests /fix-issue 123` loads both and passes `123` to each (v2.1.199+). Expansion covers the first skill plus five more and stops at the first token that isn't an inline user-invocable skill — a forked skill such as `/code-review`, or one whose args may start with a slash such as `/loop`, ends the run and becomes argument text.

Access individual args: `$ARGUMENTS[N]` or the shorthand `$` followed by the index, counting from zero. The shorthand is replaced anywhere in the body, including code blocks and `!` blocks, whenever that argument exists: awk's record and field variables, or a shell function's positional parameters, silently become argument text. In body scripts, match lines with a bare regex (`p=/^### X$/`) instead of comparing the record, brace positional parameters (`${1}`), or move the script into `scripts/`. The shorthand takes one digit (use `$ARGUMENTS[10]` for later ones), and a `$N` right after one or two capitals, as in `ID$1`, stays literal (v2.1.347+). To keep a literal `$` before a digit (a price, say), put one backslash in front of it. Indexed args use shell-style quoting — wrap multi-word values in quotes. With the `arguments` frontmatter set, use named placeholders (`$issue`, `$branch`) instead of indexes.

**Other substitutions:**

| Variable | Description |
|----------|-------------|
| `${CLAUDE_SESSION_ID}` | Current session ID. Useful for logging or session-specific files. |
| `${CLAUDE_EFFORT}` | Current effort level: `low`, `medium`, `high`, `xhigh`, or `max`. Adapt instructions to the active effort setting. |
| `${CLAUDE_SKILL_DIR}` | Absolute path to the skill's directory. Use inside shell-injection blocks to reference bundled scripts regardless of cwd. For plugin skills, this is the skill's subdirectory inside the plugin. Also substituted inside `allowed-tools` Bash rules, so `allowed-tools: Bash(${CLAUDE_SKILL_DIR}/scripts/run.sh *)` matches the command the body tells Claude to run and skips the prompt. |
| `${CLAUDE_PROJECT_DIR}` | Project root, the same path hooks and MCP servers receive. Substituted in both the body and `allowed-tools`. Requires v2.1.196+. |
| `${CLAUDE_PLUGIN_ROOT}` | Plugin install directory. Plugin skills only. Use for resources shared between a plugin's skills. |
| `${CLAUDE_PLUGIN_DATA}` | Plugin's persistent data directory, which survives updates. Plugin skills only. |

### Dynamic Context Injection

Skill files can run shell commands at load time by prefixing a backtick-wrapped command with an exclamation mark (no space between them). The command output replaces the directive in the content sent to Claude.

**Syntax:** exclamation mark + backtick + shell command + backtick

**Example usage in a skill file:**
- Inject a PR diff: use the syntax with `gh pr diff`
- Inject changed files: use the syntax with `gh pr diff --name-only`
- Inject git log: use the syntax with `git log --oneline -10`

NOTE: Cannot show literal examples here -- the skill parser executes the syntax even inside code blocks. See the [official docs](https://code.claude.com/docs/en/skills) for copy-pasteable examples.

Multi-line injection and the extended-thinking activation keyword are covered in [official-spec.md](references/official-spec.md) — the literal syntax can't appear here without the parser executing it.

### Running in a Subagent

Add `context: fork` to run in isolation. The skill content becomes the subagent's prompt. It won't have conversation history.

Since v2.1.218 a forked skill runs in the BACKGROUND by default: you keep working and its result arrives when it finishes. Set `background: false` to block the invoking turn instead. Claude Code also waits regardless in the VS Code chat panel, in `-p`/SDK mode, with `CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1`, when the same forked skill is already running, and when a scheduled task fires it. An agent in a dynamic workflow that invokes a forked skill always waits for the result (v2.1.295+). A backgrounded fork runs with the narrower background-subagent tool set, and its edits fall outside `/rewind` checkpoints — use git to revert them.

**Warning:** `context: fork` only makes sense for skills with *explicit task instructions*. A skill that just lists conventions ("use these API patterns") will hand the subagent guidelines but no task, and return without output.

**Don't echo the description's trigger phrases in the body.** The forked subagent inherits the same skill registry; if the body restates the trigger phrases verbatim, the subagent can re-match its own skill and recurse. Address the task directly ("Research $ARGUMENTS thoroughly...") rather than "when the user asks for X, do Y". The runtime now guards against tight loops, but a self-triggering body still wastes turns.

```yaml
---
name: deep-research
description: Research a topic thoroughly
context: fork
agent: Explore
---

Research $ARGUMENTS thoroughly:
1. Find relevant files
2. Analyze the code
3. Summarize findings
```

## Where Skills Live

Priority order (higher wins on name conflicts): **enterprise > personal > project**. Plugin skills are namespaced `plugin-name:skill-name` and cannot conflict. Avoid the names `ship`, `ship-local`, and `steward`: where the bundled `/ship` is available, your skill or command doesn't load.

| Location | Path | Applies to |
|----------|------|-----------|
| Enterprise | Managed settings | Everyone in the org |
| Personal | `~/.claude/skills/<name>/SKILL.md` | All your projects |
| Project | `.claude/skills/<name>/SKILL.md` | This repo only |
| Plugin | `<plugin>/skills/<name>/SKILL.md` | Where plugin is enabled |

**Live change detection:** edits under `~/.claude/skills/`, `.claude/skills/`, or `.claude/skills/` inside an `--add-dir` directory take effect mid-session; if a new skill doesn't appear, run `/reload-skills`. Detection covers `SKILL.md` text only — for a skill folder that is also a plugin, changes to `hooks/`, `.mcp.json`, `agents/`, or `output-styles/` need `/reload-plugins`.

**Nested discovery:** skills in a `.claude/skills/` below where the session started don't load at startup — they load the first time Claude reads or edits a file there, and until then can't be invoked by name. `/add-dir <subdirectory>` loads them immediately (v2.1.257+). On a name clash both stay available: the nested one gets a directory-qualified name (`/apps/web:deploy`), and invoking the unqualified name loads the root skill with a note listing the variants so Claude also invokes the one matching the files it's touching (v2.1.203+).

**Added directories:** an `--add-dir` skill whose directory name clashes with an enterprise, personal, or project skill (or one in an earlier-added directory) is prefixed with the added directory's folder name: `/cli:verify` for `--add-dir ../cli`. Two added directories sharing a folder name start the prefix from the parent folder (`/b/cli:verify`). Requires v2.1.309+.

**Skills synced from claude.ai:** these are named `/anthropic-skills:<name>` (v2.1.269+); the bare `/<name>` works only while no other command uses it. Name comparison ignores case, spacing, and invisible characters. In terminal and VS Code sessions their `!` commands can run under the usual permission checks, though they, `@` references, and `${CLAUDE_PROJECT_DIR}`/`${CLAUDE_SESSION_ID}` can also reach Claude as literal text. The name `anthropic-skills` (and `anthropic-skills:*`) is reserved: outside a plugin, a skill folder, frontmatter `name`, or command file so named doesn't load. Opt out per machine with `syncClaudeAiSkills: false` in user settings (v2.1.275+); already-synced skills move to `~/.claude/skills/.trash/`.

**Skills from MCP servers (v2.1.331+; generally available since v2.1.353):** shown as `server:skill`. They ignore `allowed-tools`, `disallowed-tools`, `hooks`, `model`, `effort`, `context`, `agent`, `background`, `shell`, `paths`, and `metadata`; their `!` commands don't run, `@` references aren't attached, and `${CLAUDE_PROJECT_DIR}`/`${CLAUDE_SESSION_ID}` aren't substituted. To pre-approve them, allow `Skill(mcp__<server>__*)` in user or managed settings; it works for user-, local-, and managed-scope servers, not connectors, `.mcp.json`, or plugin servers. `computer-use` is a reserved skill name on Macs with computer use on (v2.1.332+).

## Skill Content Lifecycle

When invoked, rendered `SKILL.md` content enters the conversation as a single message and stays there for the rest of the session. Claude Code does *not* re-read the file on later turns — write guidance as **standing instructions**, not one-time steps.

Re-invoking a skill whose rendered content is identical adds only a short "already loaded" note (v2.1.202+); content that differs, because arguments or injected command output changed, is appended in full. An `allowed-tools` grant does *not* persist with the content — it clears on your next message and re-applies when you invoke the skill again.

**Unattended and auto-mode runs:** scheduled tasks and `/loop` ask before running a skill that declares `allowed-tools` or hooks; add `Skill(name)` to `permissions.allow` to run it unattended (v2.1.325+). In auto mode, an "allow" from a skill's, command's, or agent's `PreToolUse`/`PermissionRequest` hooks is ignored; they can still deny (v2.1.345+).

**Auto-compaction:** on summarization, Claude Code re-attaches the most recent invocation of each skill after the summary, keeping the first 5,000 tokens of each, with a combined 25,000-token budget. Older skills can be dropped. If a skill stops influencing behavior after compaction, re-invoke it to restore the full content.

## Visibility & Permissions

Control which skills Claude can invoke without editing each SKILL.md.

**Permission rules** (`/permissions` or `settings.json`) — `Skill(name)` exact match, `Skill(name *)` prefix match. Use in `allow`/`deny` to grant or block specific skills. Deny the bare `Skill` tool to disable all skills at once. A `deny` rule also matches an alias or an unqualified name — `Skill(review)` blocks the bundled `/code-review`, and `Skill(deploy)` blocks a nested `apps/web:deploy` (v2.1.260+). `Skill(skill:deploy)` (parameter form) blocks the skill under any of its names, alias and display name included. An `allow` rule matches only the skill's own name; approve synced skills as `Skill(anthropic-skills:pdf)` or `Skill(anthropic-skills *)`.

**`skillOverrides` setting** — per-skill visibility states without touching the skill file (useful for shared/MCP-provided skills). The `/skills` menu writes this to `.claude/settings.local.json`; cycle with `Space`, save with `Esc`:

| Value | Listed to Claude | In `/` menu |
|-------|------------------|-------------|
| `"on"` (default) | Name + description | Yes |
| `"name-only"` | Name only (frees description budget) | Yes |
| `"user-invocable-only"` | Hidden | Yes |
| `"off"` | Hidden | Hidden |

As of v2.1.199, `"off"` also hides the skill from the command lists advertised to Remote Control clients and Agent SDK callers, not just the terminal `/` menu.

In managed settings or a `--settings` file, an entry written under a bundled skill's alias applies to the skill behind it, but can only restrict it further; an entry under the skill's own name wins (v2.1.260+). In user, project, and local settings, entries match skill names only.

Plugin skills are not affected by `skillOverrides` — manage those through `/plugin`.

**Find unused skills:** `/skill-doctor` (v2.1.252+) reports each skill's context cost and how often it's been invoked, and flags never-invoked skills with where to turn them off. Terminal-only — it isn't available over Remote Control.

## Supporting Files

Keep SKILL.md under 500 lines. Link each supporting file from SKILL.md (`For API details, see [reference.md](reference.md).`) and keep links one level deep: a file reached only through another supporting file, or not linked at all, is effectively invisible. Scripts in `scripts/` are executed, not loaded.

Before writing any supporting script, call the Skill tool for "uv". It governs how the script declares its dependencies and how the skill body tells Claude to run it.

## Creating a New Skill or Command

### Step 1: Choose Invocation

Pick model- or user-invocation per writing-for-agents' `SKILL-MECHANICS.md`. A workflow with side effects is user-invoked (`disable-model-invocation: true`) regardless.

### Step 2: Create the File

**Command:**
```markdown
---
name: my-command
description: What this command does
argument-hint: [expected arguments]
disable-model-invocation: true
allowed-tools: Bash(gh *), Read
metadata:
  author: <github-login>
---

# Command Title

## Workflow

### Step 1: Gather Context
...

### Step 2: Execute
...

## Success Criteria
- [ ] Expected outcome 1
- [ ] Expected outcome 2
```

**Skill:**
```markdown
---
name: my-skill
description: What it does. Use when [trigger conditions].
metadata:
  author: <github-login>
---

# Skill Title

## Quick Start
[Immediate actionable example]

## Instructions
[Core guidance]

## Examples
[Concrete input/output pairs]
```

**Author:** `metadata.author` is the GitHub login of whoever creates the skill, resolved at creation time with `gh api user --jq .login`. If that fails, ask the user. Never hardcode a login or use git `user.name`: these files are shared, and whoever clones them gets their own login. A third-party skill gets its repo owner instead; `/vendor-skills` sets that.

### Step 3: Test With Real Usage

Invoke it directly with `/skill-name`, then check auto-triggering with a request phrased the way the user would phrase it. Measure invocation and output quality separately: run realistic prompts in a fresh session with the skill available and again with it disabled via `skillOverrides`, and compare. For a skill shipped in a plugin, `claude plugin eval` (v2.1.269+) runs each prompt with and without the plugin, grades it, and exits non-zero below a threshold so CI can gate on it. For iterating on a single skill in-conversation, install the `skill-creator` plugin (`/plugin install skill-creator@claude-plugins-official`), which stores test cases in `evals/evals.json`, runs each in an isolated subagent, and reports pass rate against token and time overhead.

## Audit Checklist

- [ ] Frontmatter parses; `name` matches the directory
- [ ] `metadata.author` set to a GitHub login
- [ ] Description follows writing-for-agents' pointer rules (user-invoked: a one-line human summary)
- [ ] Body uses standard markdown headings, not XML tags
- [ ] SKILL.md under 500 lines; every supporting file linked from it, one level deep
- [ ] `disable-model-invocation: true` if it has side effects
- [ ] `allowed-tools` set for the tools it runs without prompting
- [ ] A default given where there are options, with an escape hatch
- [ ] Scripts follow the `uv` skill, handle their own errors, and say how to recover
- [ ] No `context: fork` on a reference-only skill (the fork gets no task and returns nothing)

## Troubleshooting

**Skill not triggering:**
1. Add keywords users would naturally say to `description` / `when_to_use`
2. Verify it shows up in `What skills are available?`
3. Rephrase requests to match the description
4. Invoke directly with `/skill-name` if user-invocable

Malformed frontmatter YAML loads the body with empty metadata, so `/skill-name` still works but there's no `description` to match on. Run `claude plugin validate .claude/skills` (or `~/.claude/skills`) to find files whose frontmatter doesn't parse (v2.1.233+), or `--debug` to see the parse error.

**Skill triggers too often:** Make description more specific, or set `disable-model-invocation: true`.

**Descriptions cut short:** With many skills, descriptions are trimmed to fit a budget (1% of the model's context window), dropping the least-invoked skills' descriptions first. Run `/doctor` for an estimate of the listing's cost and its biggest contributors. Front-load key use cases, set low-priority skills to `"name-only"` in `skillOverrides`, or raise the budget with the `skillListingBudgetFraction` setting (e.g. `0.02`) or a fixed `SLASH_COMMAND_TOOL_CHAR_BUDGET`. Each entry's combined text is capped at 1,536 chars regardless (`skillListingMaxDescChars`).

**Skill stops influencing behavior mid-session:** Content is usually still in context — the model is picking other tools. Strengthen the description/instructions, or use [hooks](https://code.claude.com/docs/en/hooks) to enforce behavior deterministically. After compaction, re-invoke to restore.

## Reference Files

For detailed guidance, see:
- [official-spec.md](references/official-spec.md) - Official skill specification
- [best-practices.md](references/best-practices.md) - Skill authoring best practices

## Sources

- [Extend Claude with skills - Official Docs](https://code.claude.com/docs/en/skills)
- [GitHub - anthropics/skills](https://github.com/anthropics/skills)
