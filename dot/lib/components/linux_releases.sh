# Linux tools apt lacks or ships too old, installed from pinned upstream
# releases (or built from a pinned Go module) into
# ~/.local/opt/<name>-<version>, with ~/.local/bin links into it. Each
# download is checked against the checksum file its release publishes, when
# it has one. Bump a version in LINUX_RELEASES to upgrade;
# `dot update` installs it and removes the old one. A row whose version is
# "latest" has no pin: `dot update` installs the newest release it finds.
__define_component linux_releases linux optional "Linux releases (go, atuin, starship, fzf, ...)"

LINUX_RELEASES_OPT_DIR="${HOME}/.local/opt"
LINUX_RELEASES_BIN_DIR="${HOME}/.local/bin"

# One row per tool: name|version|<x86_64 name>:<arm64 name>|asset URL|checksums URL|binaries
#   {v} is the version, {a} the release's name for this machine's arch, and
#   {url} (checksums only) the asset URL. "-" means the release publishes no
#   checksums. Binaries are comma-separated: a path inside the unpacked
#   release, or a bare name found anywhere in it. A non-archive asset is the
#   first binary itself.
# A tool with no release binaries is built instead: arches "-", URL
#   "go:<module>@v{v}", checksums "-" (go checks the Go checksum database).
#   It builds with the pinned go, so its row must come after go's.
# The version "latest" follows the newest release instead of a pin, for tools
#   released from this account, where a new release is one to install at
#   once. Only a github.com release download can be latest: the newest tag is
#   read from the repo's releases/latest redirect, and {v} is that tag
#   without a leading "v".
# go must stay >= the go line in home/.agents/hooks/go.mod (dot doctor checks).
LINUX_RELEASES=(
    "go|1.27.5|amd64:arm64|https://dl.google.com/go/go{v}.linux-{a}.tar.gz|{url}.sha256|go/bin/go,go/bin/gofmt"
    "gopls|0.25.0|-|go:golang.org/x/tools/gopls@v{v}|-|gopls"
    "atuin|18.28.0|x86_64:aarch64|https://github.com/atuinsh/atuin/releases/download/v{v}/atuin-{a}-unknown-linux-gnu.tar.gz|{url}.sha256|atuin"
    "starship|1.28.0|x86_64:aarch64|https://github.com/starship/starship/releases/download/v{v}/starship-{a}-unknown-linux-musl.tar.gz|{url}.sha256|starship"
    "fzf|0.76.0|amd64:arm64|https://github.com/junegunn/fzf/releases/download/v{v}/fzf-{v}-linux_{a}.tar.gz|https://github.com/junegunn/fzf/releases/download/v{v}/fzf_{v}_checksums.txt|fzf"
    "just|1.59.0|x86_64:aarch64|https://github.com/casey/just/releases/download/{v}/just-{v}-{a}-unknown-linux-musl.tar.gz|https://github.com/casey/just/releases/download/{v}/SHA256SUMS|just"
    "ast-grep|0.51.4|x86_64:aarch64|https://github.com/ast-grep/ast-grep/releases/download/{v}/app-{a}-unknown-linux-gnu.zip|-|ast-grep"
    "golangci-lint|2.16.0|amd64:arm64|https://github.com/golangci/golangci-lint/releases/download/v{v}/golangci-lint-{v}-linux-{a}.tar.gz|https://github.com/golangci/golangci-lint/releases/download/v{v}/golangci-lint-{v}-checksums.txt|golangci-lint"
    "awscli|2.43.7|x86_64:aarch64|https://awscli.amazonaws.com/awscli-exe-linux-{a}-{v}.zip|-|aws/dist/aws,aws/dist/aws_completer"
    "mws|latest|amd64:arm64|https://github.com/sustinbebustin/mws/releases/download/v{v}/mws_{v}_linux_{a}.tar.gz|https://github.com/sustinbebustin/mws/releases/download/v{v}/checksums.txt|mws"
    "hush|latest|x64:arm64|https://github.com/sustinbebustin/hush/releases/download/v{v}/hush-linux-{a}|https://github.com/sustinbebustin/hush/releases/download/v{v}/SHA256SUMS|hush"
    "qrun|latest|amd64:arm64|https://github.com/sustinbebustin/qrun/releases/download/v{v}/qrun_{v}_linux_{a}.tar.gz|https://github.com/sustinbebustin/qrun/releases/download/v{v}/checksums.txt|qrun"
    "understudy|latest|amd64:arm64|https://github.com/sustinbebustin/understudy/releases/download/v{v}/understudy_{v}_linux_{a}.tar.gz|https://github.com/sustinbebustin/understudy/releases/download/v{v}/checksums.txt|understudy"
)

component_linux_releases_install() {
    mkdir -p "$LINUX_RELEASES_OPT_DIR" "$LINUX_RELEASES_BIN_DIR"
    __linux_releases_on_path

    local row status=0
    for row in "${LINUX_RELEASES[@]}"; do
        __install_linux_release "$row" || status=1
    done
    return "$status"
}

# Follows the package update question (see __package_update_confirmed), but
# asks it only when a release is not installed at its row's version: the pin,
# or for a latest row the newest release.
component_linux_releases_update() {
    __linux_releases_on_path
    __pending_linux_releases
    local pending="$LINUX_RELEASES_PENDING"
    if [[ "$DOT_PACKAGE_UPDATE_ANSWER" == "no" ]] || { [[ -n "$pending" ]] && ! __package_update_confirmed; }; then
        __print_info "Skipped the Linux releases update${pending:+ (pending: ${pending})}"
        return 0
    fi
    if [[ -z "$pending" ]]; then
        __print_success "All ${#LINUX_RELEASES[@]} Linux releases are up to date"
        return 0
    fi
    component_linux_releases_install
}

# Later components in this run (hooks needs go) look in ~/.local/bin before a
# new shell picks it up from .zshenv.
__linux_releases_on_path() {
    case ":$PATH:" in
        *":${LINUX_RELEASES_BIN_DIR}:"*) ;;
        *) export PATH="${LINUX_RELEASES_BIN_DIR}:${PATH}" ;;
    esac
}

# Set LINUX_RELEASES_PENDING to the "<name> <version>" of each release not
# installed at its row's version, comma-separated. It sets a variable, not
# stdout, so what a latest lookup prints reaches the terminal.
__pending_linux_releases() {
    local row
    LINUX_RELEASES_PENDING=""
    for row in "${LINUX_RELEASES[@]}"; do
        __parse_linux_release "$row" || continue
        __linux_release_is_current || LINUX_RELEASES_PENDING="${LINUX_RELEASES_PENDING:+${LINUX_RELEASES_PENDING}, }${LR_NAME} ${LR_VERSION}"
    done
}

# A latest row is checked against what is installed, so the check needs no
# network and a newer release is not a failure.
component_linux_releases_check() {
    local row bin
    for row in "${LINUX_RELEASES[@]}"; do
        __parse_linux_release "$row" "" installed || continue
        if ! __linux_release_is_current; then
            __print_warning "Check failed: ${LR_NAME} ${LR_VERSION} is installed (run: ${SCRIPT_NAME} init --only linux_releases)"
            continue
        fi
        __print_success "${LR_NAME} ${LR_VERSION} is installed"
        for bin in ${LR_BINS//,/ }; do
            bin="$(basename "$bin")"
            if ! __linux_release_bin_resolves "$bin"; then
                __print_warning "${bin} resolves to $(command -v "$bin" 2>/dev/null || echo nothing), not ${LINUX_RELEASES_BIN_DIR}/${bin} (check PATH order in .zshenv)"
            fi
        done
    done
}

# Succeed when BIN on PATH is the one in LINUX_RELEASES_BIN_DIR. Directories
# are compared resolved, since PATH may spell it another way (uv's env script
# adds ~/.local/share/../bin).
__linux_release_bin_resolves() {
    local resolved
    resolved="$(command -v "$1" 2>/dev/null)" || return 1
    [[ "$(cd "$(dirname "$resolved")" 2>/dev/null && pwd -P)" == "$(cd "$LINUX_RELEASES_BIN_DIR" 2>/dev/null && pwd -P)" ]]
}

# Split a LINUX_RELEASES row into LR_NAME, LR_VERSION, LR_URL, LR_SUMS_URL
# ("-" for none), LR_BINS, and LR_TARGET for an arch (default: this machine's;
# ignored by a go build, whose arches are "-"). A "latest" version becomes the
# newest release's, or with $3 = installed, the one in place.
__parse_linux_release() {
    local row="$1"
    local machine="${2:-$(uname -m)}"
    local latest_from="${3:-newest}"
    local arches arch
    IFS='|' read -r LR_NAME LR_VERSION arches LR_URL LR_SUMS_URL LR_BINS <<< "$row"
    case "$arches:$machine" in
        -:*) arch="" ;;
        *:x86_64|*:amd64) arch="${arches%%:*}" ;;
        *:aarch64|*:arm64) arch="${arches#*:}" ;;
        *)
            __print_error "No ${LR_NAME} release for ${machine}: the table covers x86_64 and arm64"
            return 1
            ;;
    esac
    if [[ "$LR_VERSION" == latest ]]; then
        __resolve_latest_linux_release "$latest_from" || return 1
    fi
    LR_URL="$(__expand_release_template "$LR_URL" "$LR_VERSION" "$arch" "")"
    if [[ "$LR_SUMS_URL" != "-" ]]; then
        LR_SUMS_URL="$(__expand_release_template "$LR_SUMS_URL" "$LR_VERSION" "$arch" "$LR_URL")"
    fi
    LR_TARGET="${LINUX_RELEASES_OPT_DIR}/${LR_NAME}-${LR_VERSION}"
}

# Replace the split row's LR_VERSION "latest" with a version: the newest
# release's ($1 = newest), or the installed one ($1 = installed). When the
# newest cannot be looked up, the installed version stands in with a warning,
# so an update without the network keeps what it has; with nothing installed
# that is an error. With $1 = installed and nothing installed it stays
# "latest", which no install matches.
__resolve_latest_linux_release() {
    local installed newest
    installed="$(__installed_linux_release_version)"
    if [[ "$1" == installed ]]; then
        LR_VERSION="${installed:-latest}"
        return 0
    fi
    if newest="$(__latest_linux_release_version "$LR_URL")"; then
        LR_VERSION="$newest"
        return 0
    fi
    if [[ -z "$installed" ]]; then
        __print_error "Could not look up the latest ${LR_NAME} release, and none is installed (check the network, then rerun)"
        return 1
    fi
    __print_warning "Could not look up the latest ${LR_NAME} release (check the network); ${LR_NAME} ${installed} stays installed"
    LR_VERSION="$installed"
}

# Print the version of the split row's tool that ~/.local/bin links to;
# nothing when it is not installed.
__installed_linux_release_version() {
    local first_bin="${LR_BINS%%,*}" prefix="${LINUX_RELEASES_OPT_DIR}/${LR_NAME}-" link
    link="$(readlink "${LINUX_RELEASES_BIN_DIR}/$(basename "$first_bin")" 2>/dev/null)" || return 0
    [[ "$link" == "$prefix"* ]] || return 0
    link="${link#"$prefix"}"
    printf '%s\n' "${link%%/*}"
}

# Print the newest version of the github.com release download URL template
# $1: the tag its repo's releases/latest page redirects to, without a leading
# "v". The version names a directory, so anything but digits, letters, dots
# and dashes after a leading digit is refused.
__latest_linux_release_version() {
    local url="$1" final version
    local version_pattern='^[0-9][0-9A-Za-z.-]*$'
    case "$url" in
        https://github.com/*/*/releases/download/*) ;;
        *)
            __print_error "Cannot look up the latest release of ${url}: only a github.com release download can be latest"
            return 1
            ;;
    esac
    final="$(__final_url "${url%%/releases/download/*}/releases/latest")" || return 1
    [[ "$final" == */releases/tag/* ]] || return 1
    version="${final##*/releases/tag/}"
    version="${version#v}"
    [[ "$version" =~ $version_pattern ]] || return 1
    printf '%s\n' "$version"
}

# Replace {url}, {v}, and {a} in a template.
__expand_release_template() {
    local template="$1" url_token='{url}' version_token='{v}' arch_token='{a}'
    template="${template//$url_token/$4}"
    template="${template//$version_token/$2}"
    template="${template//$arch_token/$3}"
    printf '%s\n' "$template"
}

# True when the parsed release is unpacked and every binary link points into it.
__linux_release_is_current() {
    [[ -d "$LR_TARGET" ]] || return 1
    local bin
    for bin in ${LR_BINS//,/ }; do
        [[ "$(readlink "${LINUX_RELEASES_BIN_DIR}/$(basename "$bin")" 2>/dev/null)" == "${LR_TARGET}/"* ]] || return 1
    done
}

__install_linux_release() {
    __parse_linux_release "$1" || return 1
    if __linux_release_is_current; then
        __print_success "${LR_NAME} ${LR_VERSION} is installed"
        return 0
    fi

    __print_info "Installing ${LR_NAME} ${LR_VERSION} to $(__tilde "$LR_TARGET")..."
    local work_dir
    work_dir="$(mktemp -d)" || return 1
    if ! __fetch_linux_release "$work_dir"; then
        rm -rf "$work_dir"
        __print_error "Failed to install ${LR_NAME} ${LR_VERSION}; any earlier version is left in place"
        return 1
    fi
    rm -rf "$LR_TARGET"
    mv "${work_dir}/unpacked" "$LR_TARGET"
    rm -rf "$work_dir"

    local bin bin_path
    for bin in ${LR_BINS//,/ }; do
        bin_path="$(__linux_release_bin_path "$LR_TARGET" "$bin")"
        if [[ ! -x "$bin_path" ]]; then
            __print_error "${LR_NAME} ${LR_VERSION} has no executable '${bin}' (the release layout changed; fix its row in LINUX_RELEASES)"
            return 1
        fi
        ln -sfn "$bin_path" "${LINUX_RELEASES_BIN_DIR}/$(basename "$bin")"
    done
    find "$LINUX_RELEASES_OPT_DIR" -mindepth 1 -maxdepth 1 -name "${LR_NAME}-[0-9]*" ! -path "$LR_TARGET" -exec rm -rf {} +
    __print_success "${LR_NAME} ${LR_VERSION} installed"
}

# Download the parsed release into $1, verify it, and unpack it to $1/unpacked;
# or, for a go: source, build it there.
__fetch_linux_release() {
    local work_dir="$1"
    if [[ "$LR_URL" == go:* ]]; then
        __build_linux_release_with_go "${work_dir}/unpacked"
        return
    fi
    local asset="${work_dir}/${LR_URL##*/}"
    if ! __download_url "$LR_URL" "$asset"; then
        __print_error "Download failed: ${LR_URL}"
        return 1
    fi
    if [[ "$LR_SUMS_URL" != "-" ]]; then
        __verify_release_checksum "$asset" "$LR_SUMS_URL" || return 1
    fi

    local unpacked="${work_dir}/unpacked" first_bin="${LR_BINS%%,*}"
    mkdir -p "$unpacked"
    case "$asset" in
        *.tar.gz|*.tgz) tar -xzf "$asset" -C "$unpacked" ;;
        *.zip) unzip -q "$asset" -d "$unpacked" ;;
        *) cp "$asset" "${unpacked}/${first_bin}" && chmod +x "${unpacked}/${first_bin}" ;;
    esac
}

# Build the parsed go: source into $1 with `go install`. GOTOOLCHAIN=local
# keeps the build on the pinned go instead of letting go fetch a toolchain the
# module asks for; go checks the module against the Go checksum database.
__build_linux_release_with_go() {
    local bin_dir="$1" module="${LR_URL#go:}"
    mkdir -p "$bin_dir"
    if ! GOBIN="$bin_dir" GOTOOLCHAIN=local go install "$module"; then
        __print_error "go install ${module} failed (go's output is above; the pinned go may be older than the module needs)"
        return 1
    fi
}

# Check a file against a checksum file: a "<sha256>  <name>" list (a leading *
# or ./ on the name is allowed), or a file holding just the one checksum.
__verify_release_checksum() {
    local file="$1" sums_url="$2"
    local name sums expected actual
    name="$(basename "$file")"
    if ! sums="$(__download_url "$sums_url" -)"; then
        __print_error "Could not download checksums: ${sums_url}"
        return 1
    fi
    expected="$(awk -v f="$name" '$2 == f || $2 == "*" f || $2 == "./" f { print $1; exit }' <<< "$sums")"
    if [[ -z "$expected" && "$(grep -c . <<< "$sums")" -eq 1 ]]; then
        expected="$(awk 'NF { print $1; exit }' <<< "$sums")"
    fi
    if [[ -z "$expected" ]]; then
        __print_error "No checksum for ${name} in ${sums_url}"
        return 1
    fi
    actual="$(sha256sum "$file" | awk '{ print $1 }')"
    if [[ "$actual" != "$expected" ]]; then
        __print_error "Checksum mismatch for ${name}: expected ${expected}, got ${actual}; the download was discarded"
        return 1
    fi
}

# Print the path of binary $2 inside release dir $1.
__linux_release_bin_path() {
    local dir="$1" bin="$2"
    if [[ "$bin" == */* ]]; then
        printf '%s\n' "${dir}/${bin}"
    else
        find "$dir" -type f -name "$bin" -print -quit
    fi
}
