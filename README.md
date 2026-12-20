# dotfiles

GNU Stow-based dotfiles for macOS and Linux. One stow package, `home/`, mirrors `$HOME`.

## Quickstart

```bash
git clone --recursive https://github.com/sustinbebustin/dotfiles.git ~/.dotfiles
~/.dotfiles/dot/bin/dot init             # or: init --headless in a container or VM
```

`dot init` installs packages (Homebrew on macOS, apt plus pinned releases on Debian/Ubuntu), symlinks configs, and sets zsh as the default shell. Open a new terminal when it finishes; `.zshenv` puts `dot` on PATH. How `dot` works: [dot/README.md](dot/README.md).

## How it works

Everything under `home/` maps 1:1 to `$HOME` -- `home/.config/zsh/` becomes `~/.config/zsh/`. Stow is run with `--no-folding` so each file gets its own symlink rather than the directory being linked wholesale.

Agent config is split by who reads it. `home/.agents/` is the source of truth for what Claude Code, Factory Droid, and Antigravity share; `home/.claude/`, `home/.factory/`, and `home/.gemini/` keep only what is specific to one harness. `dot stow` publishes the shared tree to each:

| Source | Claude Code (`~/.claude`, every `~/.claude-<account>`) | Droid | Antigravity |
|---|---|---|---|
| `.agents/AGENTS.md` | `CLAUDE.md` (`.claude/CLAUDE.md` is a symlink to it) | read natively at `~/.agents/AGENTS.md` | `.gemini/config/AGENTS.md` (symlink to it) |
| `.agents/skills/` | one folder link per skill in `skills/` | one folder link per skill in `~/.agents/skills` | read natively at `~/.agents/skills` |
| `.agents/commands/` | dir link `commands` | dir link `~/.factory/commands` | — |
| `.agents/agents/` | dir link `agents` | generated droids in `~/.factory/droids` | generated agents in `~/.gemini/config/agents` |
| `.agents/hooks/` | `*-bin` stowed into `~/.agents/hooks`, registered in `.claude/settings.base.json` | same binaries, registered in `.factory/settings.base.json` | same binaries, registered in `.gemini/config/hooks.json` |

Skills, commands and agents are skipped by stow and linked by `dot stow` itself. Skills may be grouped under a one-level category dir for clarity; that layer is flattened away when linking, since both harnesses read `<skills dir>/<name>/SKILL.md`.

A category dir holding `.claude-plugin/plugin.json` doubles as a Claude Code plugin, listed in the root `.claude-plugin/marketplace.json`. `dot` ignores the hidden manifest dir, so local linking is unchanged. The `meta` skills install without cloning this repo:

```sh
claude plugin marketplace add sustinbebustin/.dotfiles --sparse .claude-plugin
claude plugin install meta@sustinbebustin
```

Claude Code mods in `home/.claude/mods/` are published the same way, one folder symlink per mod into `~/.claude/mods`, because the plugin loader rejects per-file links. `settings.base.json` points `CLAUDE_CODE_PLUGIN_DIRS` at that folder, so every mod there loads in every session. Local plugins that aren't mods live there too: `tsc-lsp` replaces the official `typescript-lsp` plugin (disabled in `settings.base.json`) with a language server that runs the project's own `tsc --lsp`, since TypeScript 7 has no `tsserver.js` for `typescript-language-server` to drive.

Herdr app mods in `home/.config/herdr-app/mods/` (the `ide` layout's `ide-*` mods) are published the same way into `~/.config/herdr-app/mods`, beside the mods Herdr ships; the layout and `keys.json` are plain stowed files. The file icons are gitignored: `dot stow` builds them from the Material Icon Theme extension installed in Cursor or VS Code. The editor's syntax colors come from that same install at run time (its TextMate engine, grammars and color theme, run with `node`), so on a machine without Cursor or VS Code its text is one color. The layout's theme, Dracula Pro, is paid and stays out of this repo: `~/.config/herdr-app/themes/dracula-pro.json` is made by hand on each machine.

The Go hooks in `home/.agents/hooks/` (`agent-guard-bin` PreToolUse guards, `agent-quality-bin` PostToolUse format/lint) are stowed as built `*-bin` binaries only -- `dot stow` builds them first, since they are per-platform and gitignored -- and registered in `.claude/settings.base.json`, `.factory/settings.base.json`, and `.gemini/config/hooks.json`. The same module builds `agent-subagents-bin`, which `dot stow` runs to generate Droid droids and Antigravity custom subagents from the shared agents.

## Structure

```
~/.dotfiles/
├── dot/                             # CLI (bin/dot, lib/, commands/; see dot/README.md)
├── packages/
│   ├── Brewfile                     # Homebrew packages (macOS)
│   └── apt                          # apt packages (Debian/Ubuntu)
├── home/                            # the stow package -> $HOME
│   ├── .zshenv
│   ├── .agents/                     # config shared by Claude Code, Droid, and Antigravity
│   │   ├── AGENTS.md                # global instructions (.claude/CLAUDE.md + .gemini/config/AGENTS.md link here)
│   │   ├── skills/                  # agent skills (published by dot, not stow)
│   │   ├── commands/                # slash commands (dir-linked by dot)
│   │   ├── agents/                  # subagents (dir-linked; Droid & Antigravity copies generated)
│   │   └── hooks/                   # Go guard hooks (sources ignored, *-bin stowed)
│   ├── .claude/                     # Claude Code only: CLAUDE.md, rules, settings, mods
│   ├── .factory/                    # Droid only: settings
│   ├── .gemini/                     # Antigravity only: AGENTS.md, rules, hooks.json, CLI settings base
│   └── .config/
│       ├── zsh/                     # shell (ZDOTDIR)
│       ├── starship.toml            # prompt
│       ├── git/                     # git config + aliases
│       ├── tmux/                    # tmux + TPM (submodule)
│       ├── ripgrep/                 # rg defaults
│       ├── herdr-app/               # Herdr keys, the ide layout and its mods
│       └── karabiner/               # key remapping (macOS)
└── docs/
```

## Commands

```
dot init              Install every component (--headless, --only, --skip, --dry-run)
dot update            Pull, then update every component
dot doctor            Check every component, with remediation hints
dot stow              Rebuild hooks, merge settings, re-link everything
dot package add       Install and track in the package list
dot package remove    Remove from the package list
dot package list      Show packages with install status
dot claude add        Add a Claude account (~/.claude-<name>, run as <name>)
dot claude remove     Unlink a Claude account, keeping its login
dot claude list       Show Claude accounts
dot boot add          Map a name to a UEFI boot entry (~/.config/dot/boot-targets)
dot boot <name>       Reboot once into that OS (BootNext); the next boot is the default
dot boot list         Show boot targets and a pending BootNext
dot retry-failed      Retry failed package installations
dot link              Symlink dot into ~/.local/bin
dot edit              Open dotfiles in $EDITOR
dot completions       Generate zsh completions
```

`dot <command> --help` shows each command's options.

## Documentation

- [Architecture](docs/architecture.md)
- [Tmux Keybindings](docs/tmux-keybindings.md)
