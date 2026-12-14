# GNU Stow links the home/ package into ~ (home/.config/zsh -> ~/.config/zsh,
# ...), one link per file (--no-folding). Stow can't clean up links to files
# deleted from the package, so this prunes those orphans first.
__define_component stow all required "Stow dotfiles"

component_stow_install() {
    if ! __command_exists stow; then
        __print_error "GNU Stow is not installed (run: ${SCRIPT_NAME} init --only packages)"
        return 1
    fi
    __backup_stow_conflicts || return 1
    __prune_broken_stow_links
    __print_info "Stowing ${STOW_PACKAGE}/ into ~..."
    if ! stow -R --no-folding --dir="$DOTFILES_DIR" --target="$HOME" "$STOW_PACKAGE"; then
        __print_error "Stow failed (see its message above); links from the previous run are left as they were"
        return 1
    fi
    __print_success "Dotfiles linked"
    __repair_dot_link
}

component_stow_check() {
    __doctor_check --hint "run: ${SCRIPT_NAME} init --only packages" "GNU Stow is installed" __command_exists stow || return 1

    # A deep scan across ~ for a thorough audit; install uses the faster scoped scan.
    local broken_list=() link
    while IFS= read -r -d '' link; do
        broken_list+=("$link")
    done < <(__find_broken_stow_links_deep)
    if [[ ${#broken_list[@]} -eq 0 ]]; then
        __print_success "No broken links into the repo"
    else
        __print_warning "Found ${#broken_list[@]} broken link(s) into the repo (run: ${SCRIPT_NAME} stow):"
        printf '    %s\n' "${broken_list[@]}"
    fi
}

# Top-level paths under ~ that the stow package manages, NUL-separated. Scans
# for orphans stay inside these, never walking unrelated ~ content (macOS
# Documents/Downloads trigger TCC permission prompts on first access).
__stow_target_paths() {
    local entry rel
    [[ -d "$HOME_DIR" ]] || return 0
    while IFS= read -r -d '' entry; do
        rel="${entry##*/}"
        [[ "$rel" == ".stow-local-ignore" ]] && continue
        printf '%s\0' "${HOME}/${rel}"
    done < <(find "$HOME_DIR" -mindepth 1 -maxdepth 1 -print0 2>/dev/null)
    # Extra Claude account dirs mirror part of the same package, so they can
    # hold orphans too.
    local name
    while IFS= read -r name; do
        printf '%s\0' "$(__claude_account_dir "$name")"
    done < <(__claude_accounts)
}

# Print NUL-separated paths of broken links into the repo under the stow
# targets. Both absolute and stow's relative link targets contain
# "/<repo dir name>/", so find filters on that (no readlink per link).
__find_broken_stow_links() {
    local marker target link link_target
    marker="$(__dotfiles_link_marker)"
    while IFS= read -r -d '' target; do
        if [[ -L "$target" ]]; then
            # A top-level link (e.g. ~/.zshenv): only prune it when it points
            # into the repo -- never a user's own broken link.
            if [[ ! -e "$target" ]]; then
                link_target="$(readlink "$target" 2>/dev/null || true)"
                [[ "$link_target" == *"$marker"* ]] && printf '%s\0' "$target"
            fi
        elif [[ -d "$target" ]]; then
            while IFS= read -r -d '' link; do
                [[ -e "$link" ]] || printf '%s\0' "$link"
            done < <(find "$target" -type l -lname "*${marker}*" -print0 2>/dev/null)
        fi
    done < <(__stow_target_paths)
}

# Deep scan across ~ for any broken link into the repo (doctor). On macOS this
# can trigger TCC prompts the first time -- by design, since doctor is an
# explicit thorough audit.
__find_broken_stow_links_deep() {
    local marker link
    marker="$(__dotfiles_link_marker)"
    while IFS= read -r -d '' link; do
        [[ -e "$link" ]] || printf '%s\0' "$link"
    done < <(find "$HOME" -maxdepth 8 -type l -lname "*${marker}*" -print0 2>/dev/null)
}

__prune_broken_stow_links() {
    local pruned=0 link parent
    while IFS= read -r -d '' link; do
        rm -f "$link"
        ((++pruned))
        # Collapse parent dirs that became empty after the link was removed.
        parent="$(dirname "$link")"
        while [[ "$parent" != "$HOME" && "$parent" != "/" ]]; do
            rmdir "$parent" 2>/dev/null || break
            parent="$(dirname "$parent")"
        done
    done < <(__find_broken_stow_links)
    if [[ $pruned -gt 0 ]]; then
        __print_success "Pruned $pruned orphaned link(s)"
    fi
}

# Move real files in ~ that block stow (a fresh machine's default ~/.zshenv,
# say) into backups/<time>/home, after asking. Stow's own dry run names them,
# so its ignore rules apply. Declining stops here: stow won't link over them.
__backup_stow_conflicts() {
    local conflicts
    # Stow 2.3 (Ubuntu 24.04) and 2.4 (Homebrew) word the plain-file conflict differently.
    conflicts="$(stow -n -R --no-folding --dir="$DOTFILES_DIR" --target="$HOME" "$STOW_PACKAGE" 2>&1 \
        | sed -n -e 's/.*existing target is not owned by stow: //p' \
                 -e 's/.*existing target is neither a link nor a directory: //p' \
                 -e 's/.*over existing target \(.*\) since neither a link nor a directory.*/\1/p' \
        | sort -u)"
    [[ -z "$conflicts" ]] && return 0

    __print_warning "These files in ~ block stow:"
    sed 's|^|    ~/|' <<< "$conflicts"
    if ! __confirm "Move them to ${BACKUPS_DIR} and continue?" "y"; then
        __print_error "Stow needs those paths; move them yourself, or rerun and accept"
        return 1
    fi
    local backup_dir rel
    backup_dir="${BACKUPS_DIR}/$(date +%Y%m%d_%H%M%S)/home"
    while IFS= read -r rel; do
        mkdir -p "$(dirname "${backup_dir}/${rel}")"
        mv "${HOME}/${rel}" "${backup_dir}/${rel}" || return 1
    done <<< "$conflicts"
    __print_success "Moved them to ${backup_dir}"
}
