# Component runner: walks the registry (component-registry.sh) and runs one
# phase for each selected component.
#   install  `dot init`    stops at the first failed required component
#   update   `dot update`  same; components without an update step run install
#   check    `dot doctor`  runs every check; failed required checks are critical

# true: print the plan (which function each component would run) and run nothing.
DOT_DRY_RUN=false

# Run one phase for every selected component. Returns 1 when a required
# component failed (install/update stop there; check runs everything first).
# Ends with one line naming the components that failed, if any.
__run_component_phase() {
    local phase="$1"
    case "$phase" in
        install|update|check) ;;
        *) __print_error "Unknown component phase '${phase}': expected install, update, or check"; return 1 ;;
    esac

    local selected=()
    local name
    # The ${a[@]+...} form keeps bash 3.2 (fresh macOS) happy with empty arrays under set -u.
    for name in ${DOT_COMPONENTS[@]+"${DOT_COMPONENTS[@]}"}; do
        if __component_is_selected "$name"; then
            selected+=("$name")
        fi
    done
    if [[ ${#selected[@]} -eq 0 ]]; then
        __print_warning "No components selected for this machine"
        return 0
    fi

    local index=0
    local total="${#selected[@]}"
    local phase_function
    local failed=()
    local required_failed=false
    for name in "${selected[@]}"; do
        ((++index))
        echo -e "\n${BLUE}[${index}/${total}]${RESET} ${BOLD}$(__component_title "$name")${RESET} ${CYAN}(${name})${RESET}"

        if ! phase_function="$(__component_phase_function "$name" "$phase")"; then
            __print_info "No ${phase} step"
            continue
        fi
        if [[ "$DOT_DRY_RUN" == true ]]; then
            __print_info "Would run ${phase_function}"
            continue
        fi

        "$phase_function" && continue
        failed+=("$name")
        if __component_is_required "$name"; then
            required_failed=true
            if [[ "$phase" != "check" ]]; then
                __print_error "Required component ${name} failed; stopping (fix it, then rerun with --only ${name})"
                break
            fi
        fi
    done

    if [[ ${#failed[@]} -gt 0 ]]; then
        echo ""
        __print_error "Failed: ${failed[*]}"
    fi
    [[ "$required_failed" == false ]]
}
