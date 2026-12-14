#!/usr/bin/env bats
# Which zsh the shell component makes the login shell.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
}

teardown() {
    cleanup_dot_test
}

@test "Linux uses apt's zsh, not whichever zsh is first on PATH" {
    local other_bin="${DOT_TEST_TMP}/linuxbrew-bin"
    mkdir -p "$other_bin"
    printf '#!/bin/sh\n' > "${other_bin}/zsh"
    chmod +x "${other_bin}/zsh"
    printf '#!/bin/sh\n' > "${DOT_TEST_TMP}/apt-zsh"
    chmod +x "${DOT_TEST_TMP}/apt-zsh"
    DOT_OS=linux
    LINUX_ZSH_PATH="${DOT_TEST_TMP}/apt-zsh"
    [ "$(PATH="${other_bin}:${PATH}" __zsh_path)" = "${DOT_TEST_TMP}/apt-zsh" ]
}

@test "Linux without apt's zsh fails instead of falling back to PATH" {
    DOT_OS=linux
    LINUX_ZSH_PATH="${DOT_TEST_TMP}/missing-zsh"
    assert_fails __zsh_path
}
