# Extra Claude Code accounts.
#
# Each account registered with `dot claude add <name>` gets its own config dir,
# ~/.claude-<name>, and a zsh function <name> (home/.config/zsh/.zshrc) that
# points CLAUDE_CONFIG_DIR at it, so every login keeps its own credentials.
# Everything tracked here -- CLAUDE.md, rules, statusline, plus the skills,
# agents and commands from home/.agents -- is shared, so it gets linked into
# each dir too. home/.claude is stowed as a package in its own right for this,
# which is why it carries a second .stow-local-ignore. Hooks need no link: the
# settings name them by their ~/.agents path. Session state (CLAUDE_SHARED_STATE)
# is shared as well, but by symlinking into ~/.claude rather than via stow.
#
# The registry is per-machine and lives outside this repo, so a fresh clone
# (or VM) links only the default ~/.claude, and this component does nothing
# until an account is added.
__define_component claude_accounts all optional "Extra Claude Code accounts"

# Config dir of the default account, always linked by the stow component.
CLAUDE_HOME_DIR="${HOME}/.claude"
CLAUDE_PKG_DIR="${HOME_DIR}/.claude"
CLAUDE_ACCOUNTS_FILE="${XDG_CONFIG_HOME:-$HOME/.config}/dot/claude-accounts"

# Session state every account shares, as "path:kind" relative to a config dir.
# The data lives in $CLAUDE_HOME_DIR -- never in this repo -- and each extra
# account's dir gets symlinks to it (see __link_claude_shared_state).
CLAUDE_SHARED_STATE=(
    "projects:dir"
    "plans:dir"
    "file-history:dir"
    "history.jsonl:file"
    "tasks:dir"
    "sessions:dir"
    "paste-cache:dir"
    "teams:dir"
)

component_claude_accounts_install() {
    local name status=0
    while IFS= read -r name; do
        __stow_claude_account "$name" || status=1
    done < <(__claude_accounts)
    return "$status"
}

component_claude_accounts_check() {
    local name dir entry rel work leftover any=false
    while IFS= read -r name; do
        any=true
        dir="$(__claude_account_dir "$name")"
        # Claude Code 2.1.347+ reads CLAUDE.md and rules/ only from
        # CLAUDE_CONFIG_DIR, so an account without these links runs with none
        # of the shared instructions.
        while IFS= read -r rel; do
            work="${dir}/${rel}"
            __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "$(__tilde "$work") is linked from the dotfiles" \
                __links_to "${CLAUDE_PKG_DIR}/${rel}" "$work"
        done < <(__claude_instruction_files)
        for entry in "${CLAUDE_SHARED_STATE[@]}"; do
            rel="${entry%%:*}"
            work="${dir}/${rel}"
            __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "$(__tilde "$work") is shared with ~/.claude" \
                __links_to "${CLAUDE_HOME_DIR}/${rel}" "$work"
        done
        while IFS= read -r -d '' leftover; do
            __print_warning "Unmerged Claude state left from an earlier '${SCRIPT_NAME} stow': $leftover (diff it against ~/.claude, keep what you need, then delete it)"
        done < <(find "$dir" -mindepth 1 -maxdepth 1 -name '*.merging-*' -print0 2>/dev/null)
    done < <(__claude_accounts)
    [[ "$any" == true ]] || __print_info "No extra accounts registered (add one with: ${SCRIPT_NAME} claude add <name>)"
}

__claude_account_dir() { printf '%s\n' "${HOME}/.claude-$1"; }

# Print the instruction files of the package -- CLAUDE.md and every rule -- as
# paths relative to it, one per line.
__claude_instruction_files() {
    printf '%s\n' "CLAUDE.md"
    [[ -d "${CLAUDE_PKG_DIR}/rules" ]] || return 0
    local file
    while IFS= read -r file; do
        printf '%s\n' "${file#"$CLAUDE_PKG_DIR"/}"
    done < <(find "${CLAUDE_PKG_DIR}/rules" ! -type d | LC_ALL=C sort)
}

# A name must also be a valid zsh function name and a safe path component; the
# zsh loader applies the same pattern.
__claude_account_name_valid() { [[ "$1" =~ ^[a-z][a-z0-9-]*$ ]]; }

# Print the registered account names, one per line. Invalid lines (a hand edit
# gone wrong) are reported and skipped rather than turned into paths.
__claude_accounts() {
    [[ -f "$CLAUDE_ACCOUNTS_FILE" ]] || return 0
    local name
    while IFS= read -r name || [[ -n "$name" ]]; do
        [[ -n "$name" ]] || continue
        if __claude_account_name_valid "$name"; then
            printf '%s\n' "$name"
        else
            __print_warning "Ignoring invalid Claude account name '$name' in $CLAUDE_ACCOUNTS_FILE (names match ^[a-z][a-z0-9-]*\$; fix or delete that line)" >&2
        fi
    done < "$CLAUDE_ACCOUNTS_FILE"
}

__claude_account_registered() {
    # Not grep -q: exiting on the first match can SIGPIPE __claude_accounts,
    # which pipefail would report as "not registered".
    __claude_accounts | grep -Fx -- "$1" >/dev/null
}

# Move aside real files in account dir $1 that stow is about to replace with
# symlinks -- Claude Code writes its own settings.json there on first launch.
__backup_claude_account_conflicts() {
    local dir="$1" file rel target backup_dir=""
    while IFS= read -r -d '' file; do
        rel="${file#"$CLAUDE_PKG_DIR"/}"
        target="${dir}/${rel}"
        [[ -e "$target" && ! -L "$target" ]] || continue
        [[ -n "$backup_dir" ]] || backup_dir="${BACKUPS_DIR}/$(date +%Y%m%d_%H%M%S)/${dir##*/}"
        mkdir -p "$(dirname "${backup_dir}/${rel}")"
        mv "$target" "${backup_dir}/${rel}"
    done < <(find "$CLAUDE_PKG_DIR" -type f -print0)
    [[ -n "$backup_dir" ]] && __print_success "Backed up pre-existing $(__tilde "$dir") files to $backup_dir"
    return 0
}

# Move every file under $1 to the same relative path under $2. Byte-identical
# duplicates are dropped; differing ones stay in $1 and are counted. Empty dirs
# left behind in $1 (including $1 itself) are removed. Returns 1 when conflicts
# remain.
__merge_claude_dir() {
    local src="$1" dst="$2" file rel target moved=0 conflicts=0
    while IFS= read -r -d '' file; do
        rel="${file#"$src"/}"
        target="${dst}/${rel}"
        if [[ ! -e "$target" && ! -L "$target" ]]; then
            mkdir -p "$(dirname "$target")"
            mv "$file" "$target"
            ((++moved))
        elif cmp -s "$file" "$target"; then
            rm -f "$file"
        else
            ((++conflicts))
        fi
    done < <(find "$src" ! -type d -print0)
    find "$src" -depth -type d -empty -delete 2>/dev/null || true
    [[ $moved -gt 0 ]] && __print_info "Merged $moved file(s) into $(__tilde "$dst")"
    [[ $conflicts -eq 0 ]]
}

# Merge the history lines of $1 into $2: identical entries deduped, the rest
# ordered by timestamp so up-arrow recall interleaves both accounts correctly.
# $1 is removed only once $2 has been replaced with the merged result.
__merge_claude_history() {
    local src="$1" dst="$2" tmp
    if ! __command_exists jq; then
        __print_warning "Can't merge $(__tilde "$src"): jq is not installed"
        return 1
    fi
    tmp="$(mktemp "${dst}.merge.XXXXXX")"
    if ! jq -c -s 'group_by(tostring) | map(.[0]) | sort_by(.timestamp) | .[]' "$dst" "$src" > "$tmp"; then
        rm -f "$tmp"
        __print_warning "Can't merge $(__tilde "$src"): jq failed to parse it or $(__tilde "$dst") (see the error above)"
        return 1
    fi
    mv "$tmp" "$dst"
    rm -f "$src"
    __print_info "Merged history into $(__tilde "$dst")"
}

# Replace <account dir $1>/<path> with a symlink to $CLAUDE_HOME_DIR/<path> for
# each CLAUDE_SHARED_STATE entry. Existing account data is renamed aside
# first -- so a running session can't write into it mid-merge -- then merged
# into ~/.claude. Anything that can't be merged is left in the aside path.
# Idempotent; rerunning also re-merges if Claude ever replaces a link with a
# real file.
__link_claude_shared_state() {
    local dir="$1" entry rel kind canonical link_target work aside
    for entry in "${CLAUDE_SHARED_STATE[@]}"; do
        rel="${entry%%:*}"
        kind="${entry##*:}"
        canonical="${CLAUDE_HOME_DIR}/${rel}"
        work="${dir}/${rel}"
        link_target="$(__relative_path "$canonical" "$(dirname "$work")")"

        if [[ "$kind" == "dir" ]]; then
            mkdir -p "$canonical"
        else
            mkdir -p "$(dirname "$canonical")"
            touch "$canonical"
        fi

        if [[ -L "$work" ]]; then
            if ! __links_to "$canonical" "$work"; then
                __print_warning "$(__tilde "$work") is a symlink to $(readlink "$work"), not $canonical, so it is left unshared (remove it and rerun '${SCRIPT_NAME} stow' to share it)"
            elif [[ "$(readlink "$work")" != "$link_target" ]]; then
                # An absolute link from an older dot.
                ln -snf "$link_target" "$work"
            fi
            continue
        fi

        aside=""
        if [[ -e "$work" ]]; then
            if [[ "$kind" == "dir" && ! -d "$work" ]] || [[ "$kind" == "file" && ! -f "$work" ]]; then
                __print_warning "$(__tilde "$work") should be a $kind but isn't, so it is left unshared (move it aside and rerun '${SCRIPT_NAME} stow')"
                continue
            fi
            aside="${work}.merging-$(date +%Y%m%d_%H%M%S)"
            mv "$work" "$aside"
        fi
        ln -s "$link_target" "$work"

        if [[ -n "$aside" ]]; then
            if [[ "$kind" == "dir" ]]; then
                if ! __merge_claude_dir "$aside" "$canonical"; then
                    __print_warning "Some files in $(__tilde "$aside") differ from ones already in $(__tilde "$canonical") and were kept there. Diff them, move what you want to keep into $(__tilde "$canonical"), then delete $(__tilde "$aside")"
                fi
            elif ! __merge_claude_history "$aside" "$canonical"; then
                __print_warning "$(__tilde "$aside") is kept unmerged; $(__tilde "$canonical") is unchanged"
            fi
        fi
        __print_success "Shared $(__tilde "$work") -> $(__tilde "$canonical")"
    done
}

__stow_claude_account() {
    local name="$1" dir
    dir="$(__claude_account_dir "$name")"
    __print_info "Linking Claude config into $(__tilde "$dir")..."
    mkdir -p "$dir"
    __backup_claude_account_conflicts "$dir"
    stow -R --no-folding --dir="$HOME_DIR" --target="$dir" ".claude" || return 1
    __stow_skills "${dir}/skills" || return 1
    __link_shared_dirs "$dir" commands agents || return 1
    __link_claude_shared_state "$dir"
    __print_success "Claude account '$name' linked"
}

# Undo __stow_claude_account: remove every link it made, leaving the account's
# own files -- credentials, .claude.json, anything Claude wrote -- in place.
__unlink_claude_account() {
    local name="$1" dir entry rel link marker
    dir="$(__claude_account_dir "$name")"
    [[ -d "$dir" ]] || return 0
    stow -D --no-folding --dir="$HOME_DIR" --target="$dir" ".claude"
    marker="$(__dotfiles_link_marker)"
    find "$dir/skills" -mindepth 1 -maxdepth 1 -type l -lname "*${marker}*" -delete 2>/dev/null || true
    # The commands and agents dir links (__link_shared_dirs).
    find "$dir" -mindepth 1 -maxdepth 1 -type l -lname "*${marker}*" -delete 2>/dev/null || true
    for entry in "${CLAUDE_SHARED_STATE[@]}"; do
        rel="${entry%%:*}"
        link="${dir}/${rel}"
        if __links_to "${CLAUDE_HOME_DIR}/${rel}" "$link"; then
            rm -f "$link"
        fi
    done
    # stow -D leaves the dirs --no-folding created behind, emptied.
    find "$dir" -mindepth 1 -depth -type d -empty -delete 2>/dev/null || true
}
