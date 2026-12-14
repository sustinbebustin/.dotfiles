#!/usr/bin/env bats
# Folder links: dot makes them relative, as stow does. stow 2.3 (Ubuntu
# 24.04's) prints "BUG in find_stowed_path?" for every absolute link it meets
# in a target dir.

setup() {
    load "../tests/test-helpers"
    load_dot_for_test
}

teardown() {
    cleanup_dot_test
}

@test "__relative_path walks up to the common parent" {
    [ "$(__relative_path /a/b/c /a/d)" = "../b/c" ]
    [ "$(__relative_path /a/b/c /a/b)" = "c" ]
    [ "$(__relative_path /a/b /a/b/c/d)" = "../.." ]
    [ "$(__relative_path /x/y /a/b)" = "../../x/y" ]
    [ "$(__relative_path /ab/c /a)" = "../ab/c" ]
}

@test "__link_tree links relatively, and the link resolves to the source" {
    mkdir -p "${HOME}/.dotfiles/home/.agents/agents" "${HOME}/.claude-work"
    __link_tree "${HOME}/.dotfiles/home/.agents/agents" "${HOME}/.claude-work/agents"
    [ "$(readlink "${HOME}/.claude-work/agents")" = "../.dotfiles/home/.agents/agents" ]
    [ -d "${HOME}/.claude-work/agents" ]
}

@test "__links_to accepts the relative and the absolute form, nothing else" {
    mkdir -p "${HOME}/src" "${HOME}/other" "${HOME}/dst"
    ln -s ../src "${HOME}/dst/rel"
    ln -s "${HOME}/src" "${HOME}/dst/abs"
    ln -s ../other "${HOME}/dst/wrong"
    __links_to "${HOME}/src" "${HOME}/dst/rel"
    __links_to "${HOME}/src" "${HOME}/dst/abs"
    assert_fails __links_to "${HOME}/src" "${HOME}/dst/wrong"
}
