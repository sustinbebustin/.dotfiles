#!/usr/bin/env bats
# settings.base.json merge: base wins on its keys, plain arrays are unioned,
# other arrays replaced, local keys kept.

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
    command -v jq >/dev/null || skip "jq not installed"
    PKG="${DOT_TEST_TMP}/pkg"
    mkdir -p "$PKG"
}

teardown() {
    cleanup_dot_test
}

@test "a missing settings.json is created from the base" {
    printf '{"a":1}\n' > "${PKG}/settings.base.json"
    __sync_settings "$PKG"
    cmp -s "${PKG}/settings.base.json" "${PKG}/settings.json"
}

@test "the merge keeps local keys, unions plain arrays, and replaces object arrays" {
    printf '%s\n' '{"model":"local","perms":["a","b"],"hooks":[{"x":1}],"env":{"A":"1","B":"local"}}' > "${PKG}/settings.json"
    printf '%s\n' '{"perms":["b","c"],"hooks":[{"x":2}],"env":{"B":"base"}}' > "${PKG}/settings.base.json"
    __sync_settings "$PKG" >/dev/null

    [ "$(jq -c . "${PKG}/settings.json")" = '{"model":"local","perms":["a","b","c"],"hooks":[{"x":2}],"env":{"A":"1","B":"base"}}' ]
    # The previous copy is backed up.
    [ -n "$(find "$DOT_BACKUPS_DIR" -name settings.json)" ]
}

@test "invalid JSON leaves settings.json unchanged" {
    printf '{"keep":true}\n' > "${PKG}/settings.json"
    printf '{not json\n' > "${PKG}/settings.base.json"
    run __sync_settings "$PKG"
    [ "$status" -eq 1 ]
    [ "$(cat "${PKG}/settings.json")" = '{"keep":true}' ]
}

@test "explicit base and live target creates missing parent dir and merges in place" {
    local live="${DOT_TEST_TMP}/live/antigravity-cli/settings.json"
    printf '{"permissions":{"allow":["command(git)"]}}\n' > "${PKG}/settings.base.json"
    __sync_settings "${PKG}/settings.base.json" "$live" >/dev/null
    cmp -s "${PKG}/settings.base.json" "$live"

    printf '{"trustedWorkspaces":["/repo"],"permissions":{"allow":["command(ls)"]}}\n' > "$live"
    __sync_settings "${PKG}/settings.base.json" "$live" >/dev/null
    [ "$(jq -c -S . "$live")" = '{"permissions":{"allow":["command(ls)","command(git)"]},"trustedWorkspaces":["/repo"]}' ]
}

@test "reordered keys with identical values are treated as up to date" {
    local live="${DOT_TEST_TMP}/live/antigravity-cli/settings.json"
    mkdir -p "${live%/*}"
    printf '{"b":2,"a":1}\n' > "${PKG}/settings.base.json"
    printf '{"a":1,"b":2}\n' > "$live"
    __sync_settings "${PKG}/settings.base.json" "$live" >/dev/null
    [ -z "$(find "$DOT_BACKUPS_DIR" -name settings.json 2>/dev/null)" ]
}
