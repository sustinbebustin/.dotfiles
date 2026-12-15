# Agent settings (Claude Code, Factory Droid, Antigravity CLI).
#
# home/.claude/settings.json and home/.factory/settings.json are gitignored but
# stowed like any other file, so every Claude account links the same one.
# Antigravity CLI atomically replaces ~/.gemini/antigravity-cli/settings.json on
# save (0600), which would break a symlink, so its base merges straight into the
# live file in ~ instead of going through stow.
#
# Settings stay out of git because each agent writes to them (/permissions,
# /model, trusted folders) and much of each is personal. The tracked
# settings.base.json holds what this setup needs -- hooks, statusline, env,
# baseline permissions, custom models -- and this merges it into settings.json,
# creating it on a fresh clone. The base wins on the keys it defines; every
# other key is left alone. Objects merge key by key. Arrays of plain values
# (permission rules) are unioned, so rules added locally survive; any other
# array (hook entries, custom models) is replaced, so a changed entry doesn't
# linger beside its old version. A key deleted from the base is not deleted
# locally -- dot can't tell it from one added by hand.
__define_component settings all optional "Agent settings (settings.base.json merge)"

# Dirs holding a settings.base.json to merge into the settings.json beside it.
SETTINGS_PKG_DIRS=("${HOME_DIR}/.claude" "${HOME_DIR}/.factory")

# "<base>|<target>" pairs whose target lives directly in ~ (not stowed).
SETTINGS_LIVE_PAIRS=(
    "${HOME_DIR}/.gemini/antigravity-cli/settings.base.json|${HOME}/.gemini/antigravity-cli/settings.json"
)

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
    local dir pair status=0
    for dir in "${SETTINGS_PKG_DIRS[@]}"; do
        __sync_settings "$dir" || status=1
    done
    for pair in "${SETTINGS_LIVE_PAIRS[@]}"; do
        __sync_settings "${pair%%|*}" "${pair#*|}" || status=1
    done
    return "$status"
}

component_settings_check() {
    local dir pair
    for dir in "${SETTINGS_PKG_DIRS[@]}"; do
        __check_settings "${dir}/settings.base.json" "${dir}/settings.json"
    done
    for pair in "${SETTINGS_LIVE_PAIRS[@]}"; do
        __check_settings "${pair%%|*}" "${pair#*|}"
    done
}

__check_settings() {
    local base="$1" settings="$2" label
    label="$(__settings_label "$settings")"
    if [[ ! -f "$settings" ]]; then
        __print_warning "$settings is missing (run: ${SCRIPT_NAME} stow)"
    elif ! __command_exists jq; then
        __print_warning "Can't check $settings: jq is not installed (run: ${SCRIPT_NAME} init --only packages)"
    elif __settings_json_equal <(__render_settings "$base" "$settings" 2>/dev/null) "$settings"; then
        __print_success "${label}/settings.json is up to date with settings.base.json"
    else
        __print_warning "$settings is behind settings.base.json, or isn't valid JSON (run: ${SCRIPT_NAME} stow)"
    fi
}

__settings_label() {
    local parent="${1%/*}"
    printf '%s\n' "${parent##*/}"
}

# True when JSON file $1 and JSON file $2 are semantically identical (ignoring
# key order and whitespace, which harnesses like agy normalize on startup).
__settings_json_equal() {
    local a="$1" b="$2" norm_a norm_b
    norm_a="$(jq -S . "$a" 2>/dev/null)" || return 1
    norm_b="$(jq -S . "$b" 2>/dev/null)" || return 1
    [[ -n "$norm_a" && "$norm_a" == "$norm_b" ]]
}

# Print target $2 with base $1 merged in. Also accepts a single pkg dir arg.
__render_settings() {
    local base target
    if [[ $# -eq 1 ]]; then
        base="$1/settings.base.json"
        target="$1/settings.json"
    else
        base="$1"
        target="$2"
    fi
    jq --indent 2 --slurpfile base "$base" "$SETTINGS_MERGE" "$target"
}

# Bring settings.json up to date with its base: create it from the base when
# missing, else merge, backing up the previous file and showing what changed.
# Accepts either a pkg dir ($1) or an explicit (<base>, <target>) pair.
__sync_settings() {
    local base target label tmp backup_dir
    if [[ $# -eq 1 ]]; then
        base="${1}/settings.base.json"
        target="${1}/settings.json"
    else
        base="$1"
        target="$2"
    fi
    label="$(__settings_label "$target")"

    if [[ ! -e "$target" ]]; then
        mkdir -p "${target%/*}"
        cp "$base" "$target"
        __print_success "Created $target from settings.base.json"
        return 0
    fi
    if ! __command_exists jq; then
        __print_warning "Can't merge settings.base.json into $target: jq is not installed. $target is unchanged; install jq and rerun '${SCRIPT_NAME} stow'"
        return 1
    fi

    tmp="$(mktemp)"
    if ! __render_settings "$base" "$target" > "$tmp"; then
        rm -f "$tmp"
        __print_warning "Can't merge settings.base.json into $target: one of them isn't valid JSON (see the jq error above). $target is unchanged; fix the JSON and rerun '${SCRIPT_NAME} stow'"
        return 1
    fi
    if cmp -s "$tmp" "$target" || __settings_json_equal "$tmp" "$target"; then
        rm -f "$tmp"
        __print_success "${label}/settings.json is up to date"
        return 0
    fi
    # Keyed by parent dir (.claude, .factory, antigravity-cli) so two merges in
    # one second don't collide.
    backup_dir="${BACKUPS_DIR}/$(date +%Y%m%d_%H%M%S)/${label}"
    mkdir -p "$backup_dir"
    cp -p "$target" "${backup_dir}/settings.json"
    diff -u "$target" "$tmp" || true
    # Written in place rather than moved, keeping the file's mode.
    cat "$tmp" > "$target"
    rm -f "$tmp"
    __print_success "Merged settings.base.json into $target (previous copy in ${backup_dir})"
}
