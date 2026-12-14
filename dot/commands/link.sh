# dot link / dot unlink: a dot symlink in ~/.local/bin, for shells and users
# that don't get dot/bin on PATH from home/.config/zsh/.zshenv.

DOT_LINK_PATH="${HOME}/.local/bin/dot"
# Where dot lived before it became a directory; old links point here.
DOT_LEGACY_ENTRY="${DOTFILES_DIR}/dot"

cmd_link_usage() {
    cat << EOF
USAGE:
    ${SCRIPT_NAME} link

Symlink ${DOT_ROOT}/bin/dot at ${DOT_LINK_PATH}, replacing an older dot link.
EOF
}

cmd_unlink_usage() {
    cat << EOF
USAGE:
    ${SCRIPT_NAME} unlink

Remove the dot symlinks in ~/.local/bin and /usr/local/bin.
EOF
}

cmd_link() {
    __require_no_args link "$@" || return 1
    if [[ -e "$DOT_LINK_PATH" && ! -L "$DOT_LINK_PATH" ]]; then
        __print_error "Refusing to replace ${DOT_LINK_PATH}: it is not a symlink (move it aside, then rerun)"
        return 1
    fi
    mkdir -p "$(dirname "$DOT_LINK_PATH")"
    ln -sfn "${DOT_ROOT}/bin/dot" "$DOT_LINK_PATH"
    __print_success "Linked ${DOT_LINK_PATH} -> ${DOT_ROOT}/bin/dot"
    case ":$PATH:" in
        *":$(dirname "$DOT_LINK_PATH"):"*) ;;
        *) __print_info "Add $(dirname "$DOT_LINK_PATH") to PATH" ;;
    esac
}

cmd_unlink() {
    __require_no_args unlink "$@" || return 1
    local found=false link_path
    for link_path in "$DOT_LINK_PATH" /usr/local/bin/dot; do
        [[ -L "$link_path" ]] || continue
        if rm "$link_path"; then
            __print_success "Removed ${link_path}"
            found=true
        else
            __print_error "Failed to remove ${link_path}"
        fi
    done
    if [[ "$found" == false ]]; then
        __print_warning "No dot symlink found"
    fi
}

# True unless ~/.local/bin/dot is a link to where dot lived before dot/bin.
__no_stale_dot_link() {
    ! __links_to "$DOT_LEGACY_ENTRY" "$DOT_LINK_PATH"
}

# Repoint a link to the old single-file dot at dot/bin/dot (stow runs this).
__repair_dot_link() {
    __no_stale_dot_link && return 0
    ln -sfn "${DOT_ROOT}/bin/dot" "$DOT_LINK_PATH"
    __print_success "Repointed ${DOT_LINK_PATH} at ${DOT_ROOT}/bin/dot (dot moved into dot/bin)"
}
