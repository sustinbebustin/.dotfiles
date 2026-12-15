---
trigger: always_on
description: How to interpret Claude Code skill and tool conventions when running shared skills from ~/.agents/skills/.
---

# Shared Skills & Tool Conventions

Shared global instructions (`AGENTS.md`), subagents, and skills under `~/.agents/skills/` are authored once for Claude Code, Factory Droid, and Antigravity. When following them in Antigravity:

- **Tool names**: Map `Read` -> `read_file`, `Edit` -> `edit_file`, `Write` -> `write_file`, `Bash` -> `run_command`, `AskUserQuestion` -> `ask_question`, `Agent` -> `invoke_subagent`, `WebSearch`/`WebFetch` -> `search_web`, `Skill(name)` -> read and follow `~/.agents/skills/<name>/SKILL.md`.
- **Skill variables**: `${CLAUDE_SKILL_DIR}` is the directory containing the active skill's `SKILL.md` (for example, `~/.agents/skills/<name>`). `$ARGUMENTS` is the text passed after `/<skill-name>`.
- **Load-time command blocks**: Fenced ```` ```! ... ``` ```` blocks and inline `` !`...` `` expressions in a `SKILL.md` are setup commands that Claude Code executes before reading the skill. Antigravity does not execute them automatically -- run them first with `run_command` (substituting `${CLAUDE_SKILL_DIR}` and `$ARGUMENTS`) and treat their stdout as the section's content.
