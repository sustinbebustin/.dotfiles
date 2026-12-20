#!/usr/bin/env bats
# dot boot: the boot-target registry and the one-shot BootNext reboot, against
# stubbed efibootmgr, sudo and systemctl, so nothing touches the firmware.

setup() {
    load "../tests/test-helpers"
    load_dot_for_test
    DOT_OS="linux"
    EFI_BOOTNEXT_FILE="${DOT_TEST_TMP}/bootnext"
    REBOOT_LOG="${DOT_TEST_TMP}/reboots"
    EFI_ENTRIES=$'Boot0002* proxmox\tHD(2,GPT,d6d2)/File(\\EFI\\PROXMOX\\SHIMX64.EFI)\nBoot0003* UEFI OS\tHD(2,GPT,d6d2)/File(\\EFI\\BOOT\\BOOTX64.EFI)0000424f\nBoot0004* ubuntu\tHD(2,GPT,d6d2)/File(\\EFI\\UBUNTU\\SHIMX64.EFI)0000424f'
}

teardown() {
    cleanup_dot_test
}

# A firmware stand-in: lists EFI_ENTRIES and keeps BootNext in a file.
efibootmgr() {
    case "${1:-}" in
        --bootnext) printf '%s\n' "$2" > "$EFI_BOOTNEXT_FILE" ;;
        --delete-bootnext) rm -f "$EFI_BOOTNEXT_FILE" ;;
        "") ;;
        *) return 1 ;;
    esac
    [[ -f "$EFI_BOOTNEXT_FILE" ]] && printf 'BootNext: %s\n' "$(cat "$EFI_BOOTNEXT_FILE")"
    printf 'BootCurrent: 0004\nTimeout: 1 seconds\nBootOrder: 0004,0003,0002\n%s\n' "$EFI_ENTRIES"
}
sudo() { "$@"; }
systemctl() { printf '%s\n' "$*" >> "$REBOOT_LOG"; }

register() {
    mkdir -p "$(dirname "$DOT_BOOT_TARGETS_FILE")"
    printf '%s\t%s\n' "$1" "$2" >> "$DOT_BOOT_TARGETS_FILE"
}

@test "an entry is found by its exact label" {
    run __boot_entry_number proxmox
    [ "$status" -eq 0 ]
    [ "$output" = "0002" ]
    run __boot_entry_number "UEFI OS"
    [ "$output" = "0003" ]
}

@test "a label that is only a prefix of an entry's label does not match" {
    run __boot_entry_number prox
    [ "$status" -eq 1 ]
    [[ "$output" == *'no UEFI boot entry labeled "prox"'* ]]
}

@test "a label on several entries is refused" {
    EFI_ENTRIES+=$'\nBoot0007* proxmox\tHD(1)'
    run __boot_entry_number proxmox
    [ "$status" -eq 1 ]
    [[ "$output" == *"0002 0007"* ]]
}

@test "add registers a target under a label that exists" {
    run cmd_boot add pve proxmox
    [ "$status" -eq 0 ]
    [ "$(cat "$DOT_BOOT_TARGETS_FILE")" = $'pve\tproxmox' ]
}

@test "add defaults the label to the name and replaces an earlier label" {
    register proxmox "UEFI OS"
    run cmd_boot add proxmox
    [ "$status" -eq 0 ]
    [ "$(cat "$DOT_BOOT_TARGETS_FILE")" = $'proxmox\tproxmox' ]
}

@test "add refuses a label with no entry and lists the labels there are" {
    run cmd_boot add arch
    [ "$status" -eq 1 ]
    [[ "$output" == *"proxmox, UEFI OS, ubuntu"* ]]
    [ ! -e "$DOT_BOOT_TARGETS_FILE" ]
}

@test "add refuses subcommand names and invalid names" {
    run cmd_boot add clear proxmox
    [ "$status" -eq 1 ]
    run cmd_boot add Proxmox proxmox
    [ "$status" -eq 1 ]
    [ ! -e "$DOT_BOOT_TARGETS_FILE" ]
}

@test "remove drops only that target" {
    register proxmox proxmox
    register pve proxmox
    run cmd_boot remove proxmox
    [ "$status" -eq 0 ]
    [ "$(cat "$DOT_BOOT_TARGETS_FILE")" = $'pve\tproxmox' ]
}

@test "list shows each target's entry and a pending BootNext" {
    register proxmox proxmox
    register arch "Linux Boot Manager"
    printf '0002\n' > "$EFI_BOOTNEXT_FILE"
    run cmd_boot
    [ "$status" -eq 0 ]
    [[ "$output" == *"proxmox"*"Boot0002"* ]]
    [[ "$output" == *"arch"*"no unique UEFI entry"* ]]
    [[ "$output" == *"BootNext is set: Boot0002"* ]]
}

@test "booting a target sets BootNext, checks it, then reboots" {
    register proxmox proxmox
    __confirm() { return 0; }
    run cmd_boot proxmox
    [ "$status" -eq 0 ]
    [ "$(cat "$EFI_BOOTNEXT_FILE")" = "0002" ]
    [ "$(cat "$REBOOT_LOG")" = "reboot" ]
    [[ "$output" == *"BootNext set to Boot0002"* ]]
}

@test "declining changes nothing" {
    register proxmox proxmox
    __confirm() { return 1; }
    run cmd_boot proxmox
    [ "$status" -eq 0 ]
    [[ "$output" == *"Nothing was changed"* ]]
    [ ! -e "$EFI_BOOTNEXT_FILE" ]
    [ ! -e "$REBOOT_LOG" ]
}

@test "a non-interactive run takes the default, no" {
    register proxmox proxmox
    run cmd_boot proxmox < /dev/null
    [ "$status" -eq 0 ]
    [ ! -e "$EFI_BOOTNEXT_FILE" ]
    [ ! -e "$REBOOT_LOG" ]
}

@test "an unknown target changes nothing" {
    register proxmox proxmox
    run cmd_boot arch
    [ "$status" -eq 1 ]
    [[ "$output" == *"Nothing was changed"* ]]
    [ ! -e "$EFI_BOOTNEXT_FILE" ]
}

@test "a target whose entry is gone changes nothing" {
    register arch "Linux Boot Manager"
    __confirm() { return 0; }
    run cmd_boot arch
    [ "$status" -eq 1 ]
    [[ "$output" == *"Nothing was changed"* ]]
    [ ! -e "$EFI_BOOTNEXT_FILE" ]
    [ ! -e "$REBOOT_LOG" ]
}

@test "no reboot when BootNext does not read back as set" {
    register proxmox proxmox
    __confirm() { return 0; }
    efibootmgr() { [[ "${1:-}" == --bootnext ]] && return 0; printf '%s\n' "$EFI_ENTRIES"; }
    run cmd_boot proxmox
    [ "$status" -eq 1 ]
    [[ "$output" == *"Not rebooting"* ]]
    [ ! -e "$REBOOT_LOG" ]
}

@test "clear deletes a pending BootNext" {
    printf '0002\n' > "$EFI_BOOTNEXT_FILE"
    run cmd_boot clear
    [ "$status" -eq 0 ]
    [ ! -e "$EFI_BOOTNEXT_FILE" ]
}

@test "outside Linux, booting refuses and changes nothing" {
    register proxmox proxmox
    DOT_OS="darwin"
    __confirm() { return 0; }
    run cmd_boot proxmox
    [ "$status" -eq 1 ]
    [[ "$output" == *"Linux"* ]]
    [ ! -e "$EFI_BOOTNEXT_FILE" ]
}
