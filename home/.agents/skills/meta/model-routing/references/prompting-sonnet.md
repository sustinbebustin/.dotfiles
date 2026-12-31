# Prompting Sonnet 5.6

Sonnet 5.6 is fast and capable on well-scoped work, and more thorough than Sonnet 5.5: about 10% dearer at Claude Code defaults, while at low it costs less than at medium and often still beats 5.5. It checks its work less at lower effort. Run existing prompts first, then add text only for a behavior you see. Cross-model rules and shared snippets are in [SKILL.md](../SKILL.md). Source: [Prompting Claude Sonnet 5.6](https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-sonnet-5-6).

## Faster replies

Thinking can't be turned off. To cut it, run at low and end the system prompt with:

```text
Use absolutely minimal thinking, however long or hard the request is. Go on instinct and reply immediately. Even one line of thinking is a noticeable delay. The one exception is arithmetic that takes several steps: always work that out in your thinking, using only numbers. Your reply should still be complete. If you're missing information, look it up before you reply.
```

Thinking tokens fell by more than half on chat and coding, with less thorough replies and some loss on long logic problems and strict formats. For an agent that must search its memory first, use this instead, and end each user message with `<app_note>If you're missing information, look it up before you reply.</app_note>`:

```text
Please use as few output tokens as you can, including in your thinking and tool calls. You should still look up whatever you need and finish the whole task. Keep your messages short, but always include the details the user asked for and tell them about any deadlines or problems.
```

To show something before the tools finish, put this line directly before either snippet:

```text
Before your first tool call, say one short sentence so that the user knows what you're looking for.
```

Even at low it can answer more slowly than Sonnet 5.5 did with thinking off. If live chat is still too slow, test Haiku 5.5.

## Questions and unrequested changes

If it stops to ask too often, end the system prompt with:

```text
Finish the whole task before you reply. If a detail is unclear, choose the most sensible option, keep going, and say what you chose. Only stop to ask before a step that is risky or hard to undo and that the user hasn't approved.
```

It then guesses more and makes more unrequested edits. To limit those, add directly after it:

```text
Make the smallest change that fully does what the user asked. If they only ask a question, answer it without changing anything. If you think another change or a message to someone else would help, suggest it instead of doing it.
```

Together they work well on office tasks and less on coding, and it sometimes skips small fixes the user wanted.

## Long web research

It can make many searches for one question and, mostly at max, search until the context overflows. Lower the effort, or add to a long system prompt:

```text
Search results are long and your context window is limited. Run only a few searches at a time, and write your answer once each part of the question has a good source, instead of re-checking facts you already have.
```

Web calls and input tokens fell by 30% or more. When it stops too early on a hard-to-find answer, raise effort and remove any time limit from the prompt.

## Computer-use pauses

Only when the application responds at once and the tool takes several actions per call:

```text
Put every action you can predict into one call. The application responds at once, so don't wait; a screenshot comes back after each call.
```

## Webpage edits

When it checks page edits for too long. Not for spreadsheets or contracts, where similar wording caused more errors:

```text
When the user asks you to change an existing web page, publish as soon as the edit is written, before any test or screenshot, because the user is waiting and sees nothing until then. Never put a test in the same command as the edit. Don't check simple rephrasing or recoloring. After publishing any other change, run one check of only what changed, under 15 seconds, and publish again only if something is broken, wrong, or unreadable. Test earlier or more only for high-stakes work, or if the user asks or says something is broken.
```

The wait to see an edit fell 40-50%; about 1 edit in 10 was published more than once.

## Progress updates and final reports

It can make many tool calls before it says anything. Add the plan-first snippet from SKILL.md, but leave it out of chat, where it plans even for basic questions.

When its reports leave out details that matter, end the system prompt with:

```text
When you report on your work, mention every change you made and anything important that failed, that you assumed, or that you didn't read or test. Only state as fact what your tool results show. Leave out routine steps.
```

Reports ran 20-25% longer.

## Memory and long tasks

With a memory tool it may act several times before saving a note, then repeat those actions after an interruption:

```text
After each action that changes something, and before your next tool call, save to memory what you did and the exact result it returned, including any ID. When you resume, don't repeat an action that your notes list as done.
```

On very long tasks it can fill the context window and stop without a final message. Use compaction rather than clearing old thinking and tool results, which can cost several times as much. The default summary keeps just under 80% of file paths; for a coding agent, use this summarization prompt and keep its wording:

```text
Summarize this session so the assistant can pick up where it left off. Keep every file path, directory, and file name mentioned so far verbatim, along with what was done or decided for each. If your system instructions contain a value that the user isn't allowed to see, write [hidden] in its place and keep the instruction. Keep any details the user shared. Also record what you searched for, opened, ran, skipped or changed that the user might later ask about, including results that came to nothing. Don't call tools, and respond with only the summary.
```

Summaries can copy confidential details from the system prompt, so don't show them to end users.

## System prompt and formatting rules

It sometimes drops a format or persona rule when a user tells it to. Add the hold-the-rules snippet from SKILL.md, and keep rules in the system prompt rather than the first user message.

It follows formatting instructions very closely, so a "minimize Markdown" rule from an earlier model can remove lists entirely. A rule such as "use no tags, footnotes or markup" can also suppress citations; remove it, or add directly after it:

```text
This rule is about the text the user reads. Still cite the documents with the citation format you were given.
```

## Refusals

Categories: `cyber`, `bio`, `cryptanalysis` (some benign math included), `frontier_llm`, `reasoning_extraction`, `general_harms` (benign work can trip it). Default server-side fallback retries `bio` and `cryptanalysis` on Sonnet 5.5, `cyber` and `frontier_llm` on Sonnet 5; the other two have none.

## API harness notes

- `thinking: {"type": "between_tools"}` returns a 400; adaptive is the only mode. Requests that set no effort run at medium, where Sonnet 5.5 ran at high.
- Changing the system prompt, tools, or an earlier message mid-conversation can fail the prefix check with a 400. Put new instructions in a new message.
- Thinking counts toward `max_tokens`: at max it can use up the limit and leave an empty answer, and long coding tasks sometimes do so at high and xhigh. Check for empty replies.
- When you remove a tool, use a `tool_removal` block (beta), and include "Don't call a tool from earlier in the conversation that is no longer available." from the first request.
- For a calculation where only the result is wanted, put instructions or reference text before the question in the same user message; a system message right after it can lead to a wrong answer.
- With structured outputs or strict tools, most keywords outside JSON Schema (such as `nullable`) return a 400, and a mismatch can end with `stop_reason: "schema_enforcement_failed"`.
- Computer use needs the `computer_toolset_20260801` toolset, and the advisor tool rejects Sonnet 5.5 as the advisor.
