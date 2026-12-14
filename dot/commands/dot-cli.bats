#!/usr/bin/env bats
# The dot command line, run as a real process (set -euo pipefail, like users).
# Only commands that change nothing: help, dry runs, bad input.

setup() {
    load "../tests/test-helpers"
    DOT_TEST_TMP="$(mktemp -d)"
    export DOT_RUN_LOCK_DIR="${DOT_TEST_TMP}/run.lock"
    export NO_COLOR=1
}

teardown() {
    rm -rf "$DOT_TEST_TMP"
}

@test "dot --version" {
    run "$DOT_TEST_BIN" --version
    [ "$status" -eq 0 ]
    [ "$output" = "dot version 5.0.0" ]
}

@test "dot with no command shows help listing every command" {
    run "$DOT_TEST_BIN"
    [ "$status" -eq 0 ]
    [[ "$output" == *"init "*"update "*"doctor "*"stow "* ]]
}

@test "every listed command has --help" {
    source "$DOT_TEST_BIN"
    local summary
    for summary in "${DOT_COMMAND_SUMMARIES[@]}"; do
        run "$DOT_TEST_BIN" "${summary%%|*}" --help
        [ "$status" -eq 0 ] || { echo "no help for ${summary%%|*}"; return 1; }
        [[ "$output" == *"USAGE:"* ]]
    done
}

@test "unknown commands and usage functions are not commands" {
    run "$DOT_TEST_BIN" bogus
    [ "$status" -eq 1 ]
    run "$DOT_TEST_BIN" init-usage
    [ "$status" -eq 1 ]
}

@test "init --dry-run plans every component for this machine and changes nothing" {
    run "$DOT_TEST_BIN" init --dry-run
    [ "$status" -eq 0 ]
    [[ "$output" == *"Would run component_stow_install"* ]]
    [[ "$output" == *"Would run component_herdr_mods_install"* ]]
    [[ "$output" == *"Dry run complete"* ]]
    [ ! -e "$DOT_RUN_LOCK_DIR" ]
}

@test "update --dry-run --only uses update steps, with install as the fallback" {
    run "$DOT_TEST_BIN" update --dry-run --only ssh_key,stow
    [ "$status" -eq 0 ]
    [[ "$output" == *"Would run component_stow_install"* ]]
    [[ "$output" == *"Would run component_ssh_key_update"* ]]
    [[ "$output" != *"component_skills"* ]]
}

@test "--headless skips the Herdr mods only" {
    run "$DOT_TEST_BIN" init --dry-run --headless
    [ "$status" -eq 0 ]
    [[ "$output" != *"component_herdr_mods_install"* ]]
    [[ "$output" == *"component_claude_accounts_install"* ]]
    [[ "$output" == *"component_ssh_key_install"* ]]
}

@test "unknown options and components fail before doing anything" {
    run "$DOT_TEST_BIN" init --frobnicate
    [ "$status" -eq 1 ]
    run "$DOT_TEST_BIN" update --dry-run --only stwo
    [ "$status" -eq 1 ]
    [[ "$output" == *"Unknown component 'stwo'"* ]]
}

@test "a symlinked dot finds its repo" {
    ln -s "$DOT_TEST_BIN" "${DOT_TEST_TMP}/dot"
    run "${DOT_TEST_TMP}/dot" help
    [ "$status" -eq 0 ]
    [[ "$output" == *"dot:       $(cd "$(dirname "$DOT_TEST_BIN")/.." && pwd)"* ]]
}

@test "generated zsh completions parse and list every component" {
    command -v zsh >/dev/null || skip "zsh not installed"
    source "$DOT_TEST_BIN"
    __write_zsh_completions > "${DOT_TEST_TMP}/_dot"
    zsh -n "${DOT_TEST_TMP}/_dot"
    grep -q "components=(${DOT_COMPONENT_ORDER[*]})" "${DOT_TEST_TMP}/_dot"
}

@test "the committed zsh completions are up to date" {
    source "$DOT_TEST_BIN"
    __write_zsh_completions | cmp -s - "${HOME_DIR}/.config/zsh/functions/_dot" || {
        echo "home/.config/zsh/functions/_dot is stale; run: dot completions"
        return 1
    }
}
