# The GitHub SSH key (~/.ssh/id_ed25519, the key ssh tries by default, so
# ~/.ssh/config is never touched). Interactive runs let ssh-keygen ask for a
# passphrase; --headless and non-tty runs generate one without, so a VM gets a
# key unattended. When gh is logged in with the admin:public_key scope the key
# is registered on GitHub; otherwise the public key is printed. Once GitHub
# accepts the key, the dotfiles remote moves from HTTPS to SSH. Runs after
# stow, so the email comes from the tracked git config.
__define_component ssh_key all optional "GitHub SSH key"

SSH_KEY_PATH="${HOME}/.ssh/id_ed25519"

component_ssh_key_install() {
    if [[ -f "$SSH_KEY_PATH" ]]; then
        __print_success "SSH key already exists at ${SSH_KEY_PATH}"
    else
        __generate_ssh_key || return 1
    fi

    local title
    title="$(hostname -s 2>/dev/null || hostname)"
    if __github_accepts_ssh_key; then
        __print_success "GitHub accepts this machine's SSH key"
    elif ! __add_github_ssh_key_with_gh "${SSH_KEY_PATH}.pub" "$title"; then
        __print_github_key_hint "${SSH_KEY_PATH}.pub" "$title"
    fi
    __use_ssh_remote_for_dotfiles
}

component_ssh_key_update() {
    if [[ ! -f "$SSH_KEY_PATH" ]]; then
        __print_warning "No SSH key at ${SSH_KEY_PATH} (run: ${SCRIPT_NAME} init --only ssh_key)"
        return 0
    fi
    __use_ssh_remote_for_dotfiles
}

component_ssh_key_check() {
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} init --only ssh_key" \
        "SSH key exists at ${SSH_KEY_PATH}" test -f "$SSH_KEY_PATH"
}

__generate_ssh_key() {
    local email
    email="$(git config --global user.email 2>/dev/null || true)"
    if [[ -z "$email" ]]; then
        __print_error "No git user.email set, so the key has no comment to carry; run '${SCRIPT_NAME} stow' (it links the git config) and retry"
        return 1
    fi
    mkdir -p "${HOME}/.ssh"
    chmod 700 "${HOME}/.ssh"

    local passphrase_args=()
    if [[ "${DOT_HEADLESS:-false}" == "true" || ! -t 0 ]]; then
        passphrase_args=(-N "")
    fi
    __print_info "Generating an ed25519 SSH key for ${email}..."
    if ! ssh-keygen -q -t ed25519 -C "$email" -f "$SSH_KEY_PATH" ${passphrase_args[@]+"${passphrase_args[@]}"}; then
        __print_error "ssh-keygen failed; no key was written to ${SSH_KEY_PATH}"
        return 1
    fi
    __print_success "SSH key generated at ${SSH_KEY_PATH}"
}

# True when GitHub accepts this machine's SSH key (ssh -T always exits 1 there).
__github_accepts_ssh_key() {
    local greeting
    # Not a pipe: under pipefail, ssh's exit 1 would fail it even on success.
    greeting="$(ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -T git@github.com </dev/null 2>&1 || true)"
    [[ "$greeting" == *"successfully authenticated"* ]]
}

# Register a public key on GitHub as an authentication key. Needs gh logged in
# with the key scope (gh auth refresh -h github.com -s admin:public_key).
# Returns 1 without changing anything when gh or the scope is missing.
__add_github_ssh_key_with_gh() {
    local pub_file="$1" title="$2" out auth_status
    __command_exists gh || return 1
    auth_status="$(gh auth status -h github.com 2>&1)" || return 1
    [[ "$auth_status" == *admin:public_key* ]] || return 1
    if out="$(gh ssh-key add "$pub_file" --title "$title" --type authentication 2>&1)"; then
        __print_success "Added the key to GitHub (${title})"
    elif [[ "$out" == *"already"* ]]; then
        __print_success "The key is already on GitHub"
    else
        __print_warning "gh ssh-key add failed: ${out}"
        return 1
    fi
}

__print_github_key_hint() {
    local pub_file="$1" title="$2"
    __print_info "Add this key to GitHub as an authentication key (title: ${title}):"
    echo "    $(cat "$pub_file")"
    echo "    https://github.com/settings/ssh/new, or: gh auth refresh -h github.com -s admin:public_key"
    echo "    then rerun: ${SCRIPT_NAME} init --only ssh_key"
}

# Switch the dotfiles remote from HTTPS to SSH once GitHub accepts this machine's key.
__use_ssh_remote_for_dotfiles() {
    local url
    url="$(git -C "$DOTFILES_DIR" remote get-url origin 2>/dev/null)" || return 0
    [[ "$url" == https://github.com/* ]] || return 0
    local ssh_url="git@github.com:${url#https://github.com/}"
    if __github_accepts_ssh_key; then
        git -C "$DOTFILES_DIR" remote set-url origin "$ssh_url"
        __print_success "Dotfiles remote now uses SSH (${ssh_url})"
    else
        __print_info "GitHub does not accept this machine's SSH key yet; the dotfiles remote stays on HTTPS"
    fi
}
