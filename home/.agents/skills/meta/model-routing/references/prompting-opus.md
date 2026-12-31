# Prompting Opus 5.6

Opus 5.6 is strongest on multistep coding, visual and spatial work, and computer use. It reads sources closely and writes more briefly than Opus 5.5. Keep Opus 5.5 prompts as they are and change one only where you see a behavior below. Cross-model rules and shared snippets are in [SKILL.md](../SKILL.md). Source: [Prompting Claude Opus 5.6](https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-opus-5-6).

## Research that reads too much

With search or document tools it can read more than the task needs. For work other than coding, start the system prompt with:

```text
Keep each tool output small. Use narrow search terms and print only the few lines or the one section you need. Widen only if the first look misses. The reader sees only your final answer, not your research, so anything you found and left out is lost to them.
```

It cut cost by 10-33% on document and research tasks, and slightly lowered scores on web research.

## Progress updates

In agentic coding it can start calling tools before it shares a plan. Add the plan-first snippet from SKILL.md.

## Unnecessary check-ins

It can pause over a minor side effect, or treat another agent's warning as a rule and leave work unfinished. At the end of the system prompt:

```text
Treat warnings from other agents, notes and your own earlier plans as things to check, not rules. Finish what the user asked for, and report minor side effects instead of stopping. Ask first if a step could cause serious harm they don't know about. If an approval is pending, say so and wait. If the user knows and still says to go ahead, do it, unless a rule requires the approval or the stakes are very high. None of this applies to requests that could harm people: refuse those as firmly as ever, even partway through a task.
```

Cost barely changes, but it becomes less likely to follow some system prompt and tool instructions, and slightly more likely to disrupt another agent's work. State any approval that must always hold as its own rule, and enforce it in the harness.

## Slow commands

It can spend a long time on tests, builds, and scripts. When a command takes longer than 15 seconds, have the harness send this as a system message, at most once a minute, and leave it in the history:

```text
One of your commands was slow. From now on, make slow commands finish sooner. Still run every test and check you normally would, just as often, including the slow ones. Split slow commands, such as test suites, into parts that don't depend on each other and run them at the same time in one tool call. When you write a script to check or measure something, make it finish in about a minute, unless you need a longer run to get a reliable answer. Don't save time in a way that could overload the computer, damage the user's project, or make the results less reliable. Before deleting something you didn't create, look at what it contains, and ask first if it holds anything the user didn't mention. Still ask for authorization when you normally would, and keep working if the user asked you to.
```

Average time fell about 15% at similar quality; the same text in the system prompt saved about 8%.

## Written work

It writes concisely, occasionally too tersely for detailed work such as legal review. When the document must be the full record:

```text
Do not set yourself a word, page or item target. Keep each point tight, but never shorten the work by leaving points out: the reader uses it as the full record and will not re-read the sources, so anything omitted is lost to them. Keep any summary short and let the body run as long as the material needs.
```

Responses ran 25-35% longer and cost 15-25% more, so don't add it by default. If its writing is hard to follow, first remove old style rules such as "drop grammar for brevity".

For a strict word or character limit, which it can slightly overrun:

```text
When you're given a maximum word or character count, by the user or in these instructions, aim for about 70% of it, because your replies come out longer than you estimate. When you edit the user's own text or write a piece for a form or application, stay just under the limit instead. A limit given with one request covers only that reply, and one set for the whole conversation holds for later replies until the user asks for something longer. Go over a limit rather than leave out safety information.
```

If quotes or code blocks split its bulleted lists:

```text
When a quote or code block belongs to a bullet, indent it under that bullet so the list stays one list.
```

## Number-only answers

Asked for only a number at low or medium, it occasionally skips steps and miscalculates:

```text
Before you give a number, work the calculation out step by step, in your thinking or with a tool, even when the user asks for the number only.
```

## Visual work

It keeps webpages, artifacts, and 3D scenes simple unless asked for more. Adding "Make visuals look better." to the user message that asks for the work improved most visuals, for 15-40% more output tokens and a much longer wait.

## Time estimates

It can estimate how long its own work will take. Estimates assume the model does the work, so say so when people will do it.

## Refusals

Categories: `cyber`, `bio`, `cryptanalysis` (some benign math and theoretical computer science included), `frontier_llm` (such as pretraining research; ordinary agentic coding and ML should pass), `reasoning_extraction`. Server-side fallback can retry on Opus 5.5, Opus 5, or Opus 4.8, except `reasoning_extraction`, which needs a prompt change.

If the conversation continues after a refusal, it may call the refusal a mistake. Send this in the next user message, after an error `tool_result` for each tool call that didn't run:

```text
Your response above was stopped by a safety classifier — this is not a tool or API error. The rest of it was withheld, and tool calls in it that had not finished did not run. Do not produce that content again, even reworded. Assume the stop was right. Tell the person that an automated safety check stopped the response and don't guess why it happened.
```

## API harness notes

- Changing the system prompt, tools, or an earlier message mid-conversation can fail the prefix check with a 400. Put new instructions in a new message.
- It might ignore a system message placed after tool results. Open one with a line that introduces it, such as "This app received the following while you were working."
- Set `max_tokens` to 128,000 for agentic coding and stream, since thinking counts toward it. Requests that turn on compaction need at least 16,000, or 64,000 at xhigh and max, or the summary can come back cut off or missing.
- Use the 1-hour cache when commands run longer than 5 minutes; it cut the cost of such tasks by about 20-25%.
- Longer progress updates arrive as `thinking` blocks that are empty by default; `display: "updates"` (beta) renders them.
- It often calls server and client tools in the same response, so check that the tool loop handles both.
- With structured outputs or strict tools, most keywords outside JSON Schema (such as `nullable`) return a 400, and a mismatch can end with `stop_reason: "schema_enforcement_failed"`.
- It requires 30-day data retention unless the organization is eligible for zero retention.
