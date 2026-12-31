# Model costs and evidence

Prices and the cost-per-task evidence behind the picks in [SKILL.md](../SKILL.md). Each figure names who measured it: Anthropic labels its own evals directional, and vendors run their benchmarks in their own harness. Re-verify prices and defaults against the docs in Sources before quoting them.

## Prices

| Model | Input / output per MTok | Cache read per MTok | Latency |
| --- | --- | --- | --- |
| Fable 5.2 | $8 / $40 | $0.20 (2.5% of input) | Moderate |
| Opus 5.6 | $4 / $20 | $0.20 (5%) | Moderate |
| Sonnet 5.6 | $2 / $10 | $0.10 (5%) | Fast |
| Haiku 5.5 | $0.10 / $0.50 for prompts up to 100K tokens; $0.50 / $2.50 above | $0.01 up to 100K; $0.05 above (10%) | Fastest |

All four have a 1M-token context window and 128K max output. Cache writes are 1.25x input (5-minute TTL) and 2x (1-hour). Fast mode gives up to 2.5x output speed at 2x price. On the Anthropic API it covers Fable 5.2 and Opus 5.5 but not Opus 5.6, which has it only on Google Cloud. With fast mode on, Claude Code starts new sessions on Opus 5.5.

- Fable 5.2 and Opus 5.6 share the $0.20 cache read, so on a long cache-heavy run the gap between them is uncached input and output, where Fable costs 2x.
- A cache read on Opus 5.6 costs about $0.03 per turn at 150K tokens of context and about $0.004 at 20K. A lean main context matters more the bigger the main model.
- Haiku 5.5 is the only model whose price varies with prompt length. On short prompts its input costs a twentieth of Sonnet 5.6's; when every call needs a long prompt, compare the two per finished task.

`tune-harness`'s `usage.py` prices each request at its model's base and cache-read rates (`MODEL_RATES`, relative to Opus's $4/MTok input); keep that table in step with this one. `--prices` overrides a ratio for every model.

Claude Code runs the same models and effort levels as the API; only the Fable 5.2 effort default differs (medium instead of high). A subscription changes only usage per dollar (a fully used $200 Max plan is roughly $8,000/month at API prices), so API-price cost per task is still the measure.

## Evidence

Score and cost per attempt. FrontierCode is Cognition's, published in Anthropic's launch post; the Artificial Analysis (AA) index is independent and covers general work, not only code; CursorBench is Cursor's.

| Setting | FrontierCode 2.0 | AA index v5.1.1 | CursorBench 4.1 |
| --- | --- | --- | --- |
| Opus 5.6 low | 56.2%, $1.28 | 58.7, $1.44 | 58.9%, $2.27 |
| Opus 5.6 medium | 56.0%, $1.35 | 58.9, $1.62 | 58.6%, $2.56 |
| Opus 5.6 high | 55.7%, $1.82 | 61.2, $2.20 | 61.0%, $3.25 |
| Opus 5.6 xhigh | 57.6%, $3.12 | 62.1, $3.48 | 60.9%, $4.62 |
| Opus 5.6 max | 56.0%, $12.68 | 65.2, $11.54 | 63.9%, $15.62 |
| Sonnet 5.6 low | 42.1%, $0.48 | 45.9, $0.56 | 48.5%, $0.72 |
| Sonnet 5.6 medium | 46.6%, $0.59 | 49.1, $0.74 | 51.1%, $0.92 |
| Sonnet 5.6 high | 49.5%, $0.96 | 54.2, $1.42 | 53.7%, $1.57 |
| Sonnet 5.6 xhigh | 52.1%, $1.61 | 57.4, $2.84 | 57.0%, $2.57 |
| Sonnet 5.6 max | 52.0%, $3.79 | 59.3, $7.96 | 58.9%, $6.24 |
| Fable 5.2 low | 35.3%, $2.10 | 50.6, $3.74 | 53.4%, $4.26 |
| Fable 5.2 medium | 38.8%, $2.48 | 53.6, $4.57 | 54.2%, $5.01 |
| Fable 5.2 high | 46.2%, $6.72 | 58.1, $11.00 | 56.5%, $10.51 |
| Haiku 5.5 medium | - | 22.1, $0.46 | 34.2%, $0.17 |
| Haiku 5.5 high | - | 26.3, $0.84 | 37.5%, $0.31 |
| Haiku 5.5 xhigh | - | 31.2, $1.33 | 45.2%, $0.56 |

The picks these decide:

- Migrations, architecture, and deep research moved from Fable 5.2 to Opus 5.6: Opus at high beats Fable at high on all three for 20 to 31 percent of the cost. The old basis, Fable at high matching Opus 5.5 at max for half the cost, is gone. At max the gap narrows: AA's own FrontierCode run has Opus at 51% and Fable at 49%.
- Vals (independent, 20 benchmarks) agrees at high: Fable 5.2 70.4% at $17.93 per test, Opus 5.6 70.0% at $10.98, Sonnet 5.6 68.3% at $6.10. On code migration Opus scored 85.7%, Sonnet 84.5%, Fable 83.3%.
- Vals conflicts on where to start: it would start on Sonnet 5.6 at high, since Opus at low costs more ($9.44, 69.4%), and use Opus when low effort is needed (Sonnet at low drops to 62.6%). FrontierCode, AA, and CursorBench put Opus at low 5 to 7 points above Sonnet at high, for 1 to 45 percent more. The table keeps Opus on the main thread and allows Sonnet at high for checkable work.
- Max: Vals measured 2.5 to 2.9x the cost of high for no better index score, and lower code-migration scores from hitting the time limit (Opus 68.2%). It did rescue one task that high failed in all three runs.
- Haiku 5.5 at xhigh: CursorBench has it 3 points under Sonnet 5.6 at low for less money; AA has it far behind for more than twice the cost. The skill follows AA, because Haiku roles are not mainly coding.
- Practitioner report (the user's own, made on the 5.5 models and not yet repeated on 5.6): Sonnet 5.5 at high or above costs more per task than Opus 5.5 at medium. On 5.6 the benchmarks still agree at xhigh, but at high Sonnet costs less than Opus at medium in all three columns, and in Vals less than Opus at low. The routing table therefore allows Sonnet 5.6 at high and stops there; the user's own runs should settle it.

By role:

- Code review, two vendors in their own harnesses. Macroscope (recall / precision / cost): Sonnet 5.6 medium 74.3 / 89.3 / $0.50, high 78.0 / 90.0 / $0.75; Opus 5.6 medium 72.2 / 91.3 / $0.88, high 74.5 / 91.8 / $1.27; Fable 5.2 high 66.9 / 87.9 / $3.01. CodeRabbit (known issues caught, no costs): Opus 5.6 73.0 / 73.8 / 75.5 / 74.3% from low to xhigh, Sonnet 5.6 70.3 / 70.3 / 70.3 / 71.6%.
- Their conflict: Macroscope finds more effort raises recall at steady precision; CodeRabbit finds recall nearly flat, with more comments and lower precision. CodeRabbit also puts Opus 5.6 precision at high at 38.5% against 54.7% for Opus 5.5.
- One developer's comparison on a 16-file PR (not fully blind) found that Opus 5.6 at high missed cross-app effects that Opus 5.5 at high caught, and they moved reviews back to 5.5. Tell the reviewer to open callers and dependent apps.
- Strict rules (Vals): on a claims task with a written checklist, Opus 5.6 passed all nine runs and Sonnet 5.6 failed eight, approving claims it had itself flagged. Both models sometimes name the real problem in the closing note and submit the wrong answer, so read that note.
- Hard terminal work (Vals, Terminal-Bench 4.1): Sonnet 5.6 at low passed 94 of 198 runs, Opus 5.6 at low 128.
- Building an app from a prompt (Vals, Vibe Code Bench at high): Sonnet 5.6 beat Opus 5.6, 83.3 vs 80.5 and 49.1 vs 39.6.
- Bugs reported with screenshots (Vals, SWE-bench Multimodal): a regression. Opus 5.5 70.2%, Opus 5.6 61.7%, Sonnet 5.6 50.0%.
- Knowledge work: both 5.6 models score below their 5.5 versions on AA-Briefcase (Opus 1758 vs 1789 Elo, Sonnet 1732 vs 1804).
- Computer use (Vals, CUA-bench Work): Opus 5.6 45.0%, Sonnet 5.6 42.1%, within error, at 1.9x the cost. Dense-visual evidence is Anthropic's own.
- Planner and executor (one exploratory community run, 157 small Python tasks): Opus 5.6 high over Sonnet 5.6 medium 62.0% at $0.43, Fable 5.2 medium over Sonnet 60.1% at $0.45, Opus alone 60.3% at $0.46; none clearly different. Opus over Haiku 5.5 medium reached 64.7% at $0.31 in a single trial: worth testing, not yet a default.
- Leading agents: Fable 5.2 for large teams and days of unattended work rests on Anthropic's recommendation alone.

Blocked runs, from Vals:

| Work | Opus 5.6 | Sonnet 5.6 | Fable 5.2 |
| --- | --- | --- | --- |
| Terminal-Bench 4.1, all tasks | 26 of 198 | 12 of 198 | 17 of 198 |
| Its systems and security runs | 1 of 9 | 0 of 9 | 8 of 9 |
| Its LLM-training runs | 9 of 9 | 0 of 9 | 0 of 9 |
| BioMysteryBench | 41 of 270 | 60 of 270 | 3 of 270 |

All three were blocked on breaking ciphers. In Claude Code a flagged request re-runs on an older model and the session stays there: cyber on Opus 4.8 (from Opus and Fable) or Sonnet 5 (from Sonnet), biology on Opus 5 or Sonnet 5.5, cryptanalysis on the previous version of the same model.

Measured on the 5.5 models by Anthropic, with no 5.6 figures yet:

- On its SWE-bench Pro subset, Opus 5.5 at low with failures re-run at high solved ~97% at ~$0.17 per solved task, against 95.3% at $0.29 for high alone. This is the basis for the low-then-high policy.
- Delegation: on a defect search over ~22M tokens of source, an Opus 5.5 lead over up to 25 parallel Sonnet 5.5 workers cost about a third less than Opus 5.5 alone at default effort, at about the same score. Fable 5.2 as the lead cost 19% more for about the same score.
- Deep research: on DeepResearch Bench II, Fable 5.2 cost 2.9x as much as Opus 5.5 and scored 1.9 points lower.
- Advisor tool: an Opus 5.5 executor at high with a Fable 5.1 advisor gained 1.7 points for about 2.1x the money, which is run-to-run noise.
- GPQA Diamond: Haiku 5.5 85% vs Opus 5.5 91%, at about 1/20th the cost per question.
- The hardest tasks carry most of the spend: on one 20-problem search benchmark, two problems carried 43% of it. Price the hardest tasks in a comparison, not only the typical ones.

Thin spots: Opus 5.6 and Sonnet 5.6 are days old, so most of this is one run by one party. There is no independent data on writing or classification quality, architecture planning, deep research on 5.6, large agent teams, or runs of a day or more. Proposals in those areas, and any move of existing reviewers to Sonnet, need the user's own before/after runs.

## Sources

- https://www.anthropic.com/claude-opus-5-6-and-sonnet-5-6
- https://claude.dev/blog/getting-the-most-out-of-opus-5-6/
- https://claude.dev/blog/which-claude-model-should-you-build-with/ (still the 5.5 lineup)
- https://platform.claude.com/docs/en/about-claude/pricing
- https://platform.claude.com/docs/en/build-with-claude/fast-mode
- https://platform.claude.com/docs/en/build-with-claude/preserved-thinking
- https://platform.claude.com/docs/en/models/overview
- https://platform.claude.com/docs/en/build-with-claude/effort
- https://platform.claude.com/docs/en/about-claude/models/choosing-a-model
- https://platform.claude.com/docs/en/about-claude/models/optimizing-for-cost-and-intelligence
- https://code.claude.com/docs/en/model-config
- https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-fable-5-2
- https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-opus-5-6
- https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-sonnet-5-6
- https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-haiku-5-5
- https://artificialanalysis.ai/articles/claude-opus-5-6-and-sonnet-5-6 (per-effort figures are on the model pages, such as https://artificialanalysis.ai/models/claude-opus-5-6)
- https://www.vals.ai/research/claude-opus-sonnet-5-6-evaluation
- https://cursor.com/cursorbench
- https://macroscope.com/benchmark
- https://www.coderabbit.ai/blog/claude-opus-sonnet-5-6-code-review
- https://mwolson.org/blog/2026-12-21-claude-opus-5-6-code-reviews-vs-5-5/
- https://github.com/josemanosalvas/orchestrator-bench/issues/49
