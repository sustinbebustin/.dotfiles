#!/usr/bin/env bats
# Session state shared from ~/.claude into an extra account's dir.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
    CLAUDE_SHARED_STATE=("projects:dir" "history.jsonl:file")
    account="${HOME}/.claude-work"
    mkdir -p "$account"
}

teardown() {
    cleanup_dot_test
}

@test "shared state is linked relatively" {
    __link_claude_shared_state "$account"
    [ "$(readlink "${account}/projects")" = "../.claude/projects" ]
    [ "$(readlink "${account}/history.jsonl")" = "../.claude/history.jsonl" ]
    [ -d "${account}/projects" ]
}

@test "an absolute link from an older dot is made relative" {
    mkdir -p "${HOME}/.claude/projects"
    ln -s "${HOME}/.claude/projects" "${account}/projects"
    __link_claude_shared_state "$account"
    [ "$(readlink "${account}/projects")" = "../.claude/projects" ]
}

@test "a link to somewhere else is left alone" {
    mkdir -p "${HOME}/elsewhere"
    ln -s ../elsewhere "${account}/projects"
    run __link_claude_shared_state "$account"
    [[ "$output" == *"left unshared"* ]]
    [ "$(readlink "${account}/projects")" = "../elsewhere" ]
}
