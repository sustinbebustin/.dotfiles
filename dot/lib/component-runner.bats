#!/usr/bin/env bats
# Component runner: phase order, required vs optional failures, dry runs.

setup() {
    load "../tests/test-helpers"
    load_dot_for_test
    reset_components_for_test
    RAN=""
    __define_component stub_a all optional "A"
    __define_component stub_b all required "B"
    __define_component stub_c all optional "C"
    component_stub_a_install() { RAN+="a "; return 1; }
    component_stub_b_install() { RAN+="b "; }
    component_stub_c_install() { RAN+="c "; }
    component_stub_a_check() { RAN+="a "; }
    component_stub_b_check() { RAN+="b "; return 1; }
    component_stub_c_check() { RAN+="c "; }
}

teardown() {
    cleanup_dot_test
}

@test "an optional failure is reported and the run continues" {
    __run_component_phase install > "${DOT_TEST_TMP}/out" 2>&1
    [ "$RAN" = "a b c " ]
    grep -q "Failed: stub_a" "${DOT_TEST_TMP}/out"
}

@test "a required install failure stops the run" {
    component_stub_b_install() { RAN+="b "; return 1; }
    assert_fails __run_component_phase install > "${DOT_TEST_TMP}/out" 2>&1
    [ "$RAN" = "a b " ]
    grep -q "Required component stub_b failed; stopping" "${DOT_TEST_TMP}/out"
}

@test "check runs every component, then fails for a required failure" {
    assert_fails __run_component_phase check > "${DOT_TEST_TMP}/out" 2>&1
    [ "$RAN" = "a b c " ]
}

@test "dry run prints the plan and runs nothing" {
    DOT_DRY_RUN=true
    run __run_component_phase update
    [ "$status" -eq 0 ]
    [ "$RAN" = "" ]
    [[ "$output" == *"Would run component_stub_a_install"* ]]
}
