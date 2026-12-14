# Folder links that stow cannot express. Skills, the shared agent dirs, and
# mods are published as one symlink per folder (the skills tree also loses its
# category layer), so dot links them itself. These helpers only ever replace
# or delete links that point into this repo.

# The substring every link into the repo contains, absolute or relative to
# stow's target ("/.dotfiles/").
__dotfiles_link_marker() {
    printf '/%s/\n' "$(basename "$DOTFILES_DIR")"
}

# True when $1 is safe for __link_tree to replace: absent, a symlink, or a dir
# we built ourselves (every file under it is a symlink into the dotfiles dir).
# Guards against blowing away a hand-installed skill or command that happens to
# share a name with one of ours.
__link_dst_is_ours() {
    local path="$1"
    [[ -e "$path" || -L "$path" ]] || return 0
    [[ -L "$path" ]] && return 0
    [[ -d "$path" ]] || return 1
    local marker entry
    marker="$(__dotfiles_link_marker)"
    while IFS= read -r -d '' entry; do
        [[ -L "$entry" ]] || return 1
        [[ "$(readlink "$entry")" == *"$marker"* ]] || return 1
    done < <(find "$path" -mindepth 1 ! -type d -print0 2>/dev/null)
    return 0
}

# Publish dir $1 at $2 as one symlink to it, so source edits and new files
# show up without re-linking. Replaces whatever stow or an older dot left at
# $2, as long as it is ours (see __link_dst_is_ours).
__link_tree() {
    local src="$1" dst="$2"
    if ! __link_dst_is_ours "$dst"; then
        __print_error "Refusing to replace $dst: it holds files not linked from $DOTFILES_DIR"
        __print_info "Move or delete it, or rename ${src#"$DOTFILES_DIR"/} in the repo, then rerun '${SCRIPT_NAME} stow'"
        return 1
    fi
    rm -rf "$dst"
    ln -snf "$(__relative_path "$src" "$(dirname "$dst")")" "$dst"
}

# True when $2 is a symlink to absolute path $1, by its relative path (what dot
# and stow write) or by $1 itself (what an older dot wrote).
__links_to() {
    local actual
    [[ -L "$2" ]] || return 1
    actual="$(readlink "$2")"
    [[ "$actual" == "$1" || "$actual" == "$(__relative_path "$1" "$(dirname "$2")")" ]]
}

# Print absolute path $1 relative to absolute dir $2, lexically (no symlinks
# resolved). Links into the repo are written this way, as stow writes its own:
# stow 2.3 (Ubuntu 24.04's) prints "BUG in find_stowed_path?" for every
# absolute link it meets in a target dir.
__relative_path() {
    local target="$1" base="$2" up=""
    while [[ "$target" != "$base" && "$target" != "$base/"* ]]; do
        base="${base%/*}"
        up="../${up}"
        if [[ -z "$base" ]]; then
            printf '%s\n' "${up}${target#/}"
            return
        fi
    done
    if [[ "$target" == "$base" ]]; then
        up="${up%/}"
        printf '%s\n' "${up:-.}"
    else
        printf '%s\n' "${up}${target#"$base"/}"
    fi
}

# Delete broken symlinks under $1 that point into the dotfiles dir (orphans
# from removed sources), then remove empty dirs. Links to sources that still
# exist are left alone; __link_tree replaces those when the target changes.
__prune_dead_links() {
    local dst="$1" marker removed=0 link
    [[ -d "$dst" ]] || return 0
    marker="$(__dotfiles_link_marker)"
    while IFS= read -r -d '' link; do
        [[ -e "$link" ]] && continue
        rm -f "$link"
        ((++removed))
    done < <(find "$dst" -type l -lname "*${marker}*" -print0 2>/dev/null)
    find "$dst" -mindepth 1 -depth -type d -empty -delete 2>/dev/null || true
    if [[ $removed -gt 0 ]]; then
        __print_info "Pruned $removed orphaned symlink(s) in $(__tilde "$dst")"
    fi
}

# Link every subdir of $1 into $2 as a folder link (mods), counting them in
# DOT_LINKED_COUNT.
DOT_LINKED_COUNT=0
__link_each_subdir() {
    local src="$1" dst="$2" entry
    DOT_LINKED_COUNT=0
    mkdir -p "$dst"
    while IFS= read -r -d '' entry; do
        __link_tree "$entry" "$dst/${entry##*/}" || return 1
        ((++DOT_LINKED_COUNT))
    done < <(find "$src" -mindepth 1 -maxdepth 1 -type d -print0 2>/dev/null)
}

# True when every subdir of $1 is linked into $2 (doctor).
__each_subdir_is_linked() {
    local src="$1" dst="$2" entry
    while IFS= read -r -d '' entry; do
        __links_to "$entry" "$dst/${entry##*/}" || return 1
    done < <(find "$src" -mindepth 1 -maxdepth 1 -type d -print0 2>/dev/null)
}
