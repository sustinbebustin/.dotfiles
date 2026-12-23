package dangerousrm

import (
	"slices"
	"testing"

	"agent-hooks/internal/hook"
)

const (
	home = "/home/u"
	cwd  = "/home/u/dev/app"
)

// repos are the directories the tests treat as roots of a repository.
var repos = []string{"/home/u/dev/app", "/home/u/dev/other", "/tmp/clone", "/home/u/.cache/build/clone"}

func check(t *testing.T, cmd, dir string) hook.Verdict {
	t.Helper()
	old := isRepoRoot
	t.Cleanup(func() { isRepoRoot = old })
	isRepoRoot = func(d string) bool { return slices.Contains(repos, d) }
	t.Setenv("TMPDIR", "/tmp")

	req := hook.NewRequest("Bash", "", "", cmd)
	req.Cwd, req.Home = dir, home
	return Check(req)
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want hook.Decision
	}{
		// The floor.
		{"root", `rm -rf /`, hook.Deny},
		{"root swept", `rm -rf /*`, hook.Deny},
		{"root with the override", `rm -rf --no-preserve-root /`, hook.Deny},
		{"a top-level directory", `rm -rf /etc`, hook.Deny},
		{"a top-level directory swept", `rm -rf /usr/*`, hook.Deny},
		{"the temp directory itself", `rm -rf /tmp`, hook.Deny},
		{"home by tilde", `rm -rf ~`, hook.Deny},
		{"home by tilde slash", `rm -rf ~/`, hook.Deny},
		{"home by variable", `rm -rf "$HOME"`, hook.Deny},
		{"home swept", `rm -rf ~/*`, hook.Deny},
		{"home dotfiles swept", `rm -rf ~/.*`, hook.Deny},
		{"home by path", `rm -fr /home/u`, hook.Deny},
		{"the parent of home", `rm -rf /home`, hook.Deny},
		{"a directory in home", `rm -rf ~/dev`, hook.Deny},
		{"a dot directory in home", `rm -r ~/.ssh`, hook.Deny},
		{"a directory in home swept", `rm -rf ~/dev/*`, hook.Deny},
		{"home through dot dot", `rm -rf ../..`, hook.Deny},
		{"home after a cd", `cd ~ && rm -rf .`, hook.Deny},
		{"a directory in home after a cd", `cd ~ && rm -rf Documents`, hook.Deny},
		{"long flags", `rm --recursive --force /var`, hook.Deny},
		{"after the option terminator", `rm -rf -- /opt`, hook.Deny},
		{"behind sudo", `sudo rm -rf /var`, hook.Deny},
		{"in a nested shell", `bash -c 'rm -rf ~'`, hook.Deny},
		{"one bad target among good ones", `rm -rf build dist ~/dev`, hook.Deny},
		{"find deleting home", `find ~ -delete`, hook.Deny},
		{"find deleting from home by name", `find ~ -name '*.log' -delete`, hook.Deny},
		{"find deleting a directory in home", `find ~/dev -delete`, hook.Deny},
		{"find removing root through rm", `find / -xdev -exec rm -rf {} +`, hook.Deny},
		{"find deleting every file", `find ~/dev -type f -delete`, hook.Deny},
		{"find deleting below the top", `find ~/dev -mindepth 1 -delete`, hook.Deny},
		{"find after the option terminator", `find -- ~/dev -delete`, hook.Deny},
		{"home's visible dot entries", `rm -rf ~/.[!.]*`, hook.Deny},
		{"home by a character class", `rm -rf ~/[a-z]*`, hook.Deny},
		{"home by a prefix glob", `rm -rf ~/d*`, hook.Deny},
		{"home entries in a brace list", `rm -rf ~/{dev,.ssh}`, hook.Deny},
		{"home guarded against being unset", `rm -rf "${HOME:?}"`, hook.Deny},
		{"home's contents guarded against being unset", `rm -rf "${HOME:?}"/*`, hook.Deny},
		{"an abbreviated long flag", `rm --recurs --force ~`, hook.Deny},
		{"find with no starting point", `cd ~ && find -delete`, hook.Deny},
		{"find after an optimisation level", `find -O3 ~ -delete`, hook.Deny},
		{"find after a debug option", `find -D tree ~/dev -delete`, hook.Deny},
		{"every directory in home", `rm -rf ~/*/`, hook.Deny},
		{"the contents of every directory in home", `rm -rf ~/*/*`, hook.Deny},
		{"home swept at every depth", `rm -rf ~/**/*`, hook.Deny},
		{"a named directory in every directory of home", `rm -rf ~/*/node_modules`, hook.Deny},
		{"find confirming each delete", `find ~ -ok rm -rf {} \;`, hook.Deny},
		{"find removing through sudo rm", `find ~ -exec sudo rm -rf {} +`, hook.Deny},
		{"find with a test that is always true", `find ~/dev -true -delete`, hook.Deny},
		{"find with a grouped type test", `find ~/dev \( -type f -o -type d \) -delete`, hook.Deny},
		{"find by a name that matches everything", `find ~/dev -name '*' -delete`, hook.Deny},

		// A repository's history asks.
		{"the repository the session is in", `rm -rf .`, hook.Ask},
		{"the repository by path", `rm -rf /home/u/dev/app`, hook.Ask},
		{"another repository", `rm -rf ../other`, hook.Ask},
		{"a .git directory", `rm -rf .git`, hook.Ask},
		{"a nested .git directory", `rm -rf vendor/lib/.git`, hook.Ask},
		{"find deleting the repository", `find . -delete`, hook.Ask},
		{"a .git directory swept", `rm -rf .git/*`, hook.Ask},
		{"a .git directory swept from inside", `cd .git && rm -rf *`, hook.Ask},
		{"the repository's dot entries swept", `rm -rf .* *`, hook.Ask},
		{"a glob that takes .git", `rm -rf .git*`, hook.Ask},
		{"a looser glob that takes .git", `rm -rf .g*`, hook.Ask},
		{"the history of every directory here", `rm -rf */.git`, hook.Ask},
		{"the history of every project", `rm -rf ~/dev/*/.git`, hook.Ask},

		// Everything else is the harness's call.
		{"build output", `rm -rf build dist node_modules`, hook.Allow},
		{"a subdirectory by path", `rm -rf /home/u/dev/app/frontend/.next`, hook.Allow},
		{"a directory two levels into home", `rm -rf ~/dev/scratch`, hook.Allow},
		{"a cache subdirectory", `rm -rf ~/.cache/pnpm`, hook.Allow},
		{"the repository's contents swept", `rm -rf ./*`, hook.Allow},
		{"some entries of a directory in home", `rm -rf ~/dev/old-*`, hook.Allow},
		{"a named directory in every project", `rm -rf ~/dev/*/node_modules`, hook.Allow},
		{"build output with a trailing slash", `rm -rf build/ dist/`, hook.Allow},
		{"a glob that leaves .git", `rm -rf .next* .turbo*`, hook.Allow},
		{"a swept clone's history in the temp directory", `rm -rf /tmp/clone/.git/*`, hook.Allow},
		{"a scratch directory", `rm -rf /tmp/claude-1000/s/1/scratchpad/work`, hook.Allow},
		{"a clone in the temp directory", `rm -rf /tmp/clone`, hook.Allow},
		{"a clone's history in the temp directory", `rm -rf /tmp/clone/.git`, hook.Allow},
		{"a clone in the cache", `rm -rf ~/.cache/build/clone`, hook.Allow},
		{"chained deletes", `rm -rf build && rm -rf dist; rm -rf coverage`, hook.Allow},
		{"a target in a variable the command set", `D=/home/u/dev/app/out; rm -rf "$D"`, hook.Allow},
		{"not recursive", `rm -f ~/notes.txt /etc/hosts.bak`, hook.Allow},
		{"find by name in a repository", `find . -name '*.pyc' -delete`, hook.Allow},
		{"find by name in a directory in home", `find ~/dev -name node_modules -prune -exec rm -rf {} +`, hook.Allow},
		{"find without a delete", `find / -name '*.conf'`, hook.Allow},

		// Unreadable targets are left alone.
		{"a variable the command does not set", `rm -rf "$TARGET"`, hook.Allow},
		{"a substitution", `rm -rf "$(mktemp -d)"`, hook.Allow},
		{"a glob in the middle", `rm -rf /home/*/dev`, hook.Allow},
		{"the words echoed", `echo rm -rf /`, hook.Allow},
		{"the words in a search", `rg -n "rm -rf ~" docs`, hook.Allow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := check(t, tc.cmd, cwd); got.Decision != tc.want {
				t.Errorf("%s\n  = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.want)
			}
		})
	}
}

// TestUnknownDirectory pins that a relative target is left alone when the
// command's directory cannot be read, and an absolute one is still judged.
func TestUnknownDirectory(t *testing.T) {
	if got := check(t, `cd "$D" && rm -rf dev`, home); got.Decision != hook.Allow {
		t.Errorf("relative target after an unreadable cd = %s, want allow", got.Decision)
	}
	if got := check(t, `cd "$D" && rm -rf /etc`, home); got.Decision != hook.Deny {
		t.Errorf("absolute target after an unreadable cd = %s, want deny", got.Decision)
	}
	if got := check(t, `rm -rf dev`, ""); got.Decision != hook.Allow {
		t.Errorf("relative target with no cwd = %s, want allow", got.Decision)
	}
}
