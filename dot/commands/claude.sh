# dot claude: register, unregister, and list extra Claude Code accounts (the
# claude_accounts component links them).

cmd_claude_usage() {
    cat << EOF
USAGE:
    ${SCRIPT_NAME} claude [list|add|remove|help] [NAME]

The default account (~/.claude, run as 'claude') is always linked. Each extra
account NAME gets ~/.claude-NAME -- its own login, the shared config and
session history -- and a shell function NAME that runs claude as it.
Accounts are per-machine, listed in $(__tilde "$CLAUDE_ACCOUNTS_FILE").

SUBCOMMANDS:
    list            Show accounts (default)
    add NAME        Register an account and link config into ~/.claude-NAME
    remove NAME     Unregister and unlink; keeps the account's login and files

EXAMPLES:
    ${SCRIPT_NAME} claude add work
    ${SCRIPT_NAME} claude remove work
EOF
}

cmd_claude() {
    local subcommand="${1:-list}"
    shift || true

    case "$subcommand" in
        add) __claude_command_add "$@" ;;
        remove) __claude_command_remove "$@" ;;
        list) __require_no_args "claude list" "$@" && __claude_command_list ;;
        help|-h|--help) cmd_claude_usage ;;
        *)
            __print_error "Unknown claude subcommand: ${subcommand}"
            __print_info "Run '${SCRIPT_NAME} claude help' for usage"
            return 1
            ;;
    esac
}

__claude_command_add() {
    local name="${1:-}" dir
    if [[ -z "$name" ]]; then
        __print_error "Account name required"
        __print_info "Usage: ${SCRIPT_NAME} claude add NAME"
        return 1
    fi
    if ! __claude_account_name_valid "$name"; then
        __print_error "Invalid account name '$name': use lowercase letters, digits and '-', starting with a letter"
        return 1
    fi
    if ! __command_exists stow; then
        __print_error "GNU Stow is not installed (run: ${SCRIPT_NAME} init --only packages); nothing was registered"
        return 1
    fi
    dir="$(__claude_account_dir "$name")"

    if __claude_account_registered "$name"; then
        __print_info "Claude account '$name' is already registered; relinking $(__tilde "$dir")"
    else
        if __command_exists "$name"; then
            __print_error "'$name' is already a command ($(command -v "$name")); the account's shell function would shadow it. Pick another name; nothing was registered"
            return 1
        fi
        mkdir -p "$(dirname "$CLAUDE_ACCOUNTS_FILE")"
        # Keep a hand-edited file without a trailing newline from gluing
        # this name onto its last line.
        if [[ -s "$CLAUDE_ACCOUNTS_FILE" && -n "$(tail -c 1 "$CLAUDE_ACCOUNTS_FILE")" ]]; then
            printf '\n' >> "$CLAUDE_ACCOUNTS_FILE"
        fi
        printf '%s\n' "$name" >> "$CLAUDE_ACCOUNTS_FILE"
        __print_success "Registered Claude account '$name' in $(__tilde "$CLAUDE_ACCOUNTS_FILE")"
    fi

    __sync_settings "$CLAUDE_PKG_DIR" || true
    __stow_claude_account "$name" || return 1
    __print_info "Open a new shell, then run '$name' to log in (it takes the same args as claude)"
}

__claude_command_remove() {
    local name="${1:-}" dir tmp
    if [[ -z "$name" ]]; then
        __print_error "Account name required"
        __print_info "Usage: ${SCRIPT_NAME} claude remove NAME"
        return 1
    fi
    if ! __claude_account_registered "$name"; then
        __print_warning "No Claude account '$name' registered in $(__tilde "$CLAUDE_ACCOUNTS_FILE")"
        return 0
    fi
    if ! __command_exists stow; then
        __print_error "GNU Stow is not installed (run: ${SCRIPT_NAME} init --only packages); '$name' is still registered and linked"
        return 1
    fi
    dir="$(__claude_account_dir "$name")"

    __unlink_claude_account "$name"
    tmp="$(mktemp "${CLAUDE_ACCOUNTS_FILE}.XXXXXX")"
    grep -Fxv -- "$name" "$CLAUDE_ACCOUNTS_FILE" > "$tmp" || true
    mv "$tmp" "$CLAUDE_ACCOUNTS_FILE"
    __print_success "Removed Claude account '$name' and unlinked the shared config from $(__tilde "$dir")"
    if [[ -d "$dir" ]]; then
        __print_info "Its login and settings are kept in $(__tilde "$dir"); '${SCRIPT_NAME} claude add $name' restores it (delete it for good: rm -rf $(__tilde "$dir"))"
    fi
    __print_info "Open a new shell to drop the '$name' function"
}

__claude_command_list() {
    printf '%-16s %s\n' "default" "$(__tilde "$CLAUDE_HOME_DIR")"
    local name dir
    while IFS= read -r name; do
        dir="$(__claude_account_dir "$name")"
        if [[ -d "$dir" ]]; then
            printf '%-16s %s\n' "$name" "$(__tilde "$dir")"
        else
            printf '%-16s %s (not linked; run: %s stow)\n' "$name" "$(__tilde "$dir")" "$SCRIPT_NAME"
        fi
    done < <(__claude_accounts)
}
