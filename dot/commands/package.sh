# dot package: edit this machine's package list (packages/Brewfile on macOS,
# packages/apt on Debian/Ubuntu) and install or uninstall through the package
# manager adapter (dot/lib/package-manager.sh).

cmd_package_usage() {
    cat << EOF
USAGE:
    ${SCRIPT_NAME} package [list|add|remove|help] [ARGS]

SUBCOMMANDS:
    list                List packages and whether they are installed (default)
    add NAME [TYPE]     Install a package and add it to the list
    remove NAME         Remove a package from the list; asks before uninstalling

TYPE is brew or cask on macOS (detected when omitted), apt on Linux. The list
is packages/Brewfile on macOS and packages/apt on Debian/Ubuntu.

EXAMPLES:
    ${SCRIPT_NAME} package add ripgrep
    ${SCRIPT_NAME} package add ghostty cask
    ${SCRIPT_NAME} package remove ripgrep
EOF
}

cmd_package() {
    local subcommand="${1:-list}"
    shift || true

    case "$subcommand" in
        add) __package_command_add "$@" ;;
        remove) __package_command_remove "$@" ;;
        list) __package_command_list "$@" ;;
        help|-h|--help) cmd_package_usage ;;
        *)
            __print_error "Unknown package subcommand: ${subcommand}"
            __print_info "Run '${SCRIPT_NAME} package help' for usage"
            return 1
            ;;
    esac
}

__package_command_add() {
    local package_name="${1:-}"
    local package_type="${2:-auto}"
    if [[ -z "$package_name" || "$package_name" == -* ]]; then
        __print_error "Package name required"
        __print_info "Usage: ${SCRIPT_NAME} package add NAME [TYPE]"
        return 1
    fi
    if [[ $# -gt 2 ]]; then
        __print_error "Too many arguments for package add"
        return 1
    fi

    __require_package_manager || return 1
    local list_file
    list_file="$(__package_list_file)" || return 1

    if [[ "$package_type" == "auto" ]]; then
        package_type="$(__package_detect_type "$package_name")"
    fi
    if ! __package_type_is_supported "$package_type"; then
        __print_error "Package type '${package_type}' does not work here; expected: $(__package_types | tr '\n' ' ')"
        return 1
    fi
    if __package_list_entry_type "$list_file" "$package_name" >/dev/null; then
        __print_warning "Package '${package_name}' is already in $(basename "$list_file")"
        return 0
    fi

    __print_header "Adding ${package_type} package: ${package_name}"
    if ! __package_install "$package_type" "$package_name"; then
        __print_error "Failed to install ${package_name}; $(basename "$list_file") is unchanged"
        return 1
    fi
    __package_list_add "$list_file" "$package_type" "$package_name" || return 1
    __print_success "Added '${package_name}' to $(basename "$list_file")"
}

__package_command_remove() {
    local package_name="${1:-}"
    if [[ -z "$package_name" ]]; then
        __print_error "Package name required"
        __print_info "Usage: ${SCRIPT_NAME} package remove NAME"
        return 1
    fi
    if [[ $# -gt 1 ]]; then
        __print_error "Too many arguments for package remove"
        return 1
    fi

    local list_file removed_type
    list_file="$(__package_list_file)" || return 1
    if ! removed_type="$(__package_list_remove "$list_file" "$package_name")"; then
        __print_warning "Package '${package_name}' is not in $(basename "$list_file")"
        return 0
    fi
    __print_success "Removed '${package_name}' from $(basename "$list_file")"

    if __confirm "Uninstall '${package_name}' from this machine?" "n"; then
        if __package_uninstall "$removed_type" "$package_name"; then
            __print_success "Uninstalled ${package_name}"
        else
            __print_warning "Failed to uninstall ${package_name} (something may depend on it)"
        fi
    else
        __print_info "Removed from the package list but left installed"
    fi
}

__package_command_list() {
    __require_no_args "package list" "$@" || return 1
    __require_package_manager || return 1
    local list_file
    list_file="$(__package_list_file)" || return 1
    if [[ ! -f "$list_file" ]]; then
        __print_error "Package list not found: ${list_file}"
        return 1
    fi

    local entries entry_type entry_name status
    echo -e "${BOLD}Packages ($(basename "$list_file")):${RESET}"
    entries="$(__read_package_list "$list_file")"
    if [[ -z "$entries" ]]; then
        __print_info "No packages"
        return 0
    fi
    while IFS=$'\t' read -r entry_type entry_name; do
        status=0
        __package_is_installed "$entry_type" "$entry_name" || status=$?
        case "$status" in
            0) __print_success "${entry_name} ${CYAN}(${entry_type})${RESET}" ;;
            1) __print_error "${entry_name} ${CYAN}(${entry_type})${RESET} not installed" ;;
            *) return 1 ;;
        esac
    done <<< "$entries"
}
