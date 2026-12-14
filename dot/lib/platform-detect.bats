#!/usr/bin/env bats
# Platform detection from the kernel name and /etc/os-release.

setup() {
    load "../tests/test-helpers"
    load_dot_for_test
    OS_RELEASE="${DOT_TEST_TMP}/os-release"
}

teardown() {
    cleanup_dot_test
}

@test "macOS uses Homebrew" {
    __detect_platform Darwin "$OS_RELEASE"
    [ "$DOT_OS" = darwin ]
    [ "$DOT_PACKAGE_MANAGER" = brew ]
}

@test "Ubuntu and Debian use apt" {
    printf 'NAME="Ubuntu"\nVERSION="24.04 LTS"\nID=ubuntu\nID_LIKE=debian\n' > "$OS_RELEASE"
    __detect_platform Linux "$OS_RELEASE"
    [ "$DOT_OS" = linux ]
    [ "$DOT_PACKAGE_MANAGER" = apt ]
    # os-release is parsed, never sourced.
    [ "$DOT_VERSION" = "5.0.0" ]

    printf 'ID=debian\n' > "$OS_RELEASE"
    __detect_platform Linux "$OS_RELEASE"
    [ "$DOT_PACKAGE_MANAGER" = apt ]
}

@test "other distros and kernels have no package manager" {
    printf 'ID=arch\n' > "$OS_RELEASE"
    __detect_platform Linux "$OS_RELEASE"
    [ "$DOT_PACKAGE_MANAGER" = none ]
    __detect_platform FreeBSD "$OS_RELEASE"
    [ "$DOT_OS" = unknown ]
    [ "$DOT_PACKAGE_MANAGER" = none ]
}

@test "no package list on an unsupported platform" {
    DOT_PACKAGE_MANAGER=none
    run __package_list_file
    [ "$status" -eq 1 ]
    [[ "$output" == *"dot supports macOS (Homebrew) and Debian/Ubuntu (apt)"* ]]
}
