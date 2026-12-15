# The Go agent hooks (home/.agents/hooks) for Claude Code and Factory Droid.
# The binaries are per-machine, per-platform and therefore gitignored, so
# `git pull` never refreshes them -- without this, stow relinks the previous
# build and the hooks keep running stale code after a source change. The
# Makefile's per-binary rules make this a no-op when nothing changed.
__define_component hooks all optional "Agent hooks (go build)"

HOOKS_SRC_DIR="${HOME_DIR}/.agents/hooks"
HOOKS_BINARIES=(agent-guard-bin agent-quality-bin agent-subagents-bin)

component_hooks_install() {
    [[ -f "${HOOKS_SRC_DIR}/Makefile" ]] || return 0

    local missing=()
    __command_exists make || missing+=("make")
    __command_exists go || missing+=("go")
    if [[ ${#missing[@]} -gt 0 ]]; then
        __print_warning "Skipping the hook build: ${missing[*]} not installed (run: ${SCRIPT_NAME} init --only packages,linux_releases)"
        __print_info "Existing hook binaries (if any) are left in place"
        return 0
    fi

    __print_info "Building agent hooks..."
    if make -C "$HOOKS_SRC_DIR"; then
        __print_success "Hooks built"
    else
        __print_warning "Hook build failed; previously built binaries are left in place (see why: make -C $HOOKS_SRC_DIR)"
    fi
}

component_hooks_check() {
    if ! __command_exists go; then
        __print_warning "go is not installed, so the hooks can't be built (run: ${SCRIPT_NAME} init --only packages,linux_releases)"
        return 0
    fi

    local wanted current
    wanted="$(__hooks_go_minimum)"
    current="$(go env GOVERSION 2>/dev/null)"
    current="${current#go}"
    if [[ -z "$wanted" ]]; then
        __print_warning "No go line in ${HOOKS_SRC_DIR}/go.mod"
    elif __version_at_least "$current" "$wanted"; then
        __print_success "go ${current} meets the hooks' go ${wanted}"
    else
        __print_warning "go ${current} is older than the hooks' go ${wanted} (bump go in LINUX_RELEASES or brew upgrade go)"
    fi

    local bin
    for bin in "${HOOKS_BINARIES[@]}"; do
        __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "${bin} is built" test -x "${HOOKS_SRC_DIR}/${bin}"
    done
}

# Print the version on the go line of the hooks' go.mod (e.g. 1.27.3).
__hooks_go_minimum() {
    awk '$1 == "go" { print $2; exit }' "${HOOKS_SRC_DIR}/go.mod" 2>/dev/null
}

# True when dotted version $1 is at least $2 (1.27.5 >= 1.27.3). Missing
# parts count as 0; non-numeric suffixes (rc1) are ignored.
__version_at_least() {
    local have="$1" want="$2" have_part want_part
    while [[ -n "$have" || -n "$want" ]]; do
        have_part="${have%%.*}"
        want_part="${want%%.*}"
        have_part="${have_part%%[!0-9]*}"
        want_part="${want_part%%[!0-9]*}"
        have_part="${have_part:-0}"
        want_part="${want_part:-0}"
        if (( 10#$have_part != 10#$want_part )); then
            (( 10#$have_part > 10#$want_part ))
            return
        fi
        [[ "$have" == *.* ]] && have="${have#*.}" || have=""
        [[ "$want" == *.* ]] && want="${want#*.}" || want=""
    done
}
