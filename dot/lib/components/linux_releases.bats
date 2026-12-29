#!/usr/bin/env bats
# Linux releases: row parsing, URL templates, checksum checks, and unpacking
# (with local files standing in for downloads).

setup() {
    load "../../tests/test-helpers"
    load_dot_for_test
    LINUX_RELEASES_OPT_DIR="${HOME}/.local/opt"
    LINUX_RELEASES_BIN_DIR="${HOME}/.local/bin"
    mkdir -p "$LINUX_RELEASES_OPT_DIR" "$LINUX_RELEASES_BIN_DIR"
    # Downloads read local files through curl's file:// support.
    SERVE="${DOT_TEST_TMP}/serve"
    mkdir -p "$SERVE"
}

teardown() {
    cleanup_dot_test
}

@test "every row has six fields: a download names an arch pair, a go build names none" {
    local row name version arches url sums bins
    for row in "${LINUX_RELEASES[@]}"; do
        IFS='|' read -r name version arches url sums bins <<< "$row"
        [[ -n "$name" && -n "$version" && -n "$sums" && -n "$bins" ]] &&
            { [[ "$arches" == *:* && "$url" == https://* ]] || [[ "$arches" == - && "$url" == go:* && "$sums" == - ]]; } || {
            echo "bad row: $row"
            return 1
        }
    done
}

@test "go builds come after the go row they build with" {
    local row name version arches url seen_go=0
    for row in "${LINUX_RELEASES[@]}"; do
        IFS='|' read -r name version arches url _ <<< "$row"
        [[ "$name" == go ]] && seen_go=1
        if [[ "$url" == go:* && "$seen_go" -eq 0 ]]; then
            echo "${name} builds with go before go is installed"
            return 1
        fi
    done
}

@test "a go row expands {v} on any arch and builds with the installed go" {
    local row="tool|1.2.3|-|go:example.com/tool@v{v}|-|tool"
    __parse_linux_release "$row" riscv64
    [ "$LR_URL" = "go:example.com/tool@v1.2.3" ]

    # A stand-in go: records how it was called and builds the binary into GOBIN.
    mkdir -p "${DOT_TEST_TMP}/fakego"
    cat > "${DOT_TEST_TMP}/fakego/go" <<'EOF'
#!/bin/sh
printf '%s GOTOOLCHAIN=%s\n' "$*" "$GOTOOLCHAIN" > "${DOT_TEST_TMP}/go-call"
printf '#!/bin/sh\necho tool\n' > "${GOBIN}/tool"
chmod +x "${GOBIN}/tool"
EOF
    chmod +x "${DOT_TEST_TMP}/fakego/go"
    export DOT_TEST_TMP
    PATH="${DOT_TEST_TMP}/fakego:${PATH}" __install_linux_release "$row"
    [ "$(cat "${DOT_TEST_TMP}/go-call")" = "install example.com/tool@v1.2.3 GOTOOLCHAIN=local" ]
    [ "$("${LINUX_RELEASES_BIN_DIR}/tool")" = tool ]
    __linux_release_is_current
}

@test "a failed go build leaves the installed version alone" {
    mkdir -p "${LINUX_RELEASES_OPT_DIR}/tool-0.9.0" "${DOT_TEST_TMP}/fakego"
    printf '#!/bin/sh\nexit 1\n' > "${DOT_TEST_TMP}/fakego/go"
    chmod +x "${DOT_TEST_TMP}/fakego/go"
    local row="tool|1.0.0|-|go:example.com/tool@v{v}|-|tool"
    PATH="${DOT_TEST_TMP}/fakego:${PATH}" run __install_linux_release "$row"
    [ "$status" -eq 1 ]
    [[ "$output" == *"go install example.com/tool@v1.0.0 failed"* ]]
    [[ "$output" == *"any earlier version is left in place"* ]]
    [ -d "${LINUX_RELEASES_OPT_DIR}/tool-0.9.0" ]
}

@test "a row expands {v}, {a}, and {url} for each arch" {
    local row="tool|1.2.3|x86_64:aarch64|https://example.com/v{v}/tool-{a}.tar.gz|{url}.sha256|tool"
    __parse_linux_release "$row" x86_64
    [ "$LR_URL" = "https://example.com/v1.2.3/tool-x86_64.tar.gz" ]
    [ "$LR_SUMS_URL" = "https://example.com/v1.2.3/tool-x86_64.tar.gz.sha256" ]
    [ "$LR_TARGET" = "${LINUX_RELEASES_OPT_DIR}/tool-1.2.3" ]
    __parse_linux_release "$row" arm64
    [ "$LR_URL" = "https://example.com/v1.2.3/tool-aarch64.tar.gz" ]
    run __parse_linux_release "$row" riscv64
    [ "$status" -eq 1 ]
}

@test "checksums match by name (with * or ./) or as a lone hash" {
    printf 'payload' > "${SERVE}/tool.tar.gz"
    local sum
    sum="$(sha256sum "${SERVE}/tool.tar.gz" | awk '{ print $1 }')"

    printf '%s  other.tar.gz\n%s *tool.tar.gz\n' "deadbeef" "$sum" > "${SERVE}/list.txt"
    __verify_release_checksum "${SERVE}/tool.tar.gz" "file://${SERVE}/list.txt"

    printf '%s\n\n' "$sum" > "${SERVE}/lone.sha256"
    __verify_release_checksum "${SERVE}/tool.tar.gz" "file://${SERVE}/lone.sha256"
}

@test "a checksum mismatch or a missing entry fails" {
    printf 'payload' > "${SERVE}/tool.tar.gz"
    printf 'deadbeef  tool.tar.gz\n' > "${SERVE}/bad.txt"
    run __verify_release_checksum "${SERVE}/tool.tar.gz" "file://${SERVE}/bad.txt"
    [ "$status" -eq 1 ]
    [[ "$output" == *"Checksum mismatch for tool.tar.gz"* ]]

    printf 'aaa  one\nbbb  two\n' > "${SERVE}/none.txt"
    run __verify_release_checksum "${SERVE}/tool.tar.gz" "file://${SERVE}/none.txt"
    [ "$status" -eq 1 ]
    [[ "$output" == *"No checksum for tool.tar.gz"* ]]
}

@test "install unpacks a tarball, links its binaries, and replaces the old version" {
    mkdir -p "${SERVE}/build/tool-dir"
    printf '#!/bin/sh\necho tool\n' > "${SERVE}/build/tool-dir/tool"
    chmod +x "${SERVE}/build/tool-dir/tool"
    tar -czf "${SERVE}/tool-x86_64.tar.gz" -C "${SERVE}/build" tool-dir
    (cd "$SERVE" && sha256sum tool-x86_64.tar.gz > sums.txt)
    mkdir -p "${LINUX_RELEASES_OPT_DIR}/tool-0.9.0"

    local row="tool|1.0.0|x86_64:x86_64|file://${SERVE}/tool-{a}.tar.gz|file://${SERVE}/sums.txt|tool"
    # The arch pair is the same on purpose: the test runs on any machine.
    __install_linux_release "$row"
    [ "$("${LINUX_RELEASES_BIN_DIR}/tool")" = tool ]
    [ ! -e "${LINUX_RELEASES_OPT_DIR}/tool-0.9.0" ]
    __linux_release_is_current

    run __install_linux_release "$row"
    [[ "$output" == *"tool 1.0.0 is installed"* ]]
}

@test "a bare binary asset is installed as the first binary" {
    printf '#!/bin/sh\necho hi\n' > "${SERVE}/hi-linux-x64"
    local row="hi|0.1.0|x64:x64|file://${SERVE}/hi-linux-{a}|-|hi"
    __install_linux_release "$row"
    [ "$("${LINUX_RELEASES_BIN_DIR}/hi")" = hi ]
}

@test "a failed download leaves the installed version alone" {
    mkdir -p "${LINUX_RELEASES_OPT_DIR}/tool-0.9.0"
    local row="tool|1.0.0|x86_64:aarch64|file://${SERVE}/missing-{a}.tar.gz|-|tool"
    run __install_linux_release "$row"
    [ "$status" -eq 1 ]
    [[ "$output" == *"any earlier version is left in place"* ]]
    [ -d "${LINUX_RELEASES_OPT_DIR}/tool-0.9.0" ]
}

@test "update follows a no to the package question, and keeps ~/.local/bin on PATH" {
    printf '#!/bin/sh\n' > "${SERVE}/tool"
    LINUX_RELEASES=("tool|1.0.0|x86_64:aarch64|file://${SERVE}/tool|-|tool")
    DOT_PACKAGE_UPDATE_ANSWER=no
    PATH="/usr/bin:/bin"
    component_linux_releases_update
    [ ! -e "${LINUX_RELEASES_BIN_DIR}/tool" ]
    [[ ":$PATH:" == *":${LINUX_RELEASES_BIN_DIR}:"* ]]
}

@test "after a no, update prints one skip line even when nothing is pending" {
    __install_current_tool
    DOT_PACKAGE_UPDATE_ANSWER=no
    run component_linux_releases_update
    [ "$status" -eq 0 ]
    [ "${#lines[@]}" -eq 1 ]
    [[ "$output" == *"Skipped the Linux releases update"* ]]
}

@test "update asks nothing, and prints one line, when every release is current" {
    __install_current_tool
    __confirm() { echo ASKED; return 1; }
    run component_linux_releases_update
    [ "$status" -eq 0 ]
    [ "${#lines[@]}" -eq 1 ]
    [[ "$output" != *ASKED* ]]
}

__install_current_tool() {
    mkdir -p "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0"
    printf '#!/bin/sh\n' > "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0/tool"
    ln -s "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0/tool" "${LINUX_RELEASES_BIN_DIR}/tool"
    LINUX_RELEASES=("tool|1.0.0|x86_64:aarch64|file://${SERVE}/tool|-|tool")
}

@test "update asks when a release is pending and nothing has asked yet" {
    printf '#!/bin/sh\n' > "${SERVE}/tool"
    LINUX_RELEASES=("tool|1.0.0|x86_64:aarch64|file://${SERVE}/tool|-|tool")
    __confirm() { echo ASKED; return 1; }
    run component_linux_releases_update
    [[ "$output" == *ASKED* ]]
    [[ "$output" == *"tool 1.0.0"* ]]
    [ ! -e "${LINUX_RELEASES_BIN_DIR}/tool" ]
}

@test "a latest row names a GitHub release download, which is where the newest version is looked up" {
    local row name version arches url
    for row in "${LINUX_RELEASES[@]}"; do
        IFS='|' read -r name version arches url _ <<< "$row"
        [[ "$version" != latest || "$url" == https://github.com/*/*/releases/download/* ]] || {
            echo "${name} is latest but not a GitHub release download: ${url}"
            return 1
        }
    done
}

@test "the latest version is the tag GitHub's releases/latest page redirects to, without its v" {
    __final_url() {
        printf '%s\n' "$1" > "${DOT_TEST_TMP}/asked"
        echo "https://github.com/owner/tool/releases/tag/v2.3.4"
    }
    run __latest_linux_release_version "https://github.com/owner/tool/releases/download/v{v}/tool_{v}_{a}.tar.gz"
    [ "$status" -eq 0 ]
    [ "$output" = "2.3.4" ]
    [ "$(cat "${DOT_TEST_TMP}/asked")" = "https://github.com/owner/tool/releases/latest" ]
}

@test "the latest lookup fails for a repo with no release, a tag that is no version, and a non-GitHub URL" {
    __final_url() { echo "https://github.com/owner/tool/releases"; }
    run __latest_linux_release_version "https://github.com/owner/tool/releases/download/v{v}/tool.tar.gz"
    [ "$status" -eq 1 ]

    __final_url() { echo "https://github.com/owner/tool/releases/tag/v1/../../etc"; }
    run __latest_linux_release_version "https://github.com/owner/tool/releases/download/v{v}/tool.tar.gz"
    [ "$status" -eq 1 ]

    run __latest_linux_release_version "https://example.com/v{v}/tool.tar.gz"
    [ "$status" -eq 1 ]
    [[ "$output" == *"only a github.com release download can be latest"* ]]
}

# A latest row served from local files, with tool 1.0.0 installed and linked.
__serve_latest_tool() {
    mkdir -p "${SERVE}/v1.1.0" "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0"
    printf '#!/bin/sh\necho new\n' > "${SERVE}/v1.1.0/tool"
    printf '#!/bin/sh\necho old\n' > "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0/tool"
    chmod +x "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0/tool"
    ln -s "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0/tool" "${LINUX_RELEASES_BIN_DIR}/tool"
    LINUX_RELEASES=("tool|latest|x64:x64|file://${SERVE}/v{v}/tool|-|tool")
}

@test "a latest row is pending when a newer release exists, and installing it replaces the old one" {
    __serve_latest_tool
    __latest_linux_release_version() { echo 1.1.0; }

    __pending_linux_releases
    [ "$LINUX_RELEASES_PENDING" = "tool 1.1.0" ]

    __install_linux_release "${LINUX_RELEASES[0]}"
    [ "$("${LINUX_RELEASES_BIN_DIR}/tool")" = new ]
    [ ! -e "${LINUX_RELEASES_OPT_DIR}/tool-1.0.0" ]

    __pending_linux_releases
    [ -z "$LINUX_RELEASES_PENDING" ]
}

@test "when the latest lookup fails, the installed version is kept with a warning" {
    __serve_latest_tool
    __latest_linux_release_version() { return 1; }
    run component_linux_releases_update
    [ "$status" -eq 0 ]
    [[ "$output" == *"Could not look up the latest tool release"* ]]
    [[ "$output" == *"tool 1.0.0 stays installed"* ]]
    [ "$("${LINUX_RELEASES_BIN_DIR}/tool")" = old ]
}

@test "when the latest lookup fails and nothing is installed, the install fails" {
    LINUX_RELEASES=("tool|latest|x64:x64|file://${SERVE}/v{v}/tool|-|tool")
    __latest_linux_release_version() { return 1; }
    run __install_linux_release "${LINUX_RELEASES[0]}"
    [ "$status" -eq 1 ]
    [[ "$output" == *"Could not look up the latest tool release"* ]]
    [[ "$output" == *"none is installed"* ]]
}

@test "the check reads a latest row from what is installed, without a lookup" {
    __serve_latest_tool
    __latest_linux_release_version() { echo LOOKED-UP; return 1; }
    run component_linux_releases_check
    [[ "$output" == *"tool 1.0.0 is installed"* ]]
    [[ "$output" != *LOOKED-UP* ]]
}

@test "a binary counts as ours however PATH spells ~/.local/bin, and not from elsewhere" {
    mkdir -p "${HOME}/.local/share" "${DOT_TEST_TMP}/other"
    printf '#!/bin/sh\n' > "${LINUX_RELEASES_BIN_DIR}/tool"
    printf '#!/bin/sh\n' > "${DOT_TEST_TMP}/other/tool"
    chmod +x "${LINUX_RELEASES_BIN_DIR}/tool" "${DOT_TEST_TMP}/other/tool"
    PATH="${HOME}/.local/share/../bin:${PATH}" __linux_release_bin_resolves tool
    PATH="${DOT_TEST_TMP}/other:${LINUX_RELEASES_BIN_DIR}:${PATH}" assert_fails __linux_release_bin_resolves tool
}
