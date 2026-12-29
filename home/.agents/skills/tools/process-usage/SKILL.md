---
name: process-usage
description: Process usage report -- what is using the CPU, RAM, swap, and GPU right now, by process and by program.
argument-hint: "[sample-seconds]"
disable-model-invocation: true
allowed-tools: Bash(uv run ${CLAUDE_SKILL_DIR}/scripts/process_usage.py), Bash(uv run ${CLAUDE_SKILL_DIR}/scripts/process_usage.py *)
metadata:
  author: sustinbebustin
---

# Process usage

Run the report:

```bash
uv run ${CLAUDE_SKILL_DIR}/scripts/process_usage.py $ARGUMENTS
```

Reply with the markdown it printed, exactly as printed. Add no intro and no commentary. If it printed an error, relay the error and stop.

The report is read-only. Stop a process only when the user names it, and first check that its PID still belongs to the program in the report: PIDs are reused.
