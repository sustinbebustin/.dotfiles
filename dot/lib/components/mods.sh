# Claude Code mods (plugins of in-process function hooks) live in
# home/.claude/mods/<name>/ and load through CLAUDE_CODE_PLUGIN_DIRS
# (~/.claude/mods) in settings.base.json. The tree is stow-ignored: the plugin
# loader resolves symlinks and rejects a module file that lands outside the
# plugin dir, so each mod is published as one folder link rather than stow's
# per-file links.
__define_component mods all optional "Claude Code mods"

MODS_SRC_DIR="${HOME_DIR}/.claude/mods"
MODS_DIR="${HOME}/.claude/mods"

component_mods_install() {
    [[ -d "$MODS_SRC_DIR" ]] || return 0
    __print_info "Linking Claude mods into $(__tilde "$MODS_DIR")..."
    mkdir -p "$MODS_DIR"
    __prune_dead_links "$MODS_DIR"
    __link_each_subdir "$MODS_SRC_DIR" "$MODS_DIR" || return 1
    __print_success "Linked ${DOT_LINKED_COUNT} mod(s) -> $(__tilde "$MODS_DIR")"
}

component_mods_check() {
    [[ -d "$MODS_SRC_DIR" ]] || return 0
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "Every Claude mod is linked in $(__tilde "$MODS_DIR")" \
        __each_subdir_is_linked "$MODS_SRC_DIR" "$MODS_DIR"
}
