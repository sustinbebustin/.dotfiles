# Plugin Manifest (`.claude-plugin/plugin.json`)

The manifest is optional. Without one, the name comes from the marketplace entry (or the directory name under `--plugin-dir`) and components load from default paths. Add a manifest for metadata, custom paths, `userConfig`, or dependencies. Starting point: [templates/plugin.json](../templates/plugin.json).

## Fields

| Field | Notes |
| --- | --- |
| `name` | **Required.** Kebab-case, with no spaces, `@`, `:`, path separators, control characters, or bidi characters. It is the namespace (`/name:skill`) and the key in `enabledPlugins`/`pluginConfigs`. Renaming it breaks installs; change `displayName` instead. `validate` errors on names that pass as Anthropic's own (`claude-`, `anthropic-`, `anthropics-`, `cc-plugin-` prefixes; `claude`, `anthropic`, `anthropics`, `claude-code`, `claude-mods`; `official` beside `claude`/`anthropic`), and `init`/`tag` refuse them. It warns when one of those words appears elsewhere in the name. |
| `$schema` | `https://json.schemastore.org/claude-code-plugin-manifest.json`. Used for editor validation and ignored at load. |
| `displayName` | UI label that may use spaces and any casing. A marketplace entry's value wins. |
| `version` | Use semver (not checked). Setting it **pins** the plugin: users update only when it changes. See Versioning. |
| `description`, `author{name,email?,url?}`, `homepage`, `repository`, `license`, `keywords` | Display metadata. The marketplace entry's value wins where both are set. |
| `metadata` | Free-form object that Claude Code never reads. |
| `defaultEnabled` | Default `true`. Set `false` for opt-in plugins, such as ones that call external services or add cost. It is only a fallback: an existing user setting or a dependency requirement wins. |
| `skills` | Skill dirs, **added** to the default `skills/`. |
| `commands`, `agents`, `workflows`, `outputStyles` | **Replace** the default dir. To keep the default, list it too: `["./commands/", "./extras/"]`. `agents` entries must be `.md` files, not directories. |
| `hooks`, `mcpServers`, `lspServers` | A path, an array of paths, or an inline object, **merged** with the default file (`hooks/hooks.json`, `.mcp.json`, `.lsp.json`). `mcpServers` also takes a `.mcpb`/`.dxt` bundle path or `https://` URL. |
| `experimental.themes`, `experimental.monitors` | **Replace** the default dir. Declaring them at top level still works but `validate` warns, and a future release will require `experimental.*`. |
| `experimental.evals` | Eval dir when it isn't `evals/`. |
| `types` | Path to a `.d.ts` declaring a mod's `$.state` values and `$` nouns. Mods only; see `plugin-authoring`. |
| `userConfig` | Values prompted for at enable time; see below. |
| `channels` | `[{ server, userConfig? }]`. `server` must be a key in `mcpServers`. |
| `dependencies` | Other plugins this one needs; see below. |
| `optionalDependencies` | Plugins that install alongside this one (v2.1.331+) but can be disabled or uninstalled on their own. |
| `engines` | `{ "claude-code": "<semver range>" }` (v2.1.323+). A plugin outside the range isn't installed, updated, or loaded; install and update pick the newest version that fits. |
| `network` | `{ "hosts": [...] }`, the hosts the plugin reaches (v2.1.328+). Listed by `validate`; neither allows nor blocks anything. |
| `icon`, `documentationUrl`, `supportUrl`, `privacyPolicyUrl`, `termsOfServiceUrl` | Listing fields for Anthropic's directory, ignored at load. `plugin.json` only; before v2.1.281 `validate` flags them as unknown. |

Field validation:

- Unknown top-level fields are ignored, and `validate` warns with a close-match suggestion, so one file can double as another ecosystem's manifest.
- `userConfig` options, `channels`, `lspServers`, and `monitors` entries are strict: an unknown key inside one is an error and the plugin doesn't load.
- A wrong type on most fields is a **load error**. On `experimental` and `metadata` it is only a warning.
- `--strict` turns every warning into an error.

## Path Rules

- Paths are relative to the plugin root and start with `./`. `skills` also accepts `"."` (v2.1.221+; use `"./"` for older versions), and `mcpServers` an `https://` bundle URL.
- Use forward slashes only. On macOS and Linux, a backslash anywhere in a path rejects the component.
- A path resolving outside the root, whether through `../` or a symlink, fails with `path escapes plugin directory` and that component is skipped.
- When a default folder exists and its replacing key is also set, the folder is ignored and `claude plugin list` warns.
- A skill path may point straight at a dir containing `SKILL.md`. The invocation name comes from the frontmatter `name`, falling back to the dir basename.

## Path Variables

| Variable | Resolves to | Use for |
| --- | --- | --- |
| `${CLAUDE_PLUGIN_ROOT}` | Install dir; changes on every update for copied plugins | Bundled scripts, binaries, config |
| `${CLAUDE_PLUGIN_DATA}` | `~/.claude/plugins/data/<id>/`, which survives updates and is deleted on last uninstall | `node_modules`, venvs, caches, generated files |
| `${CLAUDE_PROJECT_DIR}` | Project root | Project-local scripts |

Where each variable is substituted:

| Component | Where the placeholder resolves |
| --- | --- |
| Skill and agent content | Anywhere |
| Hook and monitor commands | Anywhere |
| MCP stdio servers | `command`, `args`, `env` |
| MCP remote servers | `url`, `headers`, `headersHelper` |
| LSP servers | `command`, `args`, `env`, `workspaceFolder` |

They are exported as env vars to hook, MCP, and LSP processes, but **not** to the Bash tool.

After a mid-session update, hooks, MCP, and LSP keep the old root until `/reload-plugins`. Monitors keep it until restart.

## `userConfig`

```json
"userConfig": {
  "api_endpoint": { "type": "string", "title": "API endpoint", "description": "Your team's endpoint" },
  "api_token": { "type": "string", "title": "API token", "description": "Auth token", "sensitive": true }
}
```

Each key must be a valid identifier. Options per field:

- **Required:** `type` (`string` | `number` | `boolean` | `directory` | `file`), `title`, and `description`.
- **Optional:**
  - `sensitive` stores the value in the credential store (macOS Keychain, else `~/.claude/.credentials.json`) instead of `settings.json`.
  - `required`, `default`.
  - `options` gives a `string` that isn't `multiple` or `sensitive` a picker (v2.1.271+; older versions can't load the plugin).
  - `multiple` allows a string array.
  - `min`/`max` bound a `number`.

How a plugin reads the values:

- `${user_config.KEY}` is substituted in MCP/LSP configs and exec-form hooks. Non-sensitive values are also substituted in skill and agent content.
- Hooks get every value as `CLAUDE_PLUGIN_OPTION_<KEY>` (key uppercased).
- **Rejected in shell-run fields** (v2.1.207+): shell-form hook commands, monitor commands, and MCP `headersHelper`. Use exec-form hook `args` or the env var. Monitor commands and `headersHelper` must read a config file instead.

Where the values live:

- Non-sensitive values are stored under `pluginConfigs[<plugin-id>].options` in **user** settings.
- They are read only from user settings, `--settings`, and managed settings. Project and local settings are ignored, so a cloned repo can't inject values.
- Non-sensitive, non-`multiple` fields also appear in `/config` (v2.1.269+).
- Users set values with `claude plugin install --config key=value`, `/plugin configure <plugin>`, or `claude plugin configure <name@marketplace> [--values-stdin] [--json]` (v2.1.285+; the full id is required, and sensitive values are never printed).
- A bundled `.mcpb` MCP server declares its own `user_config`. A required setting with no value keeps the server from starting; set it with `--config <server>.<key>=<value>` at install (v2.1.285+) or **Configure** in `/plugin`.

## `dependencies`

```json
"dependencies": [
  "helper-lib",
  { "name": "secrets-vault", "version": "~2.1.0" },
  { "name": "shared", "marketplace": "other-marketplace" }
]
```

- A bare name resolves in the same marketplace; `"name@marketplace"` works as a string too. `version` is a semver range.
- Git-backed sources resolve a range against tags named `{plugin}--v{version}`. Create them with `claude plugin tag [--push] [--dry-run]` from the plugin dir.
- A cross-marketplace dependency requires the target to appear in the **root** marketplace's `allowCrossMarketplaceDependenciesOn`.
- A bundle plugin can be only `name` + `dependencies`.
- Dependencies install automatically. `optionalDependencies` take the same entry forms but can be disabled or uninstalled independently. `claude plugin prune` or `uninstall --prune` removes orphaned ones.
- Errors you may see: `dependency-unsatisfied`, `range-conflict`, `dependency-version-unsatisfied`, `no-matching-tag`.

## Versioning

The version is the update cache key. It resolves from the first of these that is set:

1. `plugin.json` `version`
2. The marketplace entry's `version`
3. The git commit SHA (git sources, or relative paths in a git-hosted marketplace)
4. The archive sha256 (12 chars)
5. `unknown` (`npm` sources, local non-git directories)

A `command` source always uses a content hash, as `<version>-<hash>` when `version` is set.

Pick one strategy:

- **Explicit version** for published plugins with release cycles. Bump semver on every release, or `claude plugin update` reports "already at the latest version". Keep a `CHANGELOG.md`.
- **Omit `version` everywhere** for team plugins under active development. Every commit becomes an update.

Set `version` in only one place. `plugin.json` silently wins over the marketplace entry.

A plugin loaded in place from a local-directory marketplace ignores its version and loads the current files each session.
