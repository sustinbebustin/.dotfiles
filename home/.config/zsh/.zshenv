# .zshenv (ZDOTDIR) - Environment for all shell types
# Sourced directly when ZDOTDIR is pre-set, or via ~/.zshenv delegation

# Load Cargo environment if it exists
[ -f "$HOME/.cargo/env" ] && . "$HOME/.cargo/env"

# Essential environment variables
export LANG=en_US.UTF-8
export LC_ALL=en_US.UTF-8
export EDITOR='nano'

# Opt out of Supabase CLI telemetry. Env-based so it survives Docker
# image/volume prunes that wipe the CLI's own `supabase telemetry disable` state.
export SUPABASE_TELEMETRY_DISABLED=1

# Opt out of Impeccable's usage pings and saved-report uploads. The engine also
# honors `"telemetry": false` in ~/.impeccable/config.json, but that file lives
# outside this repo, so a fresh machine or a wiped ~/.impeccable would lose it.
export IMPECCABLE_NO_TELEMETRY=1

# XDG directories
export XDG_CONFIG_HOME="$HOME/.config"
export XDG_DATA_HOME="$HOME/.local/share"
export XDG_CACHE_HOME="$HOME/.cache"

# Initialize Homebrew (macOS only). Linux gets its tools from apt and
# ~/.local/bin (dot's pinned releases); a leftover Linuxbrew stays off PATH.
# `brew shellenv` forks a process every shell (~20 ms on Mac). Cache the
# output and source the cached file; refresh when brew is upgraded.
_brew_bin=""
for _candidate in /opt/homebrew/bin/brew /usr/local/bin/brew; do
    [ -x "$_candidate" ] && { _brew_bin="$_candidate"; break; }
done
if [ -n "$_brew_bin" ]; then
    _brew_cache="${XDG_CACHE_HOME:-$HOME/.cache}/zsh/brew-shellenv.zsh"
    if [ ! -s "$_brew_cache" ] || [ "$_brew_bin" -nt "$_brew_cache" ]; then
        mkdir -p "${_brew_cache%/*}"
        "$_brew_bin" shellenv > "$_brew_cache"
    fi
    . "$_brew_cache"
fi
unset _brew_bin _candidate _brew_cache

# `brew shellenv` marks FPATH exported, so every child process inherits it.
# A parent that outlives a Homebrew zsh upgrade (tmux server, editor, ssh
# agent) then hands new shells the old version's Cellar functions directory,
# which no longer exists -- autoload breaks for compinit, add-zsh-hook and
# is-at-least. Keep fpath per-shell, drop directories that vanished, and
# guarantee the version-independent Homebrew functions directory is present.
typeset +x FPATH
[ -d "${HOMEBREW_PREFIX:-}/share/zsh/functions" ] && \
  fpath+=("$HOMEBREW_PREFIX/share/zsh/functions")
fpath=(${^fpath}(N-/))
typeset -U fpath

# ===== Path helpers =====
# Defined here rather than in .zshrc so PATH construction is available to
# every shell type, and so .zshrc can still use them.
path_append() {
  if [ -d "$1" ] && [[ ":$PATH:" != *":$1:"* ]]; then
    export PATH="$PATH:$1"
  fi
}

path_prepend() {
  if [ -d "$1" ] && [[ ":$PATH:" != *":$1:"* ]]; then
    export PATH="$1:$PATH"
  fi
}

# User bin directories
export PATH="$HOME/bin:$HOME/.local/bin:$PATH"
[ ! -d "$HOME/.local/bin" ] && mkdir -p "$HOME/.local/bin"

path_prepend "$HOME/go/bin"
path_prepend "$HOME/.qlty/bin"

# dot itself (dot/bin/dot in the dotfiles repo).
path_append "${DOTFILES_DIR:-$HOME/.dotfiles}/dot/bin"

# ===== Node toolchain =====
# pnpm is the single source of truth: the standalone installer provides pnpm
# (never corepack -- upstream advises against installing pnpm that way), and
# `pnpm runtime set` provides node. `dot init` sets both up.
#
# These live in .zshenv, not .zshrc, so non-interactive shells (scripts, git
# hooks, ssh commands, agent tooling) resolve the same node and the same
# registry auth as an interactive terminal does.
export PNPM_HOME="$XDG_DATA_HOME/pnpm"
case ":$PATH:" in
  *":$PNPM_HOME/bin:"*) ;;
  *) export PATH="$PNPM_HOME/bin:$PATH" ;;
esac

# ===== Bun =====
export BUN_INSTALL="$HOME/.bun"
case ":$PATH:" in
  *":$BUN_INSTALL/bin:"*) ;;
  *) [ -d "$BUN_INSTALL/bin" ] && export PATH="$BUN_INSTALL/bin:$PATH" ;;
esac

# ===== Agent shells =====
# Claude Code runs its Bash tool through zsh, but agents write bash by reflex:
# an unquoted `$files` that does not split silently checks nothing, and an
# unmatched glob aborts the command. Give those shells bash's splitting and
# globbing. CLAUDECODE is exported, so zsh scripts Claude launches get it too.
[[ -n $CLAUDECODE ]] && setopt SH_WORD_SPLIT NO_NOMATCH

# A runaway spawn loop in an agent's command once filled the per-user process
# table (kern.maxprocperuid, 2666 on macOS), after which nothing could fork,
# not even a shell to kill it or a clean shutdown. Agent shells and everything
# they start stop forking well below that, so the rest of the session keeps
# enough room to recover. Soft limit only; the count is per user, not per tree.
# Linux counts threads, not processes, and a desktop session there already
# holds ~1300, so its cap sits higher; systemd's per-user TasksMax is far above
# it, so a runaway loop still stops with room to recover.
if [[ -n $CLAUDECODE ]]; then
  case $OSTYPE in
    darwin*) ulimit -Su 1500 2>/dev/null ;;
    *)       ulimit -Su 8192 2>/dev/null ;;
  esac
fi
