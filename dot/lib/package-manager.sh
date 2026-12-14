# Package manager adapter: one set of verbs over Homebrew and apt. Every verb
# takes a package type (brew, cask, apt), so commands and components never
# branch on the OS to install or list packages.

# Packages that failed during this run, as "<type>:<name>"; see __save_failed_packages.
DOT_FAILED_PACKAGES=()

# `dot update` asks once whether to update packages; the packages and
# linux_releases steps both follow the answer ("yes" or "no").
DOT_PACKAGE_UPDATE_ANSWER=""

# Succeed when this run may update packages, asking the first time it's needed.
# Headless runs take the default (yes).
__package_update_confirmed() {
    if [[ -z "${DOT_PACKAGE_UPDATE_ANSWER:-}" ]]; then
        local what="Homebrew packages"
        [[ "$DOT_PACKAGE_MANAGER" == "apt" ]] && what="apt packages and Linux releases"
        if __confirm "Update ${what}?" "y"; then
            DOT_PACKAGE_UPDATE_ANSWER=yes
        else
            DOT_PACKAGE_UPDATE_ANSWER=no
        fi
    fi
    [[ "$DOT_PACKAGE_UPDATE_ANSWER" == "yes" ]]
}

# Print the package types this machine installs, one per line.
__package_types() {
    case "$DOT_PACKAGE_MANAGER" in
        brew) printf '%s\n' brew cask ;;
        apt) printf '%s\n' apt ;;
    esac
}

__package_type_is_supported() {
    __list_contains "$1" "$(__package_types)"
}

# Fail with a message unless this machine has a supported, installed package manager.
__require_package_manager() {
    case "$DOT_PACKAGE_MANAGER" in
        brew)
            if ! __command_exists brew; then
                __print_error "Homebrew is not installed (run: ${SCRIPT_NAME} init --only homebrew)"
                return 1
            fi
            ;;
        apt) ;;
        *)
            __print_error "Unsupported platform: dot supports macOS (Homebrew) and Debian/Ubuntu (apt)"
            return 1
            ;;
    esac
}

__unknown_package_type() {
    __print_error "Unknown package type '$1': expected brew, cask, or apt"
    return 1
}

# apt-get as root, never stopping to ask (tzdata and friends prompt otherwise).
__apt_get() {
    __as_root env DEBIAN_FRONTEND=noninteractive apt-get "$@"
}

# Install packages of one type: __package_install brew git fd
__package_install() {
    local package_type="$1"
    shift
    case "$package_type" in
        brew) brew install "$@" ;;
        cask) brew install --cask "$@" ;;
        apt) __apt_get install -y "$@" ;;
        *) __unknown_package_type "$package_type" ;;
    esac
}

# Uninstall packages of one type.
__package_uninstall() {
    local package_type="$1"
    shift
    case "$package_type" in
        brew) brew uninstall "$@" ;;
        cask) brew uninstall --cask "$@" ;;
        apt) __apt_get remove -y "$@" ;;
        *) __unknown_package_type "$package_type" ;;
    esac
}

# Print installed package names of one type, one per line.
__package_installed_names() {
    case "$1" in
        brew) brew list --formula -1 ;;
        cask) brew list --cask -1 ;;
        apt) dpkg-query -W -f='${db:Status-Status} ${Package}\n' | awk '$1 == "installed" { print $2 }' ;;
        *) __unknown_package_type "$1" ;;
    esac
}

# Print the package type for a name: Homebrew formula or cask by lookup,
# otherwise apt.
__package_detect_type() {
    local package_name="$1"
    if [[ "$DOT_PACKAGE_MANAGER" != "brew" ]]; then
        printf '%s\n' "$DOT_PACKAGE_MANAGER"
        return 0
    fi
    if brew info --json=v2 --formula "$package_name" >/dev/null 2>&1; then
        echo brew
    elif brew info --json=v2 --cask "$package_name" >/dev/null 2>&1; then
        echo cask
    else
        __print_warning "Package '${package_name}' is neither a formula nor a cask; assuming a formula"
        echo brew
    fi
}

# Refresh the package index (brew update, apt-get update).
__package_refresh_index() {
    case "$DOT_PACKAGE_MANAGER" in
        brew) brew update ;;
        apt) __apt_get update ;;
        *) __require_package_manager ;;
    esac
}

# Install every entry of a package list file in one batch; when the batch
# fails, retry one package at a time and record failures in DOT_FAILED_PACKAGES.
# For apt, installing an already-installed package upgrades it to the newest
# candidate, so this is also apt's update step.
__install_package_list() {
    local list_file="$1"
    local list_label
    list_label="$(basename "$list_file")"

    if [[ ! -f "$list_file" ]]; then
        __print_error "Package list not found: ${list_file}"
        return 1
    fi

    local batch_ok=false
    if __package_list_is_brewfile "$list_file"; then
        # brew bundle also applies the Brewfile's taps and `trusted:` options.
        brew bundle --file="$list_file" && batch_ok=true
    else
        local names=()
        local entry_type entry_name
        while IFS=$'\t' read -r entry_type entry_name; do
            names+=("$entry_name")
        done < <(__read_package_list "$list_file")
        __print_info "Installing ${#names[@]} ${DOT_PACKAGE_MANAGER} packages from ${list_label}..."
        if [[ ${#names[@]} -eq 0 ]] || __package_install "$DOT_PACKAGE_MANAGER" "${names[@]}"; then
            batch_ok=true
        fi
    fi
    __clear_package_cache

    if [[ "$batch_ok" == true ]]; then
        __print_success "All packages in ${list_label} are installed"
        return 0
    fi

    # One bad name fails the whole batch, so retry one at a time.
    __print_warning "Some packages in ${list_label} failed to install, trying individually..."
    local entry_type entry_name
    while IFS=$'\t' read -r entry_type entry_name; do
        if ! __package_install "$entry_type" "$entry_name" >/dev/null 2>&1; then
            __print_warning "Failed to install ${entry_type} package: ${entry_name}"
            DOT_FAILED_PACKAGES+=("${entry_type}:${entry_name}")
        fi
    done < <(__read_package_list "$list_file")
    __clear_package_cache
}

# Load the installed names of one package type into DOT_PACKAGE_CACHE__<type>,
# once per run.
__load_package_cache() {
    local package_type="$1"
    local cache_var="DOT_PACKAGE_CACHE__${package_type}"
    declare -p "$cache_var" >/dev/null 2>&1 && return 0

    local names
    names="$(__package_installed_names "$package_type")" || {
        __print_error "Failed to list installed ${package_type} packages"
        return 1
    }
    printf -v "$cache_var" '%s' "$names"
}

# Forget cached installed names (after installs).
__clear_package_cache() {
    unset DOT_PACKAGE_CACHE__brew DOT_PACKAGE_CACHE__cask DOT_PACKAGE_CACHE__apt
}

# Print the name a package manager lists a package under: brew list drops the
# tap from tap-qualified names (user/tap/name -> name).
__package_listed_name() {
    case "$1" in
        brew|cask) printf '%s\n' "${2##*/}" ;;
        *) printf '%s\n' "$2" ;;
    esac
}

# True when a package of a type is installed. Returns 2 when listing fails.
__package_is_installed() {
    __load_package_cache "$1" || return 2
    local cache_var="DOT_PACKAGE_CACHE__$1"
    __list_contains "$(__package_listed_name "$1" "$2")" "${!cache_var}"
}

# Print the entries of a package list that are not installed, as "<type><TAB><name>".
__find_missing_packages() {
    local list_file="$1"
    local entries entry_type entry_name status
    entries="$(__read_package_list "$list_file")"
    [[ -n "$entries" ]] || return 0
    while IFS=$'\t' read -r entry_type entry_name; do
        status=0
        __package_is_installed "$entry_type" "$entry_name" || status=$?
        case "$status" in
            0) ;;
            1) printf '%s\t%s\n' "$entry_type" "$entry_name" ;;
            *) return 1 ;;
        esac
    done <<< "$entries"
}

# Write DOT_FAILED_PACKAGES to packages/failed_packages_<time>_<pid>.txt for
# `dot retry-failed`, and print them.
__save_failed_packages() {
    [[ ${#DOT_FAILED_PACKAGES[@]} -eq 0 ]] && return 0

    __print_warning "Failed to install ${#DOT_FAILED_PACKAGES[@]} package(s):"
    printf '  - %s\n' "${DOT_FAILED_PACKAGES[@]}"

    local failed_file
    failed_file="${PACKAGES_DIR}/failed_packages_$(date +%Y%m%d_%H%M%S)_$$.txt"
    printf '%s\n' "${DOT_FAILED_PACKAGES[@]}" | sort -u > "$failed_file"
    __print_info "Failed packages saved to: ${failed_file} (retry with: ${SCRIPT_NAME} retry-failed)"
}
