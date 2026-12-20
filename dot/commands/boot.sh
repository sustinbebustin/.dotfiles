# dot boot: reboot once into another OS on this machine by setting the UEFI
# BootNext variable to that OS's boot entry.
#
# BootNext is the only thing this writes. It never mounts the EFI system
# partition, installs a bootloader, or changes BootOrder: on a multi-boot box
# the ESP is shared, and one OS's bootloader install can overwrite another's
# loader (Ubuntu's grub-install replaces \EFI\BOOT\BOOTX64.EFI). Firmware may
# also rewrite BootOrder on its own, while BootNext is honored once, so the boot
# after the chosen one returns to the firmware's default.
#
# Targets are per-machine, kept outside the repo in DOT_BOOT_TARGETS_FILE as
# "NAME<TAB>LABEL" lines. They name an entry by its UEFI label, not its
# Boot#### number, because installing another OS can renumber the entries.

DOT_BOOT_TARGETS_FILE="${XDG_CONFIG_HOME:-$HOME/.config}/dot/boot-targets"
# Subcommands, which therefore cannot name a target.
DOT_BOOT_SUBCOMMANDS=$'list\nadd\nremove\nclear\nhelp'

cmd_boot_usage() {
    cat << EOF
USAGE:
    ${SCRIPT_NAME} boot [list|add|remove|clear|help] [ARGS]
    ${SCRIPT_NAME} boot NAME

Reboot once into another OS on this machine (Linux, UEFI). '${SCRIPT_NAME} boot NAME'
asks first, sets the UEFI BootNext variable to NAME's boot entry, and reboots;
the boot after that returns to the firmware's default. Nothing else changes:
not BootOrder, the EFI system partition, or any bootloader.

Each target maps NAME to the label of a UEFI boot entry (see 'efibootmgr').
Targets are per-machine, listed in $(__tilde "$DOT_BOOT_TARGETS_FILE").

SUBCOMMANDS:
    list               Show targets, their boot entries, and a pending BootNext (default)
    add NAME [LABEL]   Map NAME to the boot entry labeled LABEL (default: NAME)
    remove NAME        Forget a target
    clear              Cancel a BootNext that is set but not yet booted
    NAME               Reboot into NAME once

EXAMPLES:
    ${SCRIPT_NAME} boot add proxmox
    ${SCRIPT_NAME} boot add arch "Linux Boot Manager"
    ${SCRIPT_NAME} boot proxmox
EOF
}

cmd_boot() {
    local subcommand="${1:-list}"
    shift || true

    case "$subcommand" in
        list) __require_no_args "boot list" "$@" && __boot_command_list ;;
        add) __boot_command_add "$@" ;;
        remove) __boot_command_remove "$@" ;;
        clear) __require_no_args "boot clear" "$@" && __boot_command_clear ;;
        help|-h|--help) cmd_boot_usage ;;
        *) __boot_command_reboot "$subcommand" "$@" ;;
    esac
}

__boot_command_list() {
    local targets listing name label number entry next
    targets="$(__boot_targets)"
    if [[ -z "$targets" ]]; then
        __print_info "No boot targets on this machine; add one: ${SCRIPT_NAME} boot add NAME [LABEL] (labels: efibootmgr)"
        return 0
    fi
    # Without efibootmgr (its error is printed) the targets still list.
    listing="$(__boot_efi_listing)" || listing=""

    while IFS=$'\t' read -r name label; do
        if [[ -z "$listing" ]]; then
            entry="entry unknown"
        elif number="$(__boot_entry_number "$label" "$listing" 2>/dev/null)"; then
            entry="Boot${number}"
        else
            entry="no unique UEFI entry"
        fi
        printf '%-16s %-24s %s\n' "$name" "\"${label}\"" "$entry"
    done <<< "$targets"

    next="$(__boot_next "$listing")"
    if [[ -n "$next" ]]; then
        __print_info "BootNext is set: Boot${next} starts on the next boot (cancel: ${SCRIPT_NAME} boot clear)"
    fi
}

__boot_command_add() {
    local name="${1:-}" label="${2:-${1:-}}" number
    if [[ -z "$name" || $# -gt 2 ]]; then
        __print_error "Usage: ${SCRIPT_NAME} boot add NAME [LABEL]"
        return 1
    fi
    __boot_check_name "$name" || return 1
    if [[ "$label" == *$'\t'* || "$label" == *$'\n'* ]]; then
        __print_error "A boot entry label cannot contain a tab or newline; nothing was registered"
        return 1
    fi
    if ! number="$(__boot_entry_number "$label")"; then
        __print_info "Nothing was registered"
        return 1
    fi

    __boot_write_targets "$name" "$label"
    __print_success "Boot target '${name}' -> \"${label}\" (Boot${number}) in $(__tilde "$DOT_BOOT_TARGETS_FILE")"
    __print_info "Reboot into it once with: ${SCRIPT_NAME} boot ${name}"
}

__boot_command_remove() {
    local name="${1:-}"
    if [[ -z "$name" || $# -gt 1 ]]; then
        __print_error "Usage: ${SCRIPT_NAME} boot remove NAME"
        return 1
    fi
    if ! __boot_target_label "$name" >/dev/null; then
        __print_warning "No boot target '${name}' in $(__tilde "$DOT_BOOT_TARGETS_FILE")"
        return 0
    fi
    __boot_write_targets "$name"
    __print_success "Removed boot target '${name}'"
}

__boot_command_clear() {
    local listing next
    listing="$(__boot_efi_listing)" || return 1
    next="$(__boot_next "$listing")"
    if [[ -z "$next" ]]; then
        __print_info "No BootNext is set; nothing to clear"
        return 0
    fi
    if ! __as_root efibootmgr --delete-bootnext >/dev/null; then
        __print_error "efibootmgr could not delete BootNext; the next boot may still go to Boot${next} (check: efibootmgr)"
        return 1
    fi
    __print_success "Cleared BootNext (was Boot${next}); the next boot uses the firmware's default"
}

__boot_command_reboot() {
    local name="$1" label listing number next
    shift
    if [[ $# -gt 0 ]]; then
        __print_error "Unexpected argument for 'boot ${name}': $1. Nothing was changed"
        __print_info "Run '${SCRIPT_NAME} boot --help' for usage"
        return 1
    fi
    if ! label="$(__boot_target_label "$name")"; then
        __print_error "No boot target '${name}' in $(__tilde "$DOT_BOOT_TARGETS_FILE"). Nothing was changed"
        __print_info "See the targets with '${SCRIPT_NAME} boot list', or add one: ${SCRIPT_NAME} boot add ${name} [LABEL]"
        return 1
    fi
    if ! listing="$(__boot_efi_listing)"; then
        __print_info "Nothing was changed"
        return 1
    fi
    if ! number="$(__boot_entry_number "$label" "$listing")"; then
        __print_info "Nothing was changed. Point the target at an entry: ${SCRIPT_NAME} boot add ${name} LABEL"
        return 1
    fi

    if ! __confirm "Reboot into ${name} (Boot${number} \"${label}\") once?" n; then
        __print_info "Nothing was changed"
        return 0
    fi

    if ! __as_root efibootmgr --bootnext "$number" >/dev/null; then
        __print_error "efibootmgr could not set BootNext to Boot${number}. Not rebooting"
        return 1
    fi
    listing="$(__boot_efi_listing)" || listing=""
    next="$(__boot_next "$listing")"
    if [[ "$next" != "$number" ]]; then
        __print_error "BootNext reads '${next:-unset}' after setting it to ${number}. Not rebooting; check efibootmgr (cancel a stray BootNext: ${SCRIPT_NAME} boot clear)"
        return 1
    fi

    __print_success "BootNext set to Boot${number} (\"${label}\"). Rebooting now; the boot after this returns to the firmware's default"
    __as_root systemctl reboot
}

# True when $1 can name a target: not a subcommand, and safe as a file field.
__boot_target_name_valid() {
    [[ "$1" =~ ^[a-z][a-z0-9-]*$ ]] && ! __list_contains "$1" "$DOT_BOOT_SUBCOMMANDS"
}

# Like __boot_target_name_valid, but says why a name is refused.
__boot_check_name() {
    if __list_contains "$1" "$DOT_BOOT_SUBCOMMANDS"; then
        __print_error "'$1' is a '${SCRIPT_NAME} boot' subcommand, so it cannot name a target; nothing was registered"
        return 1
    fi
    if ! __boot_target_name_valid "$1"; then
        __print_error "Invalid target name '$1': use lowercase letters, digits and '-', starting with a letter; nothing was registered"
        return 1
    fi
}

# Print the registered targets as "NAME<TAB>LABEL" lines. Blank lines and
# '#' comments are skipped; any other line that is not a valid NAME, a tab,
# and a label (a hand edit gone wrong) is reported and skipped.
__boot_targets() {
    [[ -f "$DOT_BOOT_TARGETS_FILE" ]] || return 0
    local line name label
    while IFS= read -r line || [[ -n "$line" ]]; do
        [[ -n "$line" && "$line" != \#* ]] || continue
        name="${line%%$'\t'*}"
        label="${line#*$'\t'}"
        if [[ "$line" == *$'\t'* && -n "$label" ]] && __boot_target_name_valid "$name"; then
            printf '%s\t%s\n' "$name" "$label"
        else
            __print_warning "Ignoring malformed line '${line}' in $(__tilde "$DOT_BOOT_TARGETS_FILE") (expected NAME<TAB>LABEL; fix or delete it)" >&2
        fi
    done < "$DOT_BOOT_TARGETS_FILE"
}

# Print the label registered for target $1, or fail when there is none.
__boot_target_label() {
    local name label
    while IFS=$'\t' read -r name label; do
        if [[ "$name" == "$1" ]]; then
            printf '%s\n' "$label"
            return 0
        fi
    done < <(__boot_targets)
    return 1
}

# Rewrite the targets file without target $1, then with "$1<TAB>$2" appended
# when a label $2 is given. Comments and other targets are kept.
__boot_write_targets() {
    local name="$1" label="${2:-}" tmp
    mkdir -p "$(dirname "$DOT_BOOT_TARGETS_FILE")"
    tmp="$(mktemp "${DOT_BOOT_TARGETS_FILE}.XXXXXX")"
    {
        if [[ -f "$DOT_BOOT_TARGETS_FILE" ]]; then
            awk -F'\t' -v name="$name" '$1 != name' "$DOT_BOOT_TARGETS_FILE"
        fi
        if [[ -n "$label" ]]; then
            printf '%s\t%s\n' "$name" "$label"
        fi
    } > "$tmp"
    mv "$tmp" "$DOT_BOOT_TARGETS_FILE"
}

# Print efibootmgr's listing of the UEFI boot variables, or say why it can't
# be read and fail. Reading needs no root.
__boot_efi_listing() {
    if [[ "$DOT_OS" != "linux" ]]; then
        __print_error "'${SCRIPT_NAME} boot' works only on Linux booted with UEFI; this machine runs ${DOT_OS}"
        return 1
    fi
    if ! __command_exists efibootmgr; then
        __print_error "efibootmgr is not installed; install it with the package manager (apt: sudo apt install efibootmgr)"
        return 1
    fi
    if ! efibootmgr; then
        __print_error "efibootmgr could not read the UEFI boot entries (is this machine booted with UEFI?)"
        return 1
    fi
}

# Print "NUMBER<TAB>LABEL" for each boot entry in efibootmgr listing $1, whose
# lines read "Boot0002* proxmox<TAB>HD(...)" ('*' marks an active entry).
__boot_entries() {
    local line rest re='^Boot([0-9A-Fa-f]{4})\*? (.*)$'
    while IFS= read -r line; do
        [[ "$line" =~ $re ]] || continue
        rest="${BASH_REMATCH[2]}"
        printf '%s\t%s\n' "${BASH_REMATCH[1]}" "${rest%%$'\t'*}"
    done <<< "$1"
}

# Print the number of the one boot entry labeled exactly $1, from listing $2
# (default: read efibootmgr). With no such entry, or several, say so and fail.
__boot_entry_number() {
    local wanted="$1" listing number label matches="" count=0 labels=""
    if [[ $# -ge 2 ]]; then
        listing="$2"
    else
        listing="$(__boot_efi_listing)" || return 1
    fi

    while IFS=$'\t' read -r number label; do
        labels="${labels:+${labels}, }${label}"
        if [[ "$label" == "$wanted" ]]; then
            matches="${matches:+${matches} }${number}"
            count=$((count + 1))
        fi
    done < <(__boot_entries "$listing")

    case "$count" in
        1) printf '%s\n' "$matches" ;;
        0)
            __print_error "There is no UEFI boot entry labeled \"${wanted}\" (entries: ${labels:-none})"
            return 1
            ;;
        *)
            __print_error "Several UEFI boot entries are labeled \"${wanted}\" (${matches}), so ${SCRIPT_NAME} boot can't tell which to use"
            return 1
            ;;
    esac
}

# Print the BootNext entry number from efibootmgr listing $1, or nothing.
__boot_next() {
    sed -n 's/^BootNext: *//p' <<< "$1"
}
