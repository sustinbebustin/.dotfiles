#!/usr/bin/env bats
# Skills: category flattening, duplicate names, and folder links that never
# replace files dot didn't link.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
    SKILLS_SRC_DIR="${DOT_TEST_TMP}/.dotfiles/skills"
    mkdir -p "${SKILLS_SRC_DIR}/flat" "${SKILLS_SRC_DIR}/meta/nested"
    touch "${SKILLS_SRC_DIR}/flat/SKILL.md" "${SKILLS_SRC_DIR}/meta/nested/SKILL.md"
    # Links count as ours when they point under a dir named like the repo.
    DOTFILES_DIR="${DOT_TEST_TMP}/.dotfiles"
}

teardown() {
    cleanup_dot_test
}

@test "category dirs are flattened" {
    run __enumerate_skills
    [ "$status" -eq 0 ]
    [[ "$output" == *"flat|${SKILLS_SRC_DIR}/flat"* ]]
    [[ "$output" == *"nested|${SKILLS_SRC_DIR}/meta/nested"* ]]
}

@test "a duplicate skill name across categories fails" {
    mkdir -p "${SKILLS_SRC_DIR}/other/flat"
    touch "${SKILLS_SRC_DIR}/other/flat/SKILL.md"
    run __enumerate_skills
    [ "$status" -eq 1 ]
    [[ "$output" == *"Duplicate skill name: flat"* ]]
}

@test "skills are linked as folders and a stale link is pruned" {
    local dst="${HOME}/skills"
    mkdir -p "$dst"
    ln -s "${DOTFILES_DIR}/skills/gone" "${dst}/gone"
    __stow_skills "$dst" >/dev/null
    __links_to "${SKILLS_SRC_DIR}/flat" "${dst}/flat"
    __links_to "${SKILLS_SRC_DIR}/meta/nested" "${dst}/nested"
    [ ! -L "${dst}/gone" ]
    __skills_are_linked "$(__enumerate_skills)" "$dst"
}

@test "a hand-installed skill with the same name is not replaced" {
    local dst="${HOME}/skills"
    mkdir -p "${dst}/flat"
    echo mine > "${dst}/flat/SKILL.md"
    run __stow_skills "$dst"
    [ "$status" -eq 1 ]
    [[ "$output" == *"Refusing to replace ${dst}/flat"* ]]
    [ "$(cat "${dst}/flat/SKILL.md")" = mine ]
}
