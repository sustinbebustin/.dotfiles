# Package list files: what each machine should have installed.
#   packages/Brewfile   macOS: tap "x" / brew "x" / cask "x" (installed with brew bundle)
#   packages/apt        Debian/Ubuntu: one package name per line, # comments
# Entries are read as "<type><TAB><name>" where type is brew, cask, or apt.
# Installing them is package-manager.sh's job.

# Print this machine's package list file, or fail.
__package_list_file() {
    case "$DOT_PACKAGE_MANAGER" in
        brew) printf '%s\n' "${PACKAGES_DIR}/Brewfile" ;;
        apt) printf '%s\n' "${PACKAGES_DIR}/apt" ;;
        *)
            __print_error "No package list for this machine: dot supports macOS (Homebrew) and Debian/Ubuntu (apt)"
            return 1
            ;;
    esac
}

__package_list_is_brewfile() {
    [[ "$(basename "$1")" == Brewfile ]]
}

# Parse one Brewfile line into "<brew|cask><TAB><name>"; fails for other lines
# (taps, comments, blanks).
__parse_brewfile_entry() {
    local line="$1"

    [[ "$line" =~ ^[[:space:]]*# ]] && return 1
    [[ -z "${line//[[:space:]]/}" ]] && return 1

    if [[ "$line" =~ ^[[:space:]]*brew[[:space:]]+\"([^\"]+)\" ]]; then
        printf 'brew\t%s\n' "${BASH_REMATCH[1]}"
        return 0
    fi
    if [[ "$line" =~ ^[[:space:]]*cask[[:space:]]+\"([^\"]+)\" ]]; then
        printf 'cask\t%s\n' "${BASH_REMATCH[1]}"
        return 0
    fi
    return 1
}

# Parse one plain list line (apt) into its package name; fails for blank and
# comment lines.
__parse_plain_package_entry() {
    local line="${1%%#*}"
    line="${line//[[:space:]]/}"
    [[ -n "$line" ]] || return 1
    printf '%s\n' "$line"
}

# Print every entry of a package list file as "<type><TAB><name>".
__read_package_list() {
    local list_file="$1"
    local line parsed
    local plain_type
    plain_type="$(basename "$list_file")"

    [[ -f "$list_file" ]] || return 0
    while IFS= read -r line || [[ -n "$line" ]]; do
        if __package_list_is_brewfile "$list_file"; then
            parsed="$(__parse_brewfile_entry "$line")" || continue
            printf '%s\n' "$parsed"
        else
            parsed="$(__parse_plain_package_entry "$line")" || continue
            printf '%s\t%s\n' "$plain_type" "$parsed"
        fi
    done < "$list_file"
}

# Print the type of a package in a list file (brew, cask, apt), or fail.
__package_list_entry_type() {
    local list_file="$1"
    local package_name="$2"
    local entry_type entry_name
    while IFS=$'\t' read -r entry_type entry_name; do
        if [[ "$entry_name" == "$package_name" ]]; then
            printf '%s\n' "$entry_type"
            return 0
        fi
    done < <(__read_package_list "$list_file")
    return 1
}

# Add a package to a list file. A Brewfile entry goes in sorted position among
# entries of its type (formulas before casks); a plain list keeps its leading
# comment block and stays sorted.
__package_list_add() {
    local list_file="$1"
    local package_type="$2"
    local package_name="$3"

    mkdir -p "$(dirname "$list_file")"
    [[ -f "$list_file" ]] || touch "$list_file"

    local temp_file
    temp_file="$(mktemp)" || return 1

    if ! __package_list_is_brewfile "$list_file"; then
        {
            grep '^#' "$list_file" || true
            {
                __read_package_list "$list_file" | cut -f2
                printf '%s\n' "$package_name"
            } | sort -u
        } > "$temp_file"
        mv "$temp_file" "$list_file"
        return 0
    fi

    local package_line="${package_type} \"${package_name}\""
    local inserted=false
    local line parsed existing_type existing_name
    while IFS= read -r line || [[ -n "$line" ]]; do
        if [[ "$inserted" == false ]] && parsed="$(__parse_brewfile_entry "$line")"; then
            IFS=$'\t' read -r existing_type existing_name <<< "$parsed"
            if [[ "$existing_type" == "$package_type" && "$package_name" < "$existing_name" ]] ||
               [[ "$package_type" == "brew" && "$existing_type" == "cask" ]]; then
                printf '%s\n' "$package_line" >> "$temp_file"
                inserted=true
            fi
        fi
        printf '%s\n' "$line" >> "$temp_file"
    done < "$list_file"
    if [[ "$inserted" == false ]]; then
        printf '%s\n' "$package_line" >> "$temp_file"
    fi
    mv "$temp_file" "$list_file"
}

# Remove a package from a list file. Prints the removed entry's type; fails
# when the package is not in the file.
__package_list_remove() {
    local list_file="$1"
    local package_name="$2"
    local removed_type
    removed_type="$(__package_list_entry_type "$list_file" "$package_name")" || return 1

    local temp_file
    temp_file="$(mktemp)" || return 1
    local line parsed entry_name
    while IFS= read -r line || [[ -n "$line" ]]; do
        if __package_list_is_brewfile "$list_file"; then
            parsed="$(__parse_brewfile_entry "$line")" || parsed=""
            entry_name="${parsed#*$'\t'}"
        else
            entry_name="$(__parse_plain_package_entry "$line")" || entry_name=""
        fi
        [[ -n "$entry_name" && "$entry_name" == "$package_name" ]] && continue
        printf '%s\n' "$line" >> "$temp_file"
    done < "$list_file"
    mv "$temp_file" "$list_file"
    printf '%s\n' "$removed_type"
}
