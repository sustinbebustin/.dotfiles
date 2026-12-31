# Prompting Haiku 5.5

Haiku 5.5 is the cheapest and fastest model, strongest on short prompts with checkable output; long system prompts and low effort are where it slips. Haiku 4.5 prompts carry over well. Cross-model rules and shared snippets are in [SKILL.md](../SKILL.md). Source: [Prompting Claude Haiku 5.5](https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-haiku-5-5).

## Search

With any search tool, give it today's date in the system prompt or the tool description, rendered once at conversation start:

```text
The current date is {{current_date}}.
```

With a long system prompt or at low effort, add this directly after the date (skip it for a short prompt, where the date alone suffices):

```text
Your training data ends well before today's date. Records, office holders, prices, versions, rules, and anything "latest" may have changed since then, so search for those before you answer, even when you feel sure. Facts that can't change need no search. When the answer depends on where the user is, put the user's country or region in the search query.
```

It raised searches on changed facts and added needless ones on only 0-3% of prompts. A blanket "search for any present-day factual question" made it search half the prompts that needed none, with no accuracy gain.

## Early stops in long agent prompts

With a long coding-agent system prompt at low effort, it sometimes stops early and hands the task back. Add this, or raise effort to medium, which roughly halved early stops but more than doubled output tokens:

```text
Keep working until everything the user asked for is done, and only stop to ask when you can't go on without the user or before a risky step.
When the work the user asked for is done and checked, stop and report. Don't add new features, docs, or refactors that weren't asked for. If you think one would help, mention it at the end instead of doing it.
```

## Verification

At low and medium it sometimes reports a code change done without a check. This made it check more often and score higher, at the cost of more tokens:

```text
When you change code that can be run, built, or type-checked, run a real check that exercises the change before reporting it done: the project's tests, type-checker, or build, or the changed command itself. A syntax-only check, or a check command that failed to start, does not count; if all that is missing is the project's declared dependencies, install them with its own package manager and lockfile (for example, npm install or pip install -r requirements.txt), never through sudo or the system package manager, unless told not to. Only if no real check can run here, say which one you did not run and why instead of reporting the change as done.
```

## Chatbot adherence

As a chatbot or support assistant it can drift from its system prompt under pressure. Add the hold-the-rules snippet from SKILL.md alongside other injection defenses, and run at high where instruction following matters most.

## JSON with tools

With thinking off and structured output requested, it may skip a tool call it needs. Use adaptive thinking, drop `output_config.format` from requests where it must call a tool, or force the call with `tool_choice`. If thinking must stay off:

```text
The JSON output format applies to your final answer only. When you need a tool, call it first, with no text before the call, and write the JSON once you have the results.
```

## Reasoning in user-facing text

Reasoning-like text in the visible reply shows up with thinking off or at low effort. Switch to adaptive thinking at medium.

## Refusals

Categories: `cyber`, `bio`, `frontier_llm`, `reasoning_extraction`, `general_harms`; benign work can trip `cyber` and `general_harms`. There is no server-side fallback, and resending the same request usually refuses again: handle `stop_reason: "refusal"` in the client.

## API harness notes

- Effort replaces `budget_tokens`, which returns a 400. Thinking is on by default and counts toward `max_tokens` (up to 128,000); it can be disabled at high and below.
- At xhigh in multi-turn chat it sometimes puts the whole answer in its thinking and ends with no visible text. Check for empty replies.
- Mid-turn user messages: never inside a `tool_result`; append them as a text block after the last `tool_result`, with harness notices in a separate system message.
- From Haiku 4.5: drop non-default `temperature`, `top_p`, and `top_k`, and end `messages` with a user turn; each otherwise returns a 400.
- Prompts over 100K tokens bill at 5x the short-prompt rate.
