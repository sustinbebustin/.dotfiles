# Droid can't read Claude Code agent files, so the hooks module also builds a
# generator that writes each agent in home/.agents/agents as a droid in
# ~/.factory/droids. It touches only the droids it generated itself.
__define_component droids all optional "Factory Droid droids"

DROIDS_GENERATOR="${HOME_DIR}/.agents/hooks/agent-droids-bin"
DROIDS_DIR="${HOME}/.factory/droids"

component_droids_install() {
    if [[ ! -x "$DROIDS_GENERATOR" ]]; then
        __print_warning "Skipping droid generation: ${DROIDS_GENERATOR} is not built (see the hooks step)"
        __print_info "Existing droids in $(__tilde "$DROIDS_DIR") are left in place"
        return 0
    fi
    __print_info "Generating Droid droids from the shared agents..."
    if "$DROIDS_GENERATOR" "${HOME_DIR}/.agents/agents" "$DROIDS_DIR"; then
        __print_success "Droids generated"
    else
        __print_warning "Droid generation failed (see above); $(__tilde "$DROIDS_DIR") is unchanged. Fix the named agent file and rerun '${SCRIPT_NAME} stow'"
    fi
}

component_droids_check() {
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "The droid generator is built" test -x "$DROIDS_GENERATOR"
}
