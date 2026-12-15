#!/usr/bin/env bats
# Session state shared from ~/.claude into an extra account's dir, and the
# doctor check on the instructions linked into it.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
    CLAUDE_SHARED_STATE=("projects:dir" "history.jsonl:file")
    account="${HOME}/.claude-work"
    mkdir -p "$account"
}

# A package with CLAUDE.md and one rule, and 'work' registered as an account.
setup_instructions() {
    CLAUDE_PKG_DIR="${DOT_TEST_TMP}/dotfiles/home/.claude"
    mkdir -p "${CLAUDE_PKG_DIR}/rules" "$(dirname "$CLAUDE_ACCOUNTS_FILE")"
    touch "${CLAUDE_PKG_DIR}/CLAUDE.md" "${CLAUDE_PKG_DIR}/rules/a.md"
    printf 'work\n' > "$CLAUDE_ACCOUNTS_FILE"
}

# Link package file $1 (relative to the package) into the account, as stow does.
link_instruction() {
    mkdir -p "$(dirname "${account}/$1")"
    ln -s "$(__relative_path "${CLAUDE_PKG_DIR}/$1" "$(dirname "${account}/$1")")" "${account}/$1"
}

@test "doctor passes linked instructions" {
    setup_instructions
    link_instruction CLAUDE.md
    link_instruction rules/a.md
    run component_claude_accounts_check
    [[ "$output" == *"[ok] ~/.claude-work/CLAUDE.md is linked from the dotfiles"* ]]
    [[ "$output" == *"[ok] ~/.claude-work/rules/a.md is linked from the dotfiles"* ]]
}

@test "doctor warns about an instruction file that isn't linked" {
    setup_instructions
    link_instruction CLAUDE.md
    run component_claude_accounts_check
    [[ "$output" == *"[warn] Check failed: ~/.claude-work/rules/a.md is linked from the dotfiles (run: dot stow)"* ]]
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
