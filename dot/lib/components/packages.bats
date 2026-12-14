#!/usr/bin/env bats
# The ~/.local/bin links that give Debian's renamed commands their usual names.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
    apt_bin="${DOT_TEST_TMP}/usr-bin"
    other_bin="${DOT_TEST_TMP}/linuxbrew-bin"
    mkdir -p "$apt_bin" "$other_bin"
    printf '#!/bin/sh\n' > "${apt_bin}/fdfind"
    chmod +x "${apt_bin}/fdfind"
    DEBIAN_COMMAND_RENAMES=("fd:fdfind")
}

teardown() {
    cleanup_dot_test
}

@test "the rename is linked even when another fd is on PATH" {
    printf '#!/bin/sh\n' > "${other_bin}/fd"
    chmod +x "${other_bin}/fd"
    PATH="${other_bin}:${apt_bin}:${PATH}" __link_debian_renames
    [ "$(readlink "${HOME}/.local/bin/fd")" = "${apt_bin}/fdfind" ]
}

@test "no link when the package itself ships the usual name" {
    printf '#!/bin/sh\n' > "${apt_bin}/fd"
    chmod +x "${apt_bin}/fd"
    PATH="${apt_bin}:${PATH}" __link_debian_renames
    [ ! -e "${HOME}/.local/bin/fd" ]
}

@test "a real file in ~/.local/bin is left alone" {
    mkdir -p "${HOME}/.local/bin"
    echo mine > "${HOME}/.local/bin/fd"
    PATH="${apt_bin}:${PATH}" run __link_debian_renames
    [ "$status" -eq 0 ]
    [ ! -L "${HOME}/.local/bin/fd" ]
    [ "$(cat "${HOME}/.local/bin/fd")" = mine ]
}

@test "doctor reports a missing rename link, and passes once it is linked" {
    PATH="${apt_bin}:${PATH}" assert_fails __debian_renames_linked
    PATH="${apt_bin}:${PATH}" __link_debian_renames
    PATH="${apt_bin}:${PATH}" __debian_renames_linked
}

@test "update asks first, and declining skips the package update" {
    __require_package_manager() { :; }
    __update_brewfile_packages() { echo UPDATED; }
    component_packages_install() { echo UPDATED; }
    __confirm() { echo "ASKED: $1"; return 1; }
    local manager
    for manager in brew apt; do
        DOT_PACKAGE_MANAGER="$manager"
        unset DOT_PACKAGE_UPDATE_ANSWER
        run component_packages_update
        [ "$status" -eq 0 ]
        [[ "$output" == *"ASKED: "* ]]
        [[ "$output" != *UPDATED* ]]
    done
    __confirm() { return 0; }
    unset DOT_PACKAGE_UPDATE_ANSWER
    run component_packages_update
    [[ "$output" == *UPDATED* ]]
}

@test "the update question is asked once per run" {
    __confirm() { echo asked >> "${DOT_TEST_TMP}/asked"; return 1; }
    assert_fails __package_update_confirmed
    assert_fails __package_update_confirmed
    [ "$(wc -l < "${DOT_TEST_TMP}/asked")" -eq 1 ]
}
