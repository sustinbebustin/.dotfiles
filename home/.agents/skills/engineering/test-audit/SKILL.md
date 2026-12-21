---
name: test-audit
description: "Writing/changing/reviewing/sweeping tests: reject duplicate or implementation-coupled proof; remove test-only production seams."
metadata:
  author: openclaw
---

# Test Audit

- Review-only: report findings. With edit authority, remove low-value tests by owner, not by quota.
- Multi-batch audits and whole-subsystem campaigns: run through `/test-audit-stack`,
  which applies these rules one batch per stacked PR.

## Authoring gate

A new function alone needs no new test. Name a credible failure existing coverage misses. Extend an existing test first. Skip runtime assertions that only repeat a type guarantee.

If a helper passes with a broken caller, test the caller. If a test needs many internal mocks, try the next public interface or reconsider the design before adding scaffolding. Avoid test-only exports, flags, wrappers and injection hooks.

- Follow the repo's testing guide when `CLAUDE.md` / `AGENTS.md` names one.
- Regressions must fail pre-fix for intended reason, pass after repair; report
  unavailable baseline proof.
- If a refactor breaks a test, check for a real behavior change first. If the contract still holds, fix the test rather than preserving the old implementation.

## Junk patterns

Reject assertions that copy the subject, mocks or fixtures that supply the result, implementation coupling, duplicate proof and test-only seams. Check names and negative controls against the intended behavior. For audits use the [full checklist](references/audit.md#junk-patterns).

## Retention bar

- Keep independent API, SDK, protocol, config, migration, storage, security,
  platform, default, prompt, generated-language, package, release,
  architecture, observable-ordering contracts. Static/slow is not disposable.
- Source inspection must survive identifier-only refactors and guard independent
  user-facing contract.
- Baseline failures may be bugs to repair, not tests to delete.

## Audit and validation

- Before audit edit: read [candidate evidence and workflow](references/audit.md#candidate-evidence);
  inspect full owners/callers/history; record remaining proof before deletion.
- Delete obsolete production seams with their tests.
- Take test, typecheck, lint, format commands from the repo's `CLAUDE.md`,
  README, or package scripts; stop any test watcher before editing; run
  owner/sibling proof + changed-path gates; then `/code-review`.
- Report causes, retained contracts, proof/cost, production versus test LOC,
  follow-ups. Branching, PRs, and landing belong to the orchestrator, not this skill.
