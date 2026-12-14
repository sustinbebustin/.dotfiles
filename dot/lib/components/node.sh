# Node toolchain. pnpm is the single source of truth: the standalone
# installer provides pnpm, and `pnpm runtime set` provides node.
# Deliberately not corepack -- upstream advises against installing pnpm that
# way. Keep NODE_VERSION in step with what projects expect.
__define_component node all optional "Node toolchain (pnpm + Node)"

# Must stay in step with PNPM_HOME in home/.config/zsh/.zshenv.
PNPM_HOME_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/pnpm"
NODE_VERSION="24"

# Globally installed CLIs, as "package:command" -- the command a package
# provides often differs from its name (a scoped @owner/tool -> tool), and
# `dot doctor` needs the command to check the install. May be empty: bash 3.2
# treats "${arr[@]}" of an empty array as unbound under `set -u`, so every
# loop over it uses the ${arr[@]+...} form.
PNPM_GLOBALS=()

# Node managers that used to own node here; doctor flags them.
STALE_NODE_MANAGERS=("${HOME}/.nvm" "${HOME}/.npm-packages")

component_node_install() {
    if __command_exists pnpm; then
        __print_success "pnpm is already installed"
    else
        __print_info "Installing pnpm..."
        # PNPM_NO_MODIFY_PATH makes the installer's `pnpm setup` leave shell
        # rc files alone: the tracked .zshenv already sets PNPM_HOME and PATH.
        if ! PNPM_HOME="$PNPM_HOME_DIR" PNPM_NO_MODIFY_PATH=1 __run_remote_installer https://get.pnpm.io/install.sh sh; then
            __print_error "pnpm installer failed (install by hand: https://pnpm.io/installation)"
            return 1
        fi
        __print_success "pnpm installed"
    fi

    # pnpm may have just been installed into a directory this process doesn't
    # have on PATH yet; the stowed .zshenv handles it for future shells.
    case ":$PATH:" in
        *":$PNPM_HOME_DIR/bin:"*) ;;
        *) export PATH="$PNPM_HOME_DIR/bin:$PATH" ;;
    esac

    __print_info "Setting up Node $NODE_VERSION via pnpm..."
    if ! pnpm runtime set node "$NODE_VERSION" -g; then
        __print_error "pnpm could not install Node $NODE_VERSION (retry: pnpm runtime set node $NODE_VERSION -g)"
        return 1
    fi
    __print_success "Node $(node --version 2>/dev/null || echo "$NODE_VERSION") active"

    [[ ${#PNPM_GLOBALS[@]} -gt 0 ]] || return 0
    local packages=() entry
    for entry in "${PNPM_GLOBALS[@]}"; do
        packages+=("${entry%%:*}")
    done
    __print_info "Installing global packages (${packages[*]})..."
    if ! pnpm add -g "${packages[@]}"; then
        __print_error "Failed to install global packages (retry: pnpm add -g ${packages[*]})"
        return 1
    fi
    __print_success "Global packages installed"
}

component_node_check() {
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} init --only node" "pnpm is installed" __command_exists pnpm

    # pnpm owns node, so anything resolving elsewhere (a leftover nvm, brew or
    # corepack install) means two node versions are fighting over PATH.
    local node_path
    if ! node_path="$(command -v node)"; then
        __print_warning "node not found (run: pnpm runtime set node $NODE_VERSION -g)"
    elif [[ "$node_path" == "$PNPM_HOME_DIR"/* ]]; then
        __print_success "node $(node --version) (pnpm-managed)"
    else
        __print_warning "node $(node --version) resolves outside pnpm: $node_path (run: pnpm runtime set node $NODE_VERSION -g, then remove the other install)"
    fi

    local stale
    for stale in "${STALE_NODE_MANAGERS[@]}"; do
        __doctor_check --warn --hint "pnpm manages node now; remove it: rm -rf $stale" \
            "No stale node manager at $(__tilde "$stale")" test ! -d "$stale"
    done

    local entry pkg cmd cmd_path
    for entry in ${PNPM_GLOBALS[@]+"${PNPM_GLOBALS[@]}"}; do
        pkg="${entry%%:*}"
        cmd="${entry##*:}"
        if ! cmd_path="$(command -v "$cmd")"; then
            __print_warning "$cmd ($pkg) not found (run: pnpm add -g $pkg)"
        elif [[ "$cmd_path" == "$PNPM_HOME_DIR"/* ]]; then
            __print_success "$cmd installed"
        else
            __print_warning "$cmd resolves outside pnpm: $cmd_path (run: pnpm add -g $pkg, then remove the copy at $cmd_path)"
        fi
    done
}
