# Agent settings (Claude Code, Factory Droid).
#
# home/.claude/settings.json and home/.factory/settings.json are gitignored but
# stowed like any other file, so every Claude account links the same one. They
# stay out of git because the agent writes to them (/permissions, /model,
# trusted folders) and much of each is personal. The tracked settings.base.json
# beside each holds what this setup needs -- hooks, statusline, env, baseline
# permissions, custom models -- and this merges it into settings.json,
# creating it on a fresh clone. The base wins on the keys it defines; every
# other key is left alone. Objects merge key by key. Arrays of plain values
# (permission rules) are unioned, so rules added locally survive; any other
# array (hook entries, custom models) is replaced, so a changed entry doesn't
# linger beside its old version. A key deleted from the base is not deleted
# locally -- dot can't tell it from one added by hand.
__define_component settings all optional "Agent settings (settings.base.json merge)"

# Dirs holding a settings.base.json to merge into the settings.json beside it.
SETTINGS_PKG_DIRS=("${HOME_DIR}/.claude" "${HOME_DIR}/.factory")

# shellcheck disable=SC2016  # jq program; $b and $u are jq variables
SETTINGS_MERGE='
def scalars: all(.[]; type != "object" and type != "array");
def merge($b):
  if type == "object" and ($b | type) == "object" then
    reduce ($b | keys_unsorted[]) as $k (.; .[$k] |= merge($b[$k]))
  elif type == "array" and ($b | type) == "array" and scalars and ($b | scalars) then
    . as $u | $u + [$b[] | select(. as $x | $u | index([$x]) | not)]
  else $b end;
merge($base[0])'

# Runs before stow, so a fresh clone has a settings.json to link. A failed
# merge leaves that file as it was, and stow still links it.
component_settings_install() {
    local dir status=0
    for dir in "${SETTINGS_PKG_DIRS[@]}"; do
        __sync_settings "$dir" || status=1
    done
    return "$status"
}

component_settings_check() {
    local dir settings
    for dir in "${SETTINGS_PKG_DIRS[@]}"; do
        settings="${dir}/settings.json"
        if [[ ! -f "$settings" ]]; then
            __print_warning "$settings is missing (run: ${SCRIPT_NAME} stow)"
        elif ! __command_exists jq; then
            __print_warning "Can't check $settings: jq is not installed (run: ${SCRIPT_NAME} init --only packages)"
        elif cmp -s <(__render_settings "$dir" 2>/dev/null) "$settings"; then
            __print_success "${dir##*/}/settings.json is up to date with settings.base.json"
        else
            __print_warning "$settings is behind settings.base.json, or isn't valid JSON (run: ${SCRIPT_NAME} stow)"
        fi
    done
}

# Print dir $1's settings.json with its settings.base.json merged in.
__render_settings() {
    jq --indent 2 --slurpfile base "$1/settings.base.json" "$SETTINGS_MERGE" "$1/settings.json"
}

# Bring dir $1's settings.json up to date with its base: create it from the
# base when missing, else merge, backing up the previous file and showing what
# changed.
__sync_settings() {
    local dir="$1" base target tmp backup_dir
    base="${dir}/settings.base.json"
    target="${dir}/settings.json"

    if [[ ! -e "$target" ]]; then
        cp "$base" "$target"
        __print_success "Created $target from settings.base.json"
        return 0
    fi
    if ! __command_exists jq; then
        __print_warning "Can't merge settings.base.json into $target: jq is not installed. $target is unchanged; install jq and rerun '${SCRIPT_NAME} stow'"
        return 1
    fi

    tmp="$(mktemp)"
    if ! __render_settings "$dir" > "$tmp"; then
        rm -f "$tmp"
        __print_warning "Can't merge settings.base.json into $target: one of them isn't valid JSON (see the jq error above). $target is unchanged; fix the JSON and rerun '${SCRIPT_NAME} stow'"
        return 1
    fi
    if cmp -s "$tmp" "$target"; then
        rm -f "$tmp"
        __print_success "${dir##*/}/settings.json is up to date"
        return 0
    fi
    # Keyed by package dir (.claude, .factory) so two merges in one second don't collide.
    backup_dir="${BACKUPS_DIR}/$(date +%Y%m%d_%H%M%S)/${dir##*/}"
    mkdir -p "$backup_dir"
    cp -p "$target" "${backup_dir}/settings.json"
    diff -u "$target" "$tmp" || true
    # Written in place rather than moved, keeping the file's mode.
    cat "$tmp" > "$target"
    rm -f "$tmp"
    __print_success "Merged settings.base.json into $target (previous copy in ${backup_dir})"
}
