# Claude Code, from its native installer. It updates itself, so there is no
# update step (update reruns install, which skips an existing install).
__define_component claude_code all optional "Claude Code"

component_claude_code_install() {
    if __command_exists claude; then
        __print_success "Claude Code is already installed"
        return 0
    fi
    if ! __confirm "Install Claude Code?" "y"; then
        __print_info "Skipped Claude Code"
        return 0
    fi
    __print_info "Installing Claude Code..."
    __run_remote_installer https://claude.ai/install.sh bash
}

component_claude_code_check() {
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} init --only claude_code" "Claude Code is installed" __command_exists claude
}
