---
name: how
description: "Use for \"how does X work\", code walkthroughs before changing something, and placement / ownership / layering questions (\"where should this live\", \"which package owns this\", \"is this the right layer\"). Explains subsystem architecture, runtime flow, onboarding mental models. Use why for motivation."
metadata:
  author: cursor
---

# How

Explore the codebase to answer "how does X work?" questions.

If the scope is ambiguous, state your interpretation and explore. The user can redirect.

## 1. Explore

Dispatch one `scoutmaster` subagent with the user's question. Ask it to map the code involved: entry points, the main types and modules, how control and data flow between them, and where the config and tests live.

## 2. Explain

Read the spans its report names, then write an architectural explanation that a senior engineer unfamiliar with this area could read and walk away with a solid mental model. They should understand the architecture well enough to start working in it confidently. Make no file edits.
