# Delete

Input: one or more skill names, and optional `--project`.

The user naming a skill to delete is the approval. Confirm with AskUserQuestion only when git couldn't restore the folder: `git status --porcelain --ignored -- <folder>` prints anything (modified, untracked or ignored files), or the folder isn't in a git repo. Show the folder and what would be lost.

- **`--project`:** make that check, then remove `<git toplevel>/.claude/skills/<name>`.
- **Global:**
  1. Run `vendor.ts catalog show <name>`. If the skill isn't catalogued, it isn't vendored. Stop, and tell the user that personal skills are deleted by hand.
  2. Make that check on `<root>/<localPath>`.
  3. Remove `<root>/<localPath>`, then run `vendor.ts catalog remove <name>`.
  4. When `needsPublish` is true, run the publish step from SKILL.md. `dot stow` prunes the dangling link. The skill is gone when `~/.claude/skills/<name>` no longer exists.
  5. Report any `localChanges` the skill had: those edits now survive only in git history.
