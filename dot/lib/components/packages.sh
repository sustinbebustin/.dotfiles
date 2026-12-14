# Packages from this machine's package list (package-lists.sh):
# packages/Brewfile on macOS, packages/apt on Debian/Ubuntu.
__define_component packages all required "Packages (Brewfile or apt)"

# Debian renames these commands to avoid clashes; the shell config calls them
# by their usual names. "<usual>:<debian>"
DEBIAN_COMMAND_RENAMES=("fd:fdfind" "bat:batcat")

# Where Linuxbrew lives when an older dot installed it. dot no longer uses it.
LINUXBREW_PREFIX="/home/linuxbrew/.linuxbrew"

component_packages_install() {
    __require_package_manager || return 1
    DOT_FAILED_PACKAGES=()

    if [[ "$DOT_PACKAGE_MANAGER" == "apt" ]]; then
        __package_refresh_index || return 1
    fi

    local list_file
    list_file="$(__package_list_file)" || return 1
    __install_package_list "$list_file" || return 1
    __save_failed_packages

    if [[ "$DOT_PACKAGE_MANAGER" == "apt" ]]; then
        __link_debian_renames
    fi
}

# Asks first: the update is slow, and apt needs sudo.
component_packages_update() {
    __require_package_manager || return 1
    if ! __package_update_confirmed; then
        __print_info "Skipped the package update"
        return 0
    fi
    if [[ "$DOT_PACKAGE_MANAGER" == "brew" ]]; then
        __update_brewfile_packages
        return
    fi
    # apt-get install upgrades listed packages and installs new ones.
    component_packages_install
}

component_packages_check() {
    __require_package_manager || return 1
    __doctor_check "git is installed" __command_exists git || return 1

    local list_file missing
    list_file="$(__package_list_file)" || return 1
    if [[ ! -f "$list_file" ]]; then
        __print_error "Package list not found: ${list_file}"
        return 1
    fi
    missing="$(__find_missing_packages "$list_file")" || return 1
    if [[ -z "$missing" ]]; then
        __print_success "Every package in $(basename "$list_file") is installed"
    else
        __print_warning "Not installed from $(basename "$list_file") (run: ${SCRIPT_NAME} init --only packages):"
        tr '\t' ' ' <<< "$missing" | sed 's/^/    /'
    fi

    if [[ "$DOT_PACKAGE_MANAGER" == "apt" ]]; then
        __doctor_check --warn --hint "run: ${SCRIPT_NAME} init --only packages" \
            "Debian's renamed commands are linked in ~/.local/bin" __debian_renames_linked
        __doctor_check --warn --hint "dot no longer uses it and .zshenv leaves it off PATH; remove it when nothing needs it: https://github.com/Homebrew/install#uninstall-homebrew" \
            "No leftover Linuxbrew at ${LINUXBREW_PREFIX}" test ! -d "$LINUXBREW_PREFIX"
    fi
}

# Upgrade only the packages declared in the Brewfile, leaving everything else
# installed at its current version. Entries that are not installed are kept
# out of `brew upgrade`, which fails on them and would abort the whole run,
# and installed through `brew bundle` instead.
__update_brewfile_packages() {
    local list_file
    list_file="$(__package_list_file)" || return 1

    if ! __package_refresh_index; then
        __print_error "brew update failed; packages left unchanged"
        return 1
    fi

    local formulas=() casks=() missing=()
    local entry_type entry_name status
    while IFS=$'\t' read -r entry_type entry_name; do
        status=0
        __package_is_installed "$entry_type" "$entry_name" || status=$?
        case "$status:$entry_type" in
            0:brew) formulas+=("$entry_name") ;;
            0:cask) casks+=("$entry_name") ;;
            1:*) missing+=("$entry_name") ;;
            *) return 1 ;;
        esac
    done < <(__read_package_list "$list_file")

    local result=0
    if [[ ${#formulas[@]} -gt 0 ]] && ! brew upgrade --formula "${formulas[@]}"; then
        __print_error "Failed to upgrade one or more Brewfile formulas"
        result=1
    fi
    if [[ ${#casks[@]} -gt 0 ]] && ! brew upgrade --cask "${casks[@]}"; then
        __print_error "Failed to upgrade one or more Brewfile casks"
        result=1
    fi
    if [[ ${#missing[@]} -gt 0 ]]; then
        __print_info "New Brewfile packages: ${missing[*]}"
        DOT_FAILED_PACKAGES=()
        __install_package_list "$list_file" || result=1
        __save_failed_packages
    fi

    if [[ $result -eq 0 ]]; then
        __print_success "Brewfile packages updated"
    else
        __print_info "Rerun '${SCRIPT_NAME} update --only packages' or upgrade the listed packages by hand"
    fi
    return $result
}

# Link ~/.local/bin/<usual> to Debian's renamed command when the usual name is
# not already on PATH.
# Another command by the usual name elsewhere on PATH (a leftover Linuxbrew)
# does not count: ~/.local/bin comes first, so the link wins over it. A real
# file already at the link path is the user's and is left alone.
__link_debian_renames() {
    local rename usual debian_path link
    mkdir -p "${HOME}/.local/bin"
    for rename in "${DEBIAN_COMMAND_RENAMES[@]}"; do
        usual="${rename%%:*}"
        __debian_rename_target "$rename" || continue
        debian_path="$DEBIAN_RENAME_TARGET"
        link="${HOME}/.local/bin/${usual}"
        [[ "$(readlink "$link" 2>/dev/null)" == "$debian_path" ]] && continue
        if [[ -e "$link" && ! -L "$link" ]]; then
            __print_warning "Not linking ~/.local/bin/${usual} -> ${debian_path}: a file is already there"
            continue
        fi
        ln -sfn "$debian_path" "$link"
        __print_success "Linked ~/.local/bin/${usual} -> ${debian_path}"
    done
}

# Succeed when every renamed command that is installed has its link.
__debian_renames_linked() {
    local rename
    for rename in "${DEBIAN_COMMAND_RENAMES[@]}"; do
        __debian_rename_target "$rename" || continue
        [[ "$(readlink "${HOME}/.local/bin/${rename%%:*}" 2>/dev/null)" == "$DEBIAN_RENAME_TARGET" ]] || return 1
    done
}

# Set DEBIAN_RENAME_TARGET to the installed Debian command a "<usual>:<debian>"
# rename should link to. Fails when it is not installed, or when its package
# also ships the usual name (no link needed).
__debian_rename_target() {
    local usual="${1%%:*}" debian="${1#*:}"
    DEBIAN_RENAME_TARGET="$(command -v "$debian")" || return 1
    [[ ! -e "$(dirname "$DEBIAN_RENAME_TARGET")/${usual}" ]]
}
