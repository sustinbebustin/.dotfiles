---
name: vet
description: Review a diff, branch, PR, or commit through one pipeline -- scope, verify gate, parallel reviewers, adversarial verification, routed findings. Fixes by default, then reviews the fixes; `report` only reports.
argument-hint: "[report|fix] [unstaged|branch|pr <n>|commit <ref>] [--base <ref>] [--repo <name>]... [-- note]"
disable-model-invocation: true
allowed-tools: Bash(bash ${CLAUDE_SKILL_DIR}/scope.sh *), Bash(git stash create), Bash(git -C * stash create), Bash(bash ~/.claude/scripts/context-usage.sh)
metadata:
  author: sustinbebustin
---

# Vet

One review pipeline for any repo: scope, verify gate, tier and lenses, briefing, a workflow that reviews and then tries to refute what the reviewers found, routing, report, and in `fix` mode, fixes that are themselves reviewed.

Read on demand:

- [contract.md](contract.md) -- field meanings, the decision table, the ask format, the ReportFindings mapping, the synthesis log
- [overlay.md](overlay.md) -- how a repo declares its verify command, repo aliases, deploy facts, and project knowledge
- [setup.md](setup.md) -- writing a repo's first overlay, when the scope block finds none
- [handoff.md](handoff.md) -- handing a fix run to a new session

The run needs the Workflow tool. When this session does not have it, say so and stop: there is no fallback path.

## Scope

```!
bash ${CLAUDE_SKILL_DIR}/scope.sh <<'__VET_ARGUMENTS__'
$ARGUMENTS
__VET_ARGUMENTS__
```

That block is authoritative: repos, base SHAs, file lists, untracked and partially staged files, sizes, tier, lenses, risk triggers, consumers, overlay, verify command, prior synthesis, run stamp. Re-derive none of it with your own `git status` or `git diff`: a hand-rolled command silently widens the scope back to "everything uncommitted", or drops a repo filter. Under branch scope use the merge-base SHAs it printed, never a branch name or three-dot syntax.

`Verdict: STOP` means stop and tell the user why. `Verdict: PROCEED` means continue.

On a branch in an open gh-stack stack, no scope or `branch` (without `--base`) becomes scope `stack`: the whole open stack against trunk in one run, so defects that cross layers surface, plus a **Stack layers** map giving each layer's PR, pinned range, and files. Every finding is assigned to a layer (synthesis step 5), and fix mode commits each fix on its own layer ([Fix mode on a stack](#fix-mode-on-a-stack)). `--base <parent layer>` reviews, and fixes, one layer alone.

For fresh numbers later, re-run `bash ${CLAUDE_SKILL_DIR}/scope.sh <the same arguments>`. When the block auto-selected a scope, pass that scope explicitly on a re-run: once fixes dirty the tree, an empty argument would select a different one.

### No overlay

When the block reports `Overlay: none`, ask before the verify gate, with `AskUserQuestion`:

- **Set up `.claude/vet.md` now (Recommended)**: read the repo, ask up to four questions, and write the overlay, so this review and every later one get the right verify command, deploy facts, and project knowledge. Follow [setup.md](setup.md), then continue here.
- **Continue without it this session**: verify is auto-detected, and reviewers get only CLAUDE.md and the standards files.

Ask on every run that finds no overlay, unless the user already chose to continue without one earlier in this session. When no one can answer (a headless run), continue without it and say so in the report.

## 1. Verify gate

Run the exact command the block resolved, bare: no pipe, no `tail`, no `echo $?`. Skip it only when that same command passed after the last edit in this conversation.

- **Pass**: continue.
- **Killed for resources** (exit 137, OOM) with a fallback listed: run the fallback.
- **Environment failure** -- output matches an overlay `env_failure` pattern, or is plainly environmental (a service not running, connection refused, a missing tool binary, a stopped container): ask with `AskUserQuestion` whether to proceed without a green gate or stop. Recommend proceeding only when the failure has nothing to do with the scoped files.
- **Code failure**: stop. Report the output and launch no reviewers; reviewers on a red tree produce cascading noise. Under `unstaged`, a failure caused by staged, out-of-scope work is still a stop: say where it comes from and let the user decide. Never fix out-of-scope code to turn the gate green.
- **No command**: continue, and say so in the report.

## 2. Tier and lenses

The block proposes a tier, lenses, and risk triggers. Add the judgment it cannot make:

- **Trivial** holds only when the diff has no logic change (formatting, comments, a pure rename, docs). Then print a report with verdict `APPROVED_TRIVIAL` and the reason, write the synthesis log, and stop. Any logic change makes it `small`.
- **Judged triggers.** A contract change the patterns missed (status codes, error shapes, queue or webhook payloads, auth model) is a risk trigger: raise the tier one step (small to standard, standard to deep).
- **Design** is a judgment, never a file type. Add `design-consultant` for a design decision: a new surface or flow with no pattern to follow, a new component, a redesign, a changed layout, hierarchy, interaction, or state model, or a deliberate design pass (responsive, accessibility remediation, motion, theming and tokens, a copy overhaul). Skip it for pattern extension -- a tile, row, column, field, option, or route cloned from a working sibling -- and for wiring, data, hooks, and tests. When in doubt, skip: a design reviewer sent at a correct clone invents findings. Give it only the design-bearing files and a `Surface:` note naming the app and who uses it.
- **Chunked.** Use the block's proposed chunks without asking, unless the user's invocation (its `-- note` or the message that started the run) asks for a different split; then use theirs. Print the chunks in use before the first run. The mode stays as the block printed it. Then:
  - Run the chunks one at a time, each a deep run without `boundaries` (its files as each reviewer's `files`). Sequential runs let each chunk inherit what earlier ones settled and keep the box's agent count bounded.
  - After each chunk, append to the briefing's settled facts every question its verifiers or the user settled, and drop open questions those facts answer.
  - Last, one run with one `boundaries` reviewer covers the whole diff. Its briefing lists the findings already reported (`file:line`, summary), so it reports only defects that cross chunks.
  - Synthesize all runs as one report: merge findings across runs by the workflow's rule (same file and category, lines within 3), group one root cause cited in several files under its first finding, and merge open questions that ask the same thing.

Reviewer set per tier (`slots` and `inline_max` are the workflow's `verify` args):

| Tier | Reviewers | Verify |
|---|---|---|
| small | one `core`; comments | `slots: 1, inline_max: 3, batched: false` |
| standard | one `core` over the whole diff; up to two area `core`; `quality`; comments; design when judged in. At most 5 | `slots: 4, inline_max: 0, batched: true` |
| deep | four `core`: two groups of areas, two reviewers each; `quality`; `boundaries`; comments; design when judged in. At most 7 | `slots: 2, inline_max: 0, batched: true` |

A lens is a question asked of the code (`core`, `quality`, `boundaries`), run by a `vet-reviewer`; comments is the `doc-comment-reviewer`, sent when the block detects `comments`. Which part of the diff a reviewer reads is its `files`, never its lens.

**Two independent reads.** From standard up, every file gets two `core` reviewers, because separate reads of the same code catch different defects. Group the block's areas along the seams of the change (backend, frontend, migrations), of similar size, and label each instance for its group (`core-backend`; `core-backend-2` for a second read). A diff with one area gets a second `core` over all of it.

The workflow refuses more than nine agents counting verifier slots. When the set is over its tier's maximum, give up second reads, smallest group first, and name in the report the files read once.

## 3. Briefing

Reviewers see nothing of this conversation. Write the briefing to the scratchpad as `vet-briefing-<run stamp>.md`, with these sections:

- **Scope.** Mode, scope line, repos and any repo filter, the diff commands verbatim, untracked files to read in full, partially staged files (only their worktree hunks are in scope), the count of excluded staged files. For a PR not checked out, or a stack whose top layer is not checked out, how to read files at that head. Under `stack`, the Stack layers section verbatim, with one line: a defect that spans layers is in scope, and the reviewer names the layers it crosses. One line: findings land in these hunks and files, or in fallout, a file the diff does not touch that the change made wrong.
- **Intent.** What the change is for, from this conversation (cite a plan file by path when one exists), the user's `-- note`, and the commits in scope. When intent comes only from commit subjects, say so rather than inventing it.
- **Changes.** Intentional behaviour changes per file, and files that are refactor-only and must behave identically. Cite a commit or `file:line` for every claim that something moved, was removed, or was replaced: an uncited claim misleads every reviewer at once.
- **Consumers and call sites.** The block's consumer list, plus the entry points and gates you know: routes and their auth, UI triggers and the conditions around them, flags, product constraints, callers that will never reach the code. Cite `file:line`. Write "single area, no cross-boundary gates" when that is the case. Missing gates are the main source of false blockers.
- **Project knowledge.** The overlay path (its body is required reading), its deploy facts, the standards sources, and the workspace repos the verifier sweeps for variants.
- **Data probes.** The overlay's probes and what each allows, for the verifier. Omit without an overlay.
- **Fix context.** Only when the block lists fix commits, or for the fix-mode delta: the defect each fix addresses.
- **Settled facts.** Chunked runs only: each answer an earlier chunk settled, with its evidence (a verifier's query result, the user's answer). Reviewers and verifiers take these as given and do not re-ask them.
- **Prior findings.** Re-review only: the prior synthesis's findings whose files are still in scope (id, `file:line`, summary, routing, the user's decision). Say when the prior run's scope differed from this one.

## 4. Dispatch

The Workflow tool accepts a `scriptPath` only if it returned that path itself or the file sits under the working directory or an added directory. The skill's own path fails that check even though Read opens it, so never pass it as `scriptPath`. On the first dispatch, read `${CLAUDE_SKILL_DIR}/vet.workflow.js` and pass its full text, unchanged, as `script`. The result names the path it persisted the script to: use that path as `scriptPath` for any later dispatch in this run (the fix-mode delta review).

```
Workflow({
  script: "<full text of ${CLAUDE_SKILL_DIR}/vet.workflow.js>",
  args: {
    briefing: "<absolute briefing path>",
    lens_dir: "${CLAUDE_SKILL_DIR}/lenses",
    reviewers: [
      { label: "core", agent: "vet-reviewer", lenses: ["core"] },
      { label: "core-backend", agent: "vet-reviewer", lenses: ["core"], files: ["<path>"] },
      { label: "quality", agent: "vet-reviewer", lenses: ["quality"] },
      { label: "comments", agent: "doc-comment-reviewer" },
      { label: "design", agent: "design-consultant", files: ["<path>"], note: "Surface: <app, user>" }
    ],
    verify: { slots: 4, inline_max: 0, batched: true }
  }
})
```

Pass `args` as an object, not a JSON string. Labels are unique; `files` limits an instance to a cluster, with a deleted file listed as `<path> (deleted)`. The workflow returns `reviewers[]`, `findings[]` (refuted ones removed), `refuted[]`, `open_questions[]`, `previous_findings_status[]`, `unverified_ids[]`, and `agents_used`, and keeps every agent's raw return in its journal. A reviewer with `status: failed` is reported as missing; offer to re-run it.

## 5. Synthesis

1. **Close verification.** Verify every id in `unverified_ids` yourself by the vet-verifier procedure (`~/.claude/agents/review/vet-verifier.md`): trace the whole flow, check the fix, and return the verifier's fields with `verify_note: "verified by orchestrator"`. A finding that cites a line that does not exist is dropped and noted.
2. **PR comments.** When the block lists a PR (under `stack`, each layer's PR), read its review comments now, after the reviewers had fresh eyes (`gh pr view <n> --comments`, `gh api repos/{owner}/{repo}/pulls/<n>/comments`). Verify each defect raised there that this run missed by the same procedure, and add the survivors with source `pr-comment`.
3. **Close the gaps the code can close.** Before anything reaches the user, settle what reading more code settles:
   - **PLAUSIBLE, `unresolved.kind: code`.** Read where the verifier said the answer lives. When you can reach it, decide the verdict. When you cannot, the finding asks the user, with the question rewritten as the fact the code could not show.
   - **Open questions.** Answer each one the code answers (a caller, a config value, a test that pins the behaviour), citing `file:line`; an answer that reveals a defect becomes a finding, verified like any other. Only questions about intent reach the user.
   - **PLAUSIBLE, `intent` or `data`.** Read the cited code and the verifier's evidence yourself, so the question you ask carries your own recommendation ([contract.md](contract.md), Asking).
4. **Variants.** Each variant of a CONFIRMED finding becomes a finding of its own ("variant of `<id>`"). Inside the diff, or with `origin: fallout`, it routes like its parent; `pre-existing` and excluded ones route per [contract.md](contract.md), Where a fix lands.
5. **Layer** (scope `stack` only). Set every finding's `layer` by the Stack layers rules: a file under one layer is that layer's; for a file under several, blame the cited line and take the lowest layer whose head contains the commit; a file under no layer (fallout, a pre-existing variant) takes the layer of the hunk that caused it or of its parent finding. Mark a layer you judged rather than looked up (a missing-code finding, a file under no layer) as judged.
6. **Route** every finding per [contract.md](contract.md).
7. **Verdict**, worst of: `NEEDS_CHANGES` (a blocking finding survives), `APPROVED_WITH_NOTES` (notes only), `APPROVED`.

## 6. Report

Print before any question. Omit empty sections; one line per finding, the evidence lives in the log.

```
## Vet report

Scope: <scope line, auto-selection, repo filter, staged files not reviewed, base warnings>
Tier: <tier> -- <reviewers and their areas; files read once>; <n> agents
Verify: `<command>` PASS | FAIL, proceeded (environment) | none
Verdict: <verdict>

### Blocking (<n>)
- [CONFIRMED] path:line -- summary (core, core-backend) -> auto
### Notes (<n>)
- [CONFIRMED] path:line -- summary (quality) -> ask
### Open questions (<n>)
### Previous findings
- [FIXED] summary @ path:line
### Dropped (<n>)
- path:line -- summary: refuted, <verifier's reason>
### Reviewers
| Reviewer | Lenses | Blocking / notes | Status |
```

Under `stack`, group Blocking and Notes by layer, bottom first, each group under a `#### <n>. <branch> <PR>` heading; omit layers with no findings, and append `(layer judged)` to a finding whose layer was judged. The verdict covers the whole stack; add one `Layer verdicts:` line after it (`l1 #12 APPROVED, l2 #13 NEEDS_CHANGES`).

Show at most 10 notes and 10 open questions, most severe first; the rest stay in the log with a count here. Then write the synthesis log, and in report mode call `ReportFindings`, both per [contract.md](contract.md). Report mode then runs only [overlay upkeep](#9-overlay-upkeep): it edits no code. Fix mode with nothing routed `auto` or `ask` goes straight to section 8.

## 7. Fix mode

Only when the block's mode is `fix` (the default; never ask whether to fix), and only with something routed `auto` or `ask`. Every finding ends applied, or decided by the user: **auto** is applied without asking, **ask** goes to the user, and only a **present**, whose fix lands in an excluded file, is left for the user to act on later. Fallout is fixed with the rest ([contract.md](contract.md), Where a fix lands).

1. **Context check.** Run `bash ~/.claude/scripts/context-usage.sh`. Under 200k used, print the line and continue. Otherwise ask, with that line at the top of the question: continue here (recommended) or hand off, per [handoff.md](handoff.md).
2. **Snapshot.** Per changed repo, `git -C <repo> stash create`: it records the tree without touching it; empty output means the tree is clean and the snapshot is `HEAD`. A stash commit leaves out untracked files, so copy each untracked in-scope file into the scratchpad before editing it.
3. **Apply** every `auto` finding with Edit, fallout included. Excluded files stay as they are; never amend, rebase, or commit (scope `stack` commits per layer; see below).
4. **Ask** about every `ask` finding and open question per [contract.md](contract.md), up to four questions per `AskUserQuestion` call, in contract order, each carrying your recommendation. Apply the approved fixes. An answer that settles an intent question either resolves its finding (apply or skip) or is project knowledge for [overlay upkeep](#9-overlay-upkeep).
5. **Verify once** over all fixes with the gate's command. Skip it when every fix is a comment or docs edit, and say so. When it fails on a fix you cannot repair minimally, revert that fix and report it as reverted; if it is still red after that, stop and report. When the gate proceeded past an environment failure and this verify fails the same way, verify is blocked, not failed: keep the fixes, report verify as blocked by the environment, and go on to the delta review.
6. **Delta review.** Write a delta briefing: scope is `git -C <repo> diff <snapshot>` per repo plus `git diff --no-index <copy> <file>` for edited untracked files; fix context is the finding each edit addressed. Dispatch the workflow once with `reviewers: [{ label: "delta", agent: "vet-reviewer", lenses: ["core"] }]` and `verify: { slots: 1, inline_max: 0 }`. Route what it finds as above (apply, ask, verify), but never start a second delta review.
7. **Close.** Call `ReportFindings` with each finding's `outcome`, update the synthesis log (outcomes, `delta_run_id`), and print:

```
## Fixes
Auto-applied: path:line -- description
Approved: path:line -- description
Skipped: path:line -- description
Excluded: path:line -- description (<why the file is excluded>)
Reverted (broke verify): path:line -- description
Delta review: clean | <n> finding(s), <routes>
Not reviewed: <n staged files | filtered-out repos>
Verify (`<command>`): PASS
```

Then run [verify skill upkeep](#8-verify-skill-upkeep) and overlay upkeep, and stop. The user decides what to commit.

### Fix mode on a stack

Scope `stack` in `fix` mode: the block already checked that the tree is clean and no rebase is in progress. Each layer is its own PR, so each fix is committed on the layer that owns it and carried up with an upstack rebase. `/vet fix` on a stack is the user's request for these commits; nothing is pushed. Steps 1 and 4 hold; the rest change:

- **Snapshot.** The Stack layers ranges are the snapshot: each layer's head before any fix. No stash.
- **Ask before any checkout.** Finish step 4's questions for every layer first, so no layer is left half-fixed while waiting on an answer.
- **Per layer, bottom first**, for each layer with fixes to apply:
  1. `git checkout <layer>`.
  2. Apply that layer's fixes with Edit. A lower layer's fix may have moved lines: re-read each cited span before editing.
  3. `git add` the edited files, then `git commit -m "fix: address vet findings" -m "<one line per fix: path:line -- description>"`. Record the SHA; an upstack rebase moves only the layers above, so it stays valid.
  4. When layers sit above it, run the rebase command the block printed. Exit 0: next layer. Anything else: stop, below.
- **Rebase conflict.** Stop where it is, with the rebase in progress: never resolve, `--continue`, or `--abort` it yourself. Report the layer being rebased and its conflicted files (`git status --short`), the fix commits made (layer, SHA), and the layers left unfixed with their findings. Next steps for the user: resolve, `git add`, `gh stack rebase --continue`; or `gh stack rebase --abort`, which restores the layers above and keeps the fix commits below. Then close (step 7) with outcomes as they stand.
- **Verify** once, on the top layer (`git checkout <top>`), which carries every fix; say the lower layers were not verified alone. On a failure, do not revert: report the failure and the fix commits, and let the user decide.
- **Return** to the start branch the block printed.
- **Delta review.** Scope is the fix commits, `git show <sha>` each, plus `git diff --no-index` for edited untracked files. The briefing gives each fix's layer and its finding, and says the layers above now carry it: read them at the top layer's head and look for breakage there. Dispatch once as step 6. Route its findings to **present**, with their layer: applying one means another commit and rebase cycle, so the user decides.
- **Close** as step 7, adding a `Commits:` line per layer (`<n>. <branch> <sha> -- <k> fix(es)`), and end with: the commits are local; `gh stack push` (or `submit`) publishes them.

## 8. Verify skill upkeep

A repo's `verify-*` skill documents how to drive the app, feature by feature, and goes stale when a change alters what a user meets. Its upkeep is automatic: the user has asked never to be consulted about it, so dispatch without asking.

In fix mode, for each skill listed under the block's **Verify skill**, once the fixes are final, dispatch one `general-purpose` agent in the background:

```
Call the Skill tool with skill "maintain-verification-skill" and args "scoped", and follow its Scoped pass.
Target skill: <folder from the block>
Diff: <the briefing's diff commands, verbatim, and its untracked files>; fixes made since are in the working tree<, or stack: the fix commits>
What the change is for: <the briefing's Intent>
Commit: <"yes, in <repo>" when the block says to commit edits there, else "no">
```

It decides for itself whether the change needs any upkeep. Go on to overlay upkeep without waiting. When it returns, print one line, `Verify skill: <its return line>`, and list any app defect it found; fix none of them in this run.

Skip the dispatch, with that reason on the `Verify skill:` line, when the run stopped early (a red verify, a rebase conflict) or a stack's top layer is not the one checked out: the working tree is then not the change being documented.

## 9. Overlay upkeep

The overlay steers every later run, so a run that proves it wrong or incomplete fixes it. Through the run, collect overlay drift: each item a fact this run established, with its evidence, never a guess.

- **Verify.** The resolved command is wrong for this repo, or died for resources with no fallback listed.
- **Environment.** An environment failure no `env_failure` pattern matched.
- **Project knowledge.** A finding refuted or dismissed because of a rule, deploy fact, or business risk the overlay leaves out, including what the user answered in this run ("deploy-order skew is intended").
- **Stale lines.** A path, tool, module, or probe the overlay names that the code or a failed call contradicts.

With no drift, skip this step. Otherwise ask one `AskUserQuestion` (multi-select), one option per edit, each naming the line to add, change, or remove and its evidence. Apply the chosen edits to the overlay file with Edit, in the format [overlay.md](overlay.md) defines, and tell the user it is theirs to commit. In a headless run, list the proposed edits under `### Overlay` in the report and leave the file as it is. With no overlay, list the drift under `### Overlay` as what a setup would capture.

## Gotchas

- **Scope block saved to a file.** A large block arrives as a saved-output path instead of inline. Read that file in full before step 1: it is the block, and everything above that calls it authoritative applies to it.
- **Nothing in scope.** Print "No changes to review" and stop; never review recent commits on your own. Under `unstaged`, staged-only work is a real result: say so and offer `/vet` with no scope.
- **Unknown argument.** The block stops on it. Ask what the user meant; never guess a scope.
- **A repo filter hides a cross-repo defect.** Report a finding whose failure path runs through an excluded repo with that caveat, and offer an unfiltered run when the change is genuinely cross-repo.
- **Base warnings** (no merge-base, a stale local trunk the script routed around) go into the report's scope line.
- **A file the diff does not touch is not excluded.** A stale doc, a missed sibling, or a broken consumer there is fallout and is fixed with the rest. Only what the scope block marks OUT of scope is presented and left alone.
- **Every finding graded high** from one reviewer, several of them speculative, is miscalibration: say so in the report.
