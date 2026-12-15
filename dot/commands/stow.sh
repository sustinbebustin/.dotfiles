# dot stow: re-link config into ~ -- the install step of every component that
# links (DOT_STOW_COMPONENTS in dot/lib/component-registry.sh).

cmd_stow_usage() {
    cat << EOF
USAGE:
    ${SCRIPT_NAME} stow

Rebuild the agent hooks and generated subagents, merge settings.base.json, re-link home/
into ~ with GNU Stow, and re-link skills, mods, and extra Claude accounts.
Run it after adding a file under home/. Same as:
    ${SCRIPT_NAME} init --only ${DOT_STOW_COMPONENTS}
EOF
}

cmd_stow() {
    __require_no_args stow "$@" || return 1
    __select_components "$DOT_STOW_COMPONENTS" "" || return 1
    __acquire_run_lock || return 1
    __print_header "Linking dotfiles"
    __run_component_phase install
}
