# Model And Effort

How the `model` and `effort` fields work for a subagent. Which model and effort a given role should get, with prices and the evidence behind each pick, lives in the `model-routing` skill; invoke it before choosing either field.

## The `model` Field

Controls which AI model the subagent uses.

| Value | Resolves to |
| --- | --- |
| `haiku` | Haiku 5.5: fastest and cheapest; search, classification, extraction, routing subagents. |
| `sonnet` | Sonnet 5.6: fast; well-scoped coding, code review, and latency-bound loops, at low to high effort. |
| `opus` | Opus 5.6: the default for most roles, including implementation, migrations, and deep research. |
| `fable` | Fable 5.2 (alias as of v2.1.321; Fable 5 in Claude apps gateway sessions): leading large agent teams and unattended runs of a day or more. |
| `claude-opus-4-8` | Pin a specific model ID. Same values as `--model` flag. |
| `inherit` | Use the same model as the main conversation. |

Omitting `model` is not the same as `inherit`: it falls through to `CLAUDE_CODE_SUBAGENT_MODEL` before the main conversation's model (see below).

## Resolution Order

When Claude invokes a subagent, the model resolves in this order:

1. Per-invocation `model` parameter passed by the caller
2. The subagent's `model` frontmatter, where `inherit` selects the main conversation's model
3. `CLAUDE_CODE_SUBAGENT_MODEL` environment variable, if set to an alias or model ID
4. Main conversation's model

Before v2.1.251 the env var came first and overrode both the per-invocation parameter and the frontmatter, `model: inherit` included.

The env var is a default, so it only catches subagents that assign no model of their own. To force one model onto every subagent, teammate, and workflow agent — ignoring per-spawn and definition overrides — also set `CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1` (v2.1.257+):

```json
{
  "env": {
    "CLAUDE_CODE_SUBAGENT_MODEL": "haiku",
    "CLAUDE_CODE_SUBAGENT_MODEL_FORCE": "1"
  }
}
```

Setting only `CLAUDE_CODE_SUBAGENT_MODEL_FORCE` puts every subagent on the main conversation's model. Two exceptions stay on the main model regardless: a fork, and a `context: fork` skill with `model: inherit`. Run `/tasks` while a subagent is live to see the model it resolved to.

A value your organization's `availableModels` allowlist blocks is substituted: a blocked family alias resolves to the newest permitted version of that family, anything else falls back to the inherited model.

## When To Pin A Model

Pin (instead of `inherit`) when the subagent's role has a fixed reasoning requirement, so it behaves the same whoever calls it: a search or extraction worker on `haiku`, a debugger on `opus`. Inherit when the subagent is a generic helper whose reasoning depth should match the parent.

## The `effort` Field

Controls how hard the model thinks. Overrides the session effort while the subagent is active. Resets when the subagent finishes.

```yaml
effort: low
```

Options: `low`, `medium`, `high`, `xhigh`, `max`. Available levels depend on the model:

- Opus 5.6, Sonnet 5.6, Opus 5.5, Sonnet 5.5, Haiku 5.5, Fable 5.2, Fable 5.1, Opus 5, Sonnet 5, Opus 4.8, Opus 4.7, Fable 5: all five levels
- Opus 4.6, Sonnet 4.6: `low`, `medium`, `high`, `max` — no `xhigh`

A level the model doesn't support falls back to the highest supported level at or below it (`xhigh` runs as `high` on Opus 4.6). A `maxEffortLevel` cap in settings, global or per model under `modelSettings`, lowers the ceiling the same way (v2.1.267+).

Claude can also pass a per-invocation `effort` on the Agent tool (v2.1.292+); it persists when the subagent is resumed. The `CLAUDE_CODE_EFFORT_LEVEL` environment variable beats both frontmatter and the per-call value.

With no `effort` set anywhere, a subagent's level resolves in this order: `CLAUDE_CODE_EFFORT_LEVEL`, the spawning agent's or turn's effort, `CLAUDE_CODE_SUBAGENT_EFFORT` (v2.1.316+), then the session level. The session level applies only when the subagent runs on the same model; a subagent or teammate on a different model uses that model's saved or default effort (v2.1.317+).

Omitting `effort` uses the model's default: medium on Opus 5.6, Sonnet 5.6, and Haiku 5.5; Fable 5.2 runs at medium in Claude Code and high on the API. Tune effort before switching models: it often recovers the same savings. Don't pair `sonnet` with `xhigh` or `max`; a role that needs more than `high` scores better for the same money or less as `opus` at `medium`.

## Cost Awareness

Subagents start fresh. They don't inherit the parent's prompt cache, so each dispatch pays its own cache write. Compare models per completed task, not per token: a cheaper model that burns more tokens or turns can cost more overall.

For agent teams (multiple long-lived sessions), token costs scale linearly with active members. See [agent team token costs](https://code.claude.com/docs/en/costs#agent-team-token-costs).
