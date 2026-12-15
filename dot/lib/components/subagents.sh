# Neither Factory Droid nor Antigravity reads Claude Code agent files directly,
# so the hooks module also builds a generator that translates each agent in
# home/.agents/agents into ~/.factory/droids (Droid) and
# ~/.gemini/config/agents (Antigravity). It touches only files it generated.
__define_component subagents all optional "Generated subagents (Droid and Antigravity)"

SUBAGENTS_GENERATOR="${HOME_DIR}/.agents/hooks/agent-subagents-bin"
DROIDS_DIR="${HOME}/.factory/droids"
ANTIGRAVITY_AGENTS_DIR="${HOME}/.gemini/config/agents"

component_subagents_install() {
    if [[ ! -x "$SUBAGENTS_GENERATOR" ]]; then
        __print_warning "Skipping subagent generation: ${SUBAGENTS_GENERATOR} is not built (see the hooks step)"
        __print_info "Existing generated agents in $(__tilde "$DROIDS_DIR") and $(__tilde "$ANTIGRAVITY_AGENTS_DIR") are left in place"
        return 0
    fi
    __print_info "Generating Droid droids from the shared agents..."
    if "$SUBAGENTS_GENERATOR" "${HOME_DIR}/.agents/agents" "$DROIDS_DIR"; then
        __print_success "Droids generated"
    else
        __print_warning "Droid generation failed (see above); $(__tilde "$DROIDS_DIR") is unchanged. Fix the named agent file and rerun '${SCRIPT_NAME} stow'"
    fi
    __print_info "Generating Antigravity custom agents from the shared agents..."
    if "$SUBAGENTS_GENERATOR" --target antigravity "${HOME_DIR}/.agents/agents" "$ANTIGRAVITY_AGENTS_DIR"; then
        __print_success "Antigravity agents generated"
    else
        __print_warning "Antigravity agent generation failed (see above); $(__tilde "$ANTIGRAVITY_AGENTS_DIR") is unchanged. Fix the named agent file and rerun '${SCRIPT_NAME} stow'"
    fi
}

component_subagents_check() {
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "The subagent generator is built" test -x "$SUBAGENTS_GENERATOR"
}
