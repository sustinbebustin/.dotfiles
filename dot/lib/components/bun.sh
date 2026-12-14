# Bun, from its installer into ~/.bun (on PATH through .zshenv).
__define_component bun all optional "Bun"

component_bun_install() {
    if __command_exists bun || [[ -x "${HOME}/.bun/bin/bun" ]]; then
        __print_success "Bun is already installed"
        return 0
    fi
    if ! __confirm "Install Bun?" "y"; then
        __print_info "Skipped Bun"
        return 0
    fi
    __print_info "Installing Bun..."
    __run_remote_installer https://bun.sh/install bash
}

component_bun_check() {
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} init --only bun" "Bun is installed" __bun_installed
}

__bun_installed() {
    __command_exists bun || [[ -x "${HOME}/.bun/bin/bun" ]]
}
