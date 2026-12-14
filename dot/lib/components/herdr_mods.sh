# Herdr app mods live in home/.config/herdr-app/mods/<name>/ and are published
# into ~/.config/herdr-app/mods, beside the mods Herdr ships there. The tree is
# stow-ignored for the same reason as the Claude mods: Herdr rejects a module
# that resolves outside its mod folder, so each mod is one folder link.
# Desktop-only: `dot init --headless` skips it.
__define_component herdr_mods all optional "Herdr app mods"

HERDR_MODS_SRC_DIR="${HOME_DIR}/.config/herdr-app/mods"
HERDR_MODS_DIR="${HOME}/.config/herdr-app/mods"

component_herdr_mods_install() {
    [[ -d "$HERDR_MODS_SRC_DIR" ]] || return 0
    __print_info "Linking Herdr mods into $(__tilde "$HERDR_MODS_DIR")..."
    mkdir -p "$HERDR_MODS_DIR"
    # Drop only our own dead links: the rest of the dir is Herdr's.
    local marker link
    marker="$(__dotfiles_link_marker)"
    while IFS= read -r -d '' link; do
        [[ -e "$link" ]] || rm -f "$link"
    done < <(find "$HERDR_MODS_DIR" -mindepth 1 -maxdepth 1 -type l -lname "*${marker}*" -print0 2>/dev/null)
    __link_each_subdir "$HERDR_MODS_SRC_DIR" "$HERDR_MODS_DIR" || return 1
    __print_success "Linked ${DOT_LINKED_COUNT} Herdr mod(s) -> $(__tilde "$HERDR_MODS_DIR")"
    __build_herdr_icons
}

component_herdr_mods_check() {
    [[ -d "$HERDR_MODS_SRC_DIR" ]] || return 0
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "Every Herdr mod is linked in $(__tilde "$HERDR_MODS_DIR")" \
        __each_subdir_is_linked "$HERDR_MODS_SRC_DIR" "$HERDR_MODS_DIR"
}

# The icon pack is gitignored: build.mjs copies it from the Material Icon
# Theme extension installed in Cursor or VS Code. Without it the IDE mods draw
# plain icons.
__build_herdr_icons() {
    local pack="${HERDR_MODS_SRC_DIR}/ide-icons"
    [[ -f "$pack/build.mjs" && ! -f "$pack/table.json" ]] || return 0
    if __command_exists node && node "$pack/build.mjs" >/dev/null 2>&1; then
        __print_success "Built the Herdr file icons"
    else
        __print_warning "Herdr file icons not built: install Material Icon Theme in Cursor or VS Code, then run: node $pack/build.mjs"
    fi
}
