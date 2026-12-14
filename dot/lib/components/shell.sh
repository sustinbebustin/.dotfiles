# zsh as the login shell, registered in /etc/shells first: Homebrew's (the zsh
# on PATH) on macOS, apt's on Linux.
__define_component shell all optional "Default shell (zsh)"

# apt's zsh. On Linux the login shell is this one by path, not the zsh first on
# PATH, which can be a leftover Linuxbrew zsh while it is still on PATH.
LINUX_ZSH_PATH="/usr/bin/zsh"

component_shell_install() {
    local zsh_path
    if ! zsh_path="$(__zsh_path)"; then
        __print_error "zsh is not installed (run: ${SCRIPT_NAME} init --only packages)"
        return 1
    fi
    if [[ "$(__login_shell)" == "$zsh_path" ]]; then
        __print_success "zsh is already the login shell (${zsh_path})"
        return 0
    fi

    __print_info "Setting ${zsh_path} as the login shell..."
    if ! grep -qxF "$zsh_path" /etc/shells; then
        echo "$zsh_path" | __as_root tee -a /etc/shells >/dev/null || return 1
    fi
    local user
    user="$(id -un)"
    if [[ "$(id -u)" -eq 0 ]]; then
        chsh -s "$zsh_path" "$user" || return 1
    elif [[ "${DOT_HEADLESS:-false}" == "true" || ! -t 0 ]]; then
        # chsh asks for the user's password; sudo -n fails instead of asking.
        if ! sudo -n chsh -s "$zsh_path" "$user"; then
            __print_warning "Could not change the login shell without a password; run: chsh -s ${zsh_path}"
            return 0
        fi
    else
        chsh -s "$zsh_path" || return 1
    fi
    __print_success "Login shell set to ${zsh_path} (takes effect at the next login)"
}

component_shell_check() {
    local zsh_path login_shell
    login_shell="$(__login_shell)"
    if ! zsh_path="$(__zsh_path)"; then
        __print_warning "zsh is not installed (run: ${SCRIPT_NAME} init --only packages)"
    elif [[ "$login_shell" == "$zsh_path" ]]; then
        __print_success "zsh is the login shell (${zsh_path})"
    else
        __print_warning "Login shell is ${login_shell:-unknown}, not ${zsh_path} (run: ${SCRIPT_NAME} init --only shell)"
    fi
}

# Print the zsh to use as the login shell; fail when it is not installed.
__zsh_path() {
    if [[ "$DOT_OS" == "darwin" ]]; then
        command -v zsh
    elif [[ -x "$LINUX_ZSH_PATH" ]]; then
        echo "$LINUX_ZSH_PATH"
    else
        return 1
    fi
}

# Print this user's login shell from the user database ($SHELL lags until the
# next login, and docker exec leaves it unset).
__login_shell() {
    local user
    user="$(id -un)"
    if [[ "$DOT_OS" == "darwin" ]]; then
        dscl . -read "/Users/${user}" UserShell 2>/dev/null | awk '{ print $2 }'
    else
        getent passwd "$user" | cut -d: -f7
    fi
}
