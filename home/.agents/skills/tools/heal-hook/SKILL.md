---
name: heal-hook
description: Mine recent permission prompts and hook blocks, then autonomously fix the PreToolUse guards wherever they stopped a call that is not one of their guarded operations.
argument-hint: "[--since 7d] [--project text]"
disable-model-invocation: true
allowed-tools: Bash(uv run ${CLAUDE_SKILL_DIR}/scripts/permission_asks.py *)
metadata:
  author: sustinbebustin
---

# Heal the hooks

The guards live in `~/.dotfiles/home/.agents/hooks` (Go; one package per rule under `internal/rules/`, the shared shell reader in `internal/shell/`). Read `~/.dotfiles/docs/architecture.md` on the hooks before editing them. The binary is live as soon as `make build` runs, in every session.

The goal is the fewest prompts that still stop an agent from publishing, wiping, or reading what it should not. The run is autonomous: you decide every bucket, apply every heal, and hand the user a finished report, not a list of questions.

The stance throughout: a guard is a tripwire for a short list of operations written out plainly, not a prover that a command is safe. It never approves a call. When it does not recognise its operation it prints nothing, and Claude Code's permission rules and auto-mode classifier decide, which is the layer that can follow interpreters, script files and context. So there are two ways to be wrong, and both are bugs:

- **False stop**: the guard asked or denied on a call that is not its operation, usually because it misread a word. This is what healing fixes.
- **Blind tripwire**: a guarded operation, written out plainly, no longer trips. Every heal is checked against this.

An exemption is different from recognition: a waiver (a listed repository, an `allow` AWS profile, a local Supabase target) must be shown by the command, and in doubt the plain operation still stops.

## Step 1: Mine

```bash
uv run ${CLAUDE_SKILL_DIR}/scripts/permission_asks.py --replay $ARGUMENTS
```

Defaults: last 7 days, every project. `--replay` runs each call through the current binary and omits those the guard is now silent on, so the report holds only calls the guard still stops. Groups:

- `approved` / `declined`: a human answered a prompt. `(raised outside the hooks ...)` groups came from Claude Code's own checks, the auto-mode classifier or a settings rule, not these guards; the fix there is a `permissions` or `autoMode` setting or nothing, so report them and leave them.
- `hook-denied`: a hook blocked the call outright and the agent had to retry. These cost no human time but waste turns, and a false positive here is still a bug.

`--json` emits one record per call when you need to slice further.

Done when you have the report and know which groups are hook-raised.

## Step 2: Triage

Sort every hook-raised group into one of three:

- **Heal**: the call is not a guarded operation. Typical shapes: a word misread as a path or flag (jq filters, regexes, URLs, query expressions), a pattern or code operand taken for a file, a non-secret file matched as a credential (`.env.example`, a public key), a command that only names a file, an exemption the command does show but the rule failed to read (a followed `cd`, a literal variable).
- **Keep**: the stop is the point. Publishing (push to main, `gh pr merge`, workflow dispatch), remote Supabase writes, writes to real AWS, reads of genuine secrets, deleting home or a top-level directory. A frequent prompt here is a config question (an `awsCli.profiles` or `dangerousGit.repos` entry in `~/.agents/hooks/config.json`), not a code change; report it, since what counts as safe there is the user's machine-specific call.
- **Reword**: a correct deny whose reason does not tell the agent how to proceed. Fix the message so the agent recovers without the human.

A group earns Heal only when you can say in one sentence why the call is not the guarded operation. If the operation is there and only its target is in doubt, it is Keep.

Do not heal by teaching a rule to see through more shell. A command the reader cannot follow is already silent; if such a call got stopped, the bug is the rule acting on text it did not read.

Bucket every group yourself. Reach for AskUserQuestion only when a group fires often, the code and transcripts leave it genuinely undecidable, and keeping it would leave a prompt the user hits many times a day; one question for that group, never a triage review.

Done when every hook-raised group has a bucket and every Heal has its one-sentence reason.

## Step 3: Heal, one group at a time

For each Heal and Reword group, red-green:

1. Add the real command (or a minimal form of it) as a failing case in the rule's `_test.go`, plus its nearest guarded sibling that must keep stopping: the same shape actually reading the secret, pushing to main, or writing under the wrong profile.
2. Make it pass in the narrowest place. What every rule needs to read the same way (a wrapper, a nested script form) goes in `internal/shell`.
3. `make check` (format, lint, tests). Then `make golden` and read the `testdata/decisions.json` diff: every changed decision must be one you meant. Add a corpus case when the behaviour crosses rules (nested scripts, wrappers).

Done when each healed group has a passing test and `make check` exits 0.

## Step 4: Attack it

Dispatch two `vet-reviewer` agents in parallel on the uncommitted diff, split by area (for example: `internal/shell` and `internal/hook`; the rules). Give each the stance above and the list of guarded operations and exemptions, and have them hunt, with a concrete command, cwd and config for every finding:

- a guarded operation written out plainly that no longer asks or denies;
- an exemption granted without the command showing it;
- any path where the binary prints an explicit `allow` in Claude Code's format.

Calls the reader cannot follow going silent are the design, not findings; say so in the brief, and leave your own conclusions out of it.

Turn every confirmed finding into a red test first, then fix. A heal you cannot make sound gets reverted, test and all, and its group moves back to Keep. Holes that predate your change are in scope when they sit in the code you touched; one you cannot close goes in the report.

Done when every finding is fixed, its heal reverted, or (pre-existing holes only) listed for the report.

## Step 5: Ship

1. `make check` and `make golden` (no unexplained corpus diff), then `make build` to make it live.
2. Re-run Step 1 with `--replay`: every healed group must be gone from the report.
3. Report: groups healed (with the example command and why it is not the guarded operation), groups kept and why, heals reverted after Step 4, config or settings changes to consider, and any pre-existing holes left open. Do not commit; the user runs `/commit` when ready.
