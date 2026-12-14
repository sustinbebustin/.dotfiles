#!/usr/bin/env bash
#
# Claude Code Status Line (bash, no node required)
# Displays: Project -> Git -> Token Count
# Reads JSON from stdin via the status_line hook interface.

set -uo pipefail

# ── Colors ───────────────────────────────────────────────────────────────────

DIM='\033[2m'
CYAN='\033[36m'
YELLOW='\033[33m'
GREEN='\033[32m'
RED='\033[31m'
RESET='\033[0m'

SEP=" ${DIM}|${RESET} "

# ── Read stdin ───────────────────────────────────────────────────────────────

INPUT=""
if ! [ -t 0 ]; then
  INPUT=$(cat)
fi

# ── JSON helpers (pure bash + sed, no jq required) ───────────────────────────
# Falls back to jq if available for robustness.

json_val() {
  local key="$1"
  if command -v jq &>/dev/null; then
    echo "$INPUT" | jq -r "$key // empty" 2>/dev/null
  else
    # Bare-bones: extract "key": number or "key": "string"
    echo "$INPUT" | sed -n "s/.*\"${key}\"[[:space:]]*:[[:space:]]*\"\{0,1\}\([^,\"}\]*\)\"\{0,1\}.*/\1/p" | head -1
  fi
}

# ── Helpers ──────────────────────────────────────────────────────────────────

truncate() {
  local str="$1" max="$2"
  if [ "${#str}" -le "$max" ]; then
    echo "$str"
  else
    echo "${str:0:$((max - 1))}…"
  fi
}

format_tokens() {
  local n="$1"
  if [ "$n" -ge 1000 ]; then
    echo "$(( (n + 500) / 1000 ))k"
  else
    echo "$n"
  fi
}

token_color() {
  local pct="$1"
  if [ "$pct" -ge 90 ]; then
    echo "$RED"
  elif [ "$pct" -ge 70 ]; then
    echo "$YELLOW"
  else
    echo "$GREEN"
  fi
}

# ── Project name ─────────────────────────────────────────────────────────────

project_name() {
  local remote
  remote=$(git remote get-url origin 2>/dev/null || true)
  if [ -n "$remote" ]; then
    basename "$remote" .git
  else
    basename "$PWD"
  fi
}

# ── Git status ───────────────────────────────────────────────────────────────

git_status() {
  local branch dirty=""
  branch=$(git branch --show-current 2>/dev/null) || return 0
  [ -z "$branch" ] && return 0

  if [ -n "$(git status --porcelain 2>/dev/null)" ]; then
    dirty="${YELLOW}*${RESET}"
  fi

  printf '%b%s%b%s' "$CYAN" "$branch" "$RESET" "$dirty"
}

# ── Token usage ──────────────────────────────────────────────────────────────

# The configured auto-compact window is not part of the status_line stdin
# payload, so resolve it the way Claude Code does: CLAUDE_CODE_AUTO_COMPACT_WINDOW
# wins, then settings files from most to least specific, where a file's
# `modelSettings.<model>.autoCompactWindow` beats its top-level
# `autoCompactWindow`. Prints the raw value (a token count, "200k", "auto") or
# nothing when unset. Without jq, modelSettings cannot be told apart from the
# top level, so the first numeric value in a file is taken.
compact_window_setting() {
  local model="$1" f val
  if [ -n "${CLAUDE_CODE_AUTO_COMPACT_WINDOW:-}" ]; then
    echo "$CLAUDE_CODE_AUTO_COMPACT_WINDOW"
    return
  fi
  for f in "$PWD/.claude/settings.local.json" \
           "$PWD/.claude/settings.json" \
           "$HOME/.claude/settings.local.json" \
           "$HOME/.claude/settings.json"; do
    [ -r "$f" ] || continue
    if command -v jq &>/dev/null; then
      val=$(jq -r --arg m "$model" \
        '.modelSettings[$m].autoCompactWindow // .autoCompactWindow // empty' "$f" 2>/dev/null)
    else
      val=$(sed -n 's/.*"autoCompactWindow"[[:space:]]*:[[:space:]]*\([0-9]\{1,\}\).*/\1/p' "$f" | head -1)
    fi
    if [ -n "$val" ]; then
      echo "$val"
      return
    fi
  done
}

# The effective auto-compact window in tokens. Unset, "auto" and unparseable
# values all mean Anthropic's per-model default: 400k, or the model's full
# window when that is smaller. Explicit values are floored at 100k, as Claude
# Code does, and every window is capped at the model's full window.
compact_window() {
  local full="$1" setting window=400000
  setting=$(compact_window_setting "$2")
  if [[ "$setting" =~ ^([0-9]+)([kKmM]?)$ ]]; then
    window=$(( 10#${BASH_REMATCH[1]} ))
    case "${BASH_REMATCH[2]}" in
      k|K) window=$(( window * 1000 )) ;;
      m|M) window=$(( window * 1000000 )) ;;
    esac
    [ "$window" -lt 100000 ] && window=100000
  fi
  [ "$window" -gt "$full" ] && window=$full
  echo "$window"
}

# Cache what token_info computed so non-statusline callers can report the same
# numbers. Only the status_line hook receives the context_window payload on
# stdin, so anything else (see scripts/context-usage.sh) has to read it from here.
cache_tokens() {
  local used="$1" limit="$2" pct="$3"
  local session dir file

  # json_val's two branches disagree on key syntax (jq path vs bare key), so
  # extract the one field this needs directly.
  if command -v jq &>/dev/null; then
    session=$(echo "$INPUT" | jq -r '.session_id // empty' 2>/dev/null)
  else
    session=$(json_val "session_id")
  fi
  [ -n "$session" ] || return 0

  dir="${XDG_CACHE_HOME:-$HOME/.cache}/claude-code-statusline"
  mkdir -p "$dir" 2>/dev/null || return 0
  file="$dir/$session.stat"

  {
    printf 'session=%s\n' "$session"
    printf 'cwd=%s\n' "$PWD"
    printf 'used=%s\n' "$used"
    printf 'limit=%s\n' "$limit"
    printf 'pct=%s\n' "$pct"
  } > "$file.tmp" 2>/dev/null && mv -f "$file.tmp" "$file" 2>/dev/null

  # One file per session accumulates forever otherwise; keep the 50 newest.
  # Names are session UUIDs, and find has no portable mtime sort.
  # shellcheck disable=SC2012
  ls -1t "$dir"/*.stat 2>/dev/null | tail -n +51 | xargs -r rm -f 2>/dev/null

  return 0
}

token_info() {
  local input_tokens cache_creation cache_read window_size model used limit pct color

  if command -v jq &>/dev/null; then
    # modelSettings keys use the canonical name; drop [1m] and date suffixes.
    model=$(echo "$INPUT" | jq -r '.model.id // empty' 2>/dev/null |
      sed -E 's/\[1m\]$//; s/-[0-9]{8}$//')
    input_tokens=$(echo "$INPUT" | jq -r '.context_window.current_usage.input_tokens // 0' 2>/dev/null)
    cache_creation=$(echo "$INPUT" | jq -r '.context_window.current_usage.cache_creation_input_tokens // 0' 2>/dev/null)
    cache_read=$(echo "$INPUT" | jq -r '.context_window.current_usage.cache_read_input_tokens // 0' 2>/dev/null)
    window_size=$(echo "$INPUT" | jq -r '.context_window.context_window_size // 200000' 2>/dev/null)
  else
    model=""
    input_tokens=$(json_val "input_tokens")
    cache_creation=$(json_val "cache_creation_input_tokens")
    cache_read=$(json_val "cache_read_input_tokens")
    window_size=$(json_val "context_window_size")
    input_tokens="${input_tokens:-0}"
    cache_creation="${cache_creation:-0}"
    cache_read="${cache_read:-0}"
    window_size="${window_size:-200000}"
  fi

  used=$(( input_tokens + cache_creation + cache_read ))

  # Auto-compaction fires 33k below the auto-compact window rather than at it --
  # 400k compacts around 367k, 1M around 967k. context_window_size is always
  # the model's full window, so the compaction window is resolved separately.
  limit=$(( $(compact_window "$window_size" "$model") - 33000 ))

  if [ "$limit" -gt 0 ]; then
    pct=$(( used * 100 / limit ))
  else
    pct=0
  fi

  cache_tokens "$used" "$limit" "$pct"

  color=$(token_color "$pct")
  printf '%b%s/%s (%s%%)%b' "$color" "$(format_tokens $used)" "$(format_tokens $limit)" "$pct" "$RESET"
}

# ── Build status line ────────────────────────────────────────────────────────

main() {
  local parts=()

  # Project
  local name
  name=$(truncate "$(project_name)" 20)
  parts+=("${DIM}◆ ${name}${RESET}")

  # Git
  local git
  git=$(git_status)
  if [ -n "$git" ]; then
    parts+=("$git")
  fi

  # Tokens
  if [ -n "$INPUT" ]; then
    parts+=("$(token_info)")
  fi

  # Join with separator
  local output=""
  for i in "${!parts[@]}"; do
    if [ "$i" -gt 0 ]; then
      output+="$SEP"
    fi
    output+="${parts[$i]}"
  done

  printf '%b' "$output"
}

main
