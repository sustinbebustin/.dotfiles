#!/usr/bin/env bats
# The Go version check behind `dot doctor`'s hooks step.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
}

teardown() {
    cleanup_dot_test
}

@test "__version_at_least compares dotted versions numerically" {
    __version_at_least 1.27.5 1.27.3
    __version_at_least 1.27.3 1.27.3
    __version_at_least 1.28 1.27.9
    __version_at_least 1.10.0 1.9.9
    __version_at_least 1.27 1.27.0
    assert_fails __version_at_least 1.27.2 1.27.3
    assert_fails __version_at_least 1.9 1.10
    assert_fails __version_at_least 1.27 1.27.1
}

@test "the go line of the hooks' go.mod is read, and the pinned Linux go meets it" {
    local minimum pinned
    minimum="$(__hooks_go_minimum)"
    [[ "$minimum" =~ ^[0-9]+\.[0-9]+ ]]
    __parse_linux_release "${LINUX_RELEASES[0]}" x86_64
    [ "$LR_NAME" = go ]
    __version_at_least "$LR_VERSION" "$minimum"
}
