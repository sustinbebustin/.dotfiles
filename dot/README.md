# dot

`dot` sets up, updates, and checks a machine (macOS, Debian/Ubuntu) from this
repo. It is Bash, split into small files, with no dependencies beyond what a
fresh Mac or Ubuntu box has (`/bin/bash` 3.2 on macOS included).

```bash
dot init                     # install everything (new machine)
dot init --headless          # container or VM: no prompts, no desktop-only components
dot update                   # pull the repo, then update everything
dot doctor                   # check everything; exits 1 on critical problems
dot update --only stow,skills  # any of init/update/doctor, limited to some components
dot init --dry-run           # print the plan, change nothing
```

`dot help` lists every command and component; `dot <command> --help` shows its
options. `.zshenv` puts `dot/bin` on PATH; `dot link` adds a `~/.local/bin/dot`
link for other shells.

## How it works

Everything `dot` installs is a **component**: one file in
`lib/components/<name>.sh` with up to three steps.

| Step | Run by | Rule |
|------|--------|------|
| `component_<name>_install` | `dot init` | required; must be safe to run again (skip what is already there) |
| `component_<name>_update`  | `dot update` | optional; when missing, update runs install |
| `component_<name>_check`   | `dot doctor` | required; prints `[ok]`/`[warn]`/`[error]` lines, returns 1 only for real problems |

`init`, `update`, and `doctor` walk the same ordered list
(`DOT_COMPONENT_ORDER` in `lib/component-registry.sh`), so a tool can't be
installed by `init` and then forgotten by `update` or `doctor`. `dot stow` runs
the install step of the components that link config (`DOT_STOW_COMPONENTS`).

Each component declares its platform (`all`, `darwin`, `linux`) and whether it
is `required` (failure stops init/update; a failed check is critical) or
`optional` (warn and continue). A run ends by naming the components that failed.

`init`, `update`, and `stow` take a run lock (`~/.local/state/dot/run.lock`), so
a container's first boot and a manual run never run stow or apt at the same time.
`update` restarts itself with the new code when the pull changed `dot/`.

`--headless` answers every prompt with its default (prompts also do that when
stdin is not a terminal) and skips `herdr_mods`. Extra Claude accounts are never
prompted for: add them later with `dot claude add`.

## Layout

```text
dot/
├── bin/dot                    # entry point: finds the repo, loads lib/, runs dot_main
├── lib/
│   ├── dot-lib.sh             # loads everything below in order
│   ├── dot-main.sh            # global options, command dispatch, command list
│   ├── terminal-output.sh     # __print_*, __confirm, __try, __doctor_check
│   ├── remote-download.sh     # __download_url, __run_remote_installer (retries; no curl | bash)
│   ├── run-lock.sh            # __acquire_run_lock / __release_run_lock
│   ├── platform-detect.sh     # DOT_OS, DOT_PACKAGE_MANAGER, __as_root
│   ├── package-lists.sh       # packages/Brewfile and packages/apt: read, add, remove
│   ├── package-manager.sh     # one adapter over brew and apt (install, list, ...)
│   ├── links.sh               # folder links stow can't express (skills, mods)
│   ├── component-registry.sh  # __define_component, DOT_COMPONENT_ORDER, --only/--skip
│   ├── component-runner.sh    # __run_component_phase install|update|check
│   ├── components/<name>.sh   # one per component
│   └── *.bats                 # tests, next to the code they cover
├── commands/<command>.sh      # cmd_<command> and cmd_<command>_usage (dashes become _)
└── tests/
    ├── run-tests              # shellcheck + every *.bats file
    ├── headless-ubuntu        # real `dot init --headless` in an Ubuntu 24.04 container
    └── test-helpers.bash
```

Sourcing `dot/bin/dot` defines every function and runs nothing; the tests rely
on that.

## Add a component

1. Create `lib/components/<name>.sh`:

   ```bash
   # Zoxide: what it is and anything surprising about how it is installed.
   __define_component zoxide all optional "zoxide"

   component_zoxide_install() {
       if __command_exists zoxide; then
           __print_success "zoxide is already installed"
           return 0
       fi
       __run_remote_installer https://example.com/install.sh sh -y
   }

   component_zoxide_update() {   # optional; without it update reruns install
       zoxide self-update
   }

   component_zoxide_check() {
       __doctor_check --warn --hint "run: dot init --only zoxide" "zoxide is installed" __command_exists zoxide
   }
   ```

2. Add `zoxide` to `DOT_COMPONENT_ORDER` in `lib/component-registry.sh` where it
   should run (after whatever it needs).
3. Run `dot completions` (component names complete after `--only`), then
   `dot/tests/run-tests`. The registry tests fail if the file is not in the
   order list or a step is missing.

A plain package is not a component: `dot package add <name>` on each platform
(the Brewfile and the apt list are kept in step by hand). A Linux tool apt
lacks or ships too old is a row in `LINUX_RELEASES`
(`lib/components/linux_releases.sh`).

## Helpers worth knowing

| Helper | Use |
|--------|-----|
| `__run_remote_installer URL INTERPRETER [ARGS]` | download an install script in full (retries), then run it; `VAR=1 __run_remote_installer ...` passes env |
| `__download_url URL FILE` (`-` for stdout) | curl with retries and timeouts |
| `__try "description" CMD...` | run a sub-step, warn on failure, return its status (`__try ... \|\| status=1`) |
| `__doctor_check [--warn] [--hint TEXT] LABEL CMD...` | one doctor line |
| `__package_install TYPE NAME...` | brew, cask, apt; also `__package_uninstall`, `__package_is_installed` |
| `__as_root CMD...` | run as root: directly when root (containers), else with sudo |
| `__confirm "Question?" y\|n` | prompt; headless runs and non-tty stdin take the default |
| `__link_tree SRC DST` | one folder link, refusing to replace anything not linked from the repo |

## Pinned versions

Linux installs every tool in `LINUX_RELEASES` at the version its row names.
Bump the version (and check the asset name still matches) to upgrade; `dot
update` installs the new one and removes the old. A row whose version is
`latest` has no pin: `dot update` looks up the newest GitHub release and
installs it, and keeps the installed version when the lookup fails. The tools
released from this account (mws, hush, qrun, understudy) are `latest`; a
third-party tool stays pinned so an upstream release cannot change a machine
unasked. go must stay at or above the
`go` line of `home/.agents/hooks/go.mod`; `dot doctor` and the tests check.
`NODE_VERSION` (`lib/components/node.sh`) pins Node on every platform.

## Tests

```bash
dot/tests/run-tests         # shellcheck + bats
dot/tests/headless-ubuntu   # full headless init + update + doctor in Docker (slow, downloads a lot)
```

CI (`.github/workflows/dot.yml`) runs `run-tests` on macOS and Ubuntu for
changes to `dot/` or `packages/`, and the headless container test on `main`.
