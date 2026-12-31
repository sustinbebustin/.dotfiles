# Marketplaces And Distribution

A marketplace is a catalog, `.claude-plugin/marketplace.json` at a repo root, that lists plugins and where to fetch each one. Users add it once and then install plugins from it. Starting point: [templates/marketplace.json](../templates/marketplace.json).

## `marketplace.json`

These top-level fields are **required**:

- `name`: letters, digits, `.`, `_`, `-` (kebab-case by convention) and public (`/plugin install x@<name>`). A user can register only one marketplace per name.
- `owner{name, email?, url?}`.
- `plugins[]`.

Optional top-level fields:

- `$schema`, `description`, `version`.
- `metadata.pluginRoot` (v2.1.239+) lets entries use bare source names (`"formatter"` resolves to `<pluginRoot>/formatter`).
- `allowCrossMarketplaceDependenciesOn: [marketplace, ...]`.
- `renames` (v2.1.193+): `{ "old-name": "new-name" | null }`. It is append-only history, and chains are followed. `validate` rejects cycles.
- `forceRemoveDeletedPlugins: true` uninstalls plugins you removed from `plugins` (and didn't rename) from users' machines.

Reserved names include:

- `claude-plugins-official`, `claude-plugins-community`, `claude-community`, `claude-code-marketplace`, `claude-code-plugins`
- `anthropic-plugins`, `anthropic-marketplace`, `agent-skills`, `anthropic-agent-skills`, `first-party-plugins`, `healthcare`
- `knowledge-work-plugins`, `life-sciences`, `claude-for-legal`, `claude-for-financial-services`, `financial-services-plugins`, `claude-tag-plugins`, `anthropic-plugin-directory`, `claude-plugin-directory`
- look-alikes of any of these, including another spelling (trailing dot, or a symbol in place of a hyphen, v2.1.280+), non-ASCII names, and `claudeai-*`
- plugin-origin names: `inline`, `builtin`, `skills-dir`, `synced`, `claude-plugin-test`
- JavaScript object member names such as `constructor` and `toString` (v2.1.296+)

`npm`, `pip`, `uv`, `cargo`, `github`, and `gh` were blocked in v2.1.275-v2.1.322 and are allowed again from v2.1.323. A marketplace already registered under an imitating name stops loading, and removing it uninstalls its plugins. Check the docs for the full list before picking a name.

## Plugin Entries

- **Required:** `name` and `source`.
- An entry may also carry any `plugin.json` field except the directory listing fields, plus `category`, `tags`, `strict`, `relevance`, `headers`, and `headersHelper`.
- Entry `hooks` must be an inline object; a file path or array never loads.
- Display fields set on the entry win over `plugin.json`.
- Before install, Claude Code can read `plugin.json` only for relative-path sources.

Without a `plugin.json`, the entry is the manifest. With one, only the entry's `commands`, `agents`, `skills`, `hooks`, `outputStyles`, and `themes` matter (`mcpServers`, `lspServers`, `userConfig`, and `channels` belong in `plugin.json`), and `strict` decides what they do:

- `true` (default): they are appended to `plugin.json`; entry `hooks` matchers replace the manifest's per event.
- `false`: declaring any of them is a load conflict. Use `false` when the marketplace curates raw files that have no `plugin.json`.

## Source Types

| Source | Shape | Notes |
| --- | --- | --- |
| Relative path | `"./plugins/x"` | Resolves against the marketplace root, not `.claude-plugin/`. **Fails in a marketplace added by direct URL to `marketplace.json`**; use another source there. |
| `github` | `{ "source": "github", "repo": "o/r", "ref"?, "sha"? }` | `sha` wins over `ref` |
| `url` | `{ "source": "url", "url": "https://....git", "ref"?, "sha"? }` | Any git host |
| `git-subdir` | `{ "source": "git-subdir", "url", "path", "ref"?, "sha"? }` | Sparse clone for monorepos |
| `npm` | `{ "source": "npm", "package", "version"?, "registry"? }` | No install scripts run. Ship `npm-shrinkwrap.json` rather than `package-lock.json`. `package` is a registry package name (optionally `@version`) or an `https` tarball link: git addresses, folders, `file:`, `npm:` aliases, and tarball links on git hosts are refused, and dependencies install only from registry packages. Needs npm 7+ (v2.1.354+) |
| `archive` | `{ "source": "archive", "url", "sha256"? }` | HTTPS zip; needs no git or npm (v2.1.224+) |
| `command` | `{ "source": "command", "command", "timeout"?, "mode"?: "copy" \| "link" }` | Local tool prints the plugin dir. The user must accept the exact command. Re-runs once per session (v2.1.229+) |

Marketplace sources (what the user adds) support `ref` but not `sha`. Plugin sources support both. `ref` may be the full ID of any commit on a branch or tag (v2.1.325+); older clients can't clone such a pin, so the marketplace stops loading there.

## Caching And Install Behavior

- Installs are copied to `~/.claude/plugins/cache/`. Old versions are swept about 14 days after an update.
- These load in place instead: relative-path plugins from a marketplace added as a **local directory** (edits apply on `/reload-plugins`, with no version bump), and `command` link mode.
- Files outside the plugin root are not copied. How symlinks are handled:
  - Symlinks within the plugin are preserved.
  - Symlinks to elsewhere in the same marketplace are dereferenced (copied). Use this to share skills between plugins.
  - Symlinks outside the marketplace are skipped.
- Node dependencies are auto-installed only when the plugin root has `package.json` plus a lockfile:
  - `bun.lock` uses Bun; `npm-shrinkwrap.json`/`package-lock.json` (`lockfileVersion` 2 or 3) uses npm. Both run with `--ignore-scripts`.
  - The install has a 60 s timeout. `bun.lockb`, Yarn, and pnpm lockfiles are skipped, as are plugins with git, folder, or linked dependencies, npm `overrides`, or Bun `patchedDependencies`.
  - For anything else, use the `SessionStart` hook in [components.md](components.md).
- Git LFS content is never fetched. Keep needed files out of LFS.

## Hosting

- **GitHub (recommended):** users run `/plugin marketplace add owner/repo`.
- **Other git hosts:** users add the full `.git` URL. **Local dev:** `/plugin marketplace add ./path`.
- **Private repos** use the user's git credential helpers.
  - Background auto-update can't prompt for credentials.
  - Set `CLAUDE_CODE_PLUGIN_KEEP_MARKETPLACE_ON_FAILURE=1`, or scope a git URL rewrite to the repo.
- **claude.ai org distribution** (Organization settings > Plugins) restricts the allowed source types and rejects a top-level `bin/`.
- **Release channels:** two marketplaces pointing at different refs of the same repo. Each must resolve to a distinct version.

## Team Rollout

Commit this to the project's `.claude/settings.json`. It registers the marketplace once a user trusts the folder, but does not install the plugin: each user runs `claude plugin install formatter@company-tools --scope project`. A relative-path plugin in a git marketplace can instead be loaded for one session with `/reload-plugins`.

```json
{
  "extraKnownMarketplaces": {
    "company-tools": { "source": { "source": "github", "repo": "org/claude-plugins" } }
  },
  "enabledPlugins": { "formatter@company-tools": true }
}
```

- **Install scopes:** `user` (default), `project` (shared through `.claude/settings.json`), `local` (gitignored), `managed`.
- **Containers and CI:** pre-populate with `CLAUDE_CODE_PLUGIN_SEED_DIR`, or relocate the whole plugins root (default `~/.claude/plugins`) with `CLAUDE_CODE_PLUGIN_CACHE_DIR`.
- **Admin controls** (managed settings): `strictKnownMarketplaces`, `blockedMarketplaces`, `disableCommandPluginSources`, `strictPluginOnlyCustomization`, `pluginSuggestionMarketplaces`, `pluginTrustMessage` (extra text in the install trust warning), `disableSideloadFlags`, `syncClaudeAiPlugins`, `pluginRedirects` (move users to a vetted copy, v2.1.352+), `prependPlugins` / `appendPlugins` (managed mods that run before or after every user-installed mod).

## Public Sharing

- **Anthropic's directory:** submit a GitHub-hosted plugin at `claude.ai/directory/manage` (paid claude.ai plan), after `claude plugin validate --strict --profile directory` passes (v2.1.305+). Installs reach Claude Code through account sync as `<name>@synced`.
- **Official marketplace** (`claude-plugins-official`) doesn't take submissions through that portal. The `claude-community` marketplace is deprecated.
- **CLI install hints:** a CLI can print `<claude-code-hint v="1" type="plugin" value="name@claude-plugins-official" />` to stderr when `CLAUDECODE` (or `CLAUDE_CODE_CHILD_SESSION`, v2.1.172+, set only in subprocesses Claude Code spawns) is set. The tag must sit on its own line. This works for official-marketplace plugins only.
- **Org suggestions:** add a `relevance` block to the entry, with signals `cwd`, `cli`, `hosts`, `filesRead`, and `manifestDeps`. It takes effect only for marketplaces an admin allowlists in `pluginSuggestionMarketplaces`.

## Test A Marketplace

```bash
claude plugin validate .                  # from the marketplace root
/plugin marketplace add ./path/to/marketplace
/plugin install my-plugin@my-marketplace
```
