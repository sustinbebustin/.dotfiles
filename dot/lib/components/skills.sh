# Skills, commands, and agents from home/.agents, the config Claude Code and
# Factory Droid share. The tree is stow-ignored (home/.stow-local-ignore):
# stow can express neither the category flattening below nor the folder-level
# link each skill, and each commands/agents dir, is published as.
#
# Claude Code and Droid only read <skills dir>/<name>/SKILL.md (depth 1), so the
# source may group skills under an optional one-level category dir for human
# clarity (e.g. skills/meta/claude-docs/); that layer is flattened here.
# Agents reach Droid and Antigravity as generated subagents instead (the subagents component).
__define_component skills all required "Skills, commands, and agents"

AGENTS_SRC_DIR="${HOME_DIR}/.agents"
SKILLS_SRC_DIR="${AGENTS_SRC_DIR}/skills"

component_skills_install() {
    __stow_skills "${HOME}/.claude/skills" || return 1
    __stow_skills "${HOME}/.agents/skills" || return 1
    __link_shared_dirs "${HOME}/.claude" commands agents || return 1
    __link_shared_dirs "${HOME}/.factory" commands
}

component_skills_check() {
    local listing
    listing="$(__enumerate_skills)" || return 1
    local dst
    for dst in "${HOME}/.claude/skills" "${HOME}/.agents/skills"; do
        __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "Every skill is linked in $(__tilde "$dst")" \
            __skills_are_linked "$listing" "$dst"
    done
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "$(__tilde "${HOME}/.claude")/commands and agents are linked" \
        __shared_dirs_are_linked "${HOME}/.claude" commands agents
    __doctor_check --warn --hint "run: ${SCRIPT_NAME} stow" "$(__tilde "${HOME}/.factory")/commands is linked" \
        __shared_dirs_are_linked "${HOME}/.factory" commands
}

# Returns: flat | category | invalid
__skill_dir_kind() {
    local dir="$1"
    if [[ -f "$dir/SKILL.md" ]]; then
        printf 'flat\n'
        return
    fi
    local has_any=0 entry base
    while IFS= read -r -d '' entry; do
        base="${entry##*/}"
        case "$base" in .*|README*|LICENSE*) continue ;; esac
        if [[ -d "$entry" && -f "$entry/SKILL.md" ]]; then
            has_any=1
        else
            printf 'invalid\n'
            return
        fi
    done < <(find "$dir" -mindepth 1 -maxdepth 1 -print0 2>/dev/null)
    if [[ $has_any -eq 1 ]]; then
        printf 'category\n'
    else
        printf 'invalid\n'
    fi
}

# Print "<skill-name>|<source-dir>" for every skill in the source tree, with
# the optional category layer flattened away. Fails on duplicate names, which
# would otherwise silently collide in the destination dirs.
__enumerate_skills() {
    local seen_names="" entry kind name child child_name
    while IFS= read -r -d '' entry; do
        name="${entry##*/}"
        case "$name" in .git*|README*|LICENSE*) continue ;; esac
        [[ -d "$entry" ]] || continue
        kind="$(__skill_dir_kind "$entry")"
        case "$kind" in
            flat)
                case ":$seen_names:" in
                    *":$name:"*)
                        __print_error "Duplicate skill name: $name (at $entry); skill names must be unique across categories"
                        return 1
                        ;;
                esac
                seen_names="${seen_names}:${name}"
                printf '%s|%s\n' "$name" "$entry"
                ;;
            category)
                while IFS= read -r -d '' child; do
                    child_name="${child##*/}"
                    case "$child_name" in .*|README*|LICENSE*) continue ;; esac
                    [[ -d "$child" && -f "$child/SKILL.md" ]] || continue
                    case ":$seen_names:" in
                        *":$child_name:"*)
                            __print_error "Duplicate skill name: $child_name (in category $name); skill names must be unique across categories"
                            return 1
                            ;;
                    esac
                    seen_names="${seen_names}:${child_name}"
                    printf '%s|%s\n' "$child_name" "$child"
                done < <(find "$entry" -mindepth 1 -maxdepth 1 -type d -print0 2>/dev/null)
                ;;
            invalid)
                __print_error "Skill dir $entry has no SKILL.md and isn't a category of skills"
                return 1
                ;;
        esac
    done < <(find "$SKILLS_SRC_DIR" -mindepth 1 -maxdepth 1 -print0 2>/dev/null)
}

__stow_skills() {
    local dst="$1" listing
    [[ -d "$SKILLS_SRC_DIR" ]] || return 0
    __print_info "Linking skills into $(__tilde "$dst")..."
    # Command substitution (not a pipe) so an enumeration failure -- duplicate
    # name, malformed skill dir -- aborts before anything is linked.
    listing="$(__enumerate_skills)" || return 1
    mkdir -p "$dst"
    __prune_dead_links "$dst"
    local skill count=0
    while IFS= read -r skill; do
        [[ -n "$skill" ]] || continue
        __link_tree "${skill#*|}" "$dst/${skill%%|*}" || return 1
        ((++count))
    done <<< "$listing"
    __print_success "Linked $count skill(s) -> $(__tilde "$dst")"
}

# True when every "<name>|<source>" line of $1 is linked in dir $2.
__skills_are_linked() {
    local listing="$1" dst="$2" skill
    while IFS= read -r skill; do
        [[ -n "$skill" ]] || continue
        __links_to "${skill#*|}" "$dst/${skill%%|*}" || return 1
    done <<< "$listing"
}

# Link each named home/.agents/<name> dir into harness dir $1.
__link_shared_dirs() {
    local dst="$1" name
    shift
    mkdir -p "$dst"
    for name in "$@"; do
        __link_tree "${AGENTS_SRC_DIR}/$name" "$dst/$name" || return 1
    done
    __print_success "Linked $* -> $(__tilde "$dst")"
}

__shared_dirs_are_linked() {
    local dst="$1" name
    shift
    for name in "$@"; do
        __links_to "${AGENTS_SRC_DIR}/$name" "$dst/$name" || return 1
    done
}
