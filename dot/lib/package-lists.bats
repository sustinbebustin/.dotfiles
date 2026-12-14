#!/usr/bin/env bats
# Package lists: parsing, adding, and removing entries in the Brewfile and
# the apt list.

setup() {
    load "../tests/test-helpers"
    load_dot_for_test
    BREWFILE="${DOT_PACKAGES_DIR}/Brewfile"
    APT_LIST="${DOT_PACKAGES_DIR}/apt"
}

teardown() {
    cleanup_dot_test
}

@test "each platform reads its own list" {
    DOT_PACKAGE_MANAGER=brew
    [ "$(__package_list_file)" = "$BREWFILE" ]
    DOT_PACKAGE_MANAGER=apt
    [ "$(__package_list_file)" = "$APT_LIST" ]
}

@test "a Brewfile reads formulas and casks, skipping taps and comments" {
    printf '%s\n' '# Taps' 'tap "owner/tap", trusted: true' '' 'brew "git"' \
        '  brew "owner/tap/tool"' 'cask "ghostty"' > "$BREWFILE"
    run __read_package_list "$BREWFILE"
    [ "$status" -eq 0 ]
    [ "${lines[0]}" = $'brew\tgit' ]
    [ "${lines[1]}" = $'brew\towner/tap/tool' ]
    [ "${lines[2]}" = $'cask\tghostty' ]
    [ "${#lines[@]}" -eq 3 ]
}

@test "an apt list reads one name per line with comments" {
    printf '%s\n' '# header' 'git' '  ripgrep  # fast grep' '' > "$APT_LIST"
    run __read_package_list "$APT_LIST"
    [ "${lines[0]}" = $'apt\tgit' ]
    [ "${lines[1]}" = $'apt\tripgrep' ]
    [ "${#lines[@]}" -eq 2 ]
}

@test "adding to a Brewfile keeps formulas sorted and before casks" {
    printf '%s\n' 'brew "bat"' 'brew "zsh"' 'cask "ghostty"' > "$BREWFILE"
    __package_list_add "$BREWFILE" brew jq
    __package_list_add "$BREWFILE" cask alacritty
    run cat "$BREWFILE"
    [ "$output" = $'brew "bat"\nbrew "jq"\nbrew "zsh"\ncask "alacritty"\ncask "ghostty"' ]
}

@test "adding to an apt list keeps the header and sorts" {
    printf '%s\n' '# header' 'zsh' 'git' > "$APT_LIST"
    __package_list_add "$APT_LIST" apt jq
    run cat "$APT_LIST"
    [ "$output" = $'# header\ngit\njq\nzsh' ]
}

@test "removing returns the entry's type and fails for a missing package" {
    printf '%s\n' 'brew "git"' 'cask "ghostty"' > "$BREWFILE"
    [ "$(__package_list_remove "$BREWFILE" ghostty)" = cask ]
    run cat "$BREWFILE"
    [ "$output" = 'brew "git"' ]
    assert_fails __package_list_remove "$BREWFILE" ghostty
}

@test "tap-qualified formulas match brew list's short names" {
    DOT_PACKAGE_CACHE__brew=$'git\ntool'
    __package_is_installed brew owner/tap/tool
    assert_fails __package_is_installed brew missing
}
