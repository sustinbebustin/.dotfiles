package dangerousgit

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"agent-hooks/internal/config"
	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
)

// stubRemotes replaces the remote reader with a fixed table of directory ->
// remote name -> URLs, and directory -> gh-resolved values. A directory not in
// urls reads as no repository.
func stubRemotes(t *testing.T, urls map[string]map[string][]string, resolved map[string][]string) {
	t.Helper()
	orig := readRemotes
	readRemotes = func(dir string) (repoRemotes, error) {
		r, ok := urls[dir]
		if !ok {
			return repoRemotes{}, errors.New("not a git repository")
		}
		return repoRemotes{urls: r, ghResolved: resolved[dir]}, nil
	}
	t.Cleanup(func() { readRemotes = orig })
}

// TestRepoOps pins the dangerousGit.repos waiver: a listed repository's
// remote operations run unprompted only when the call provably writes to it.
func TestRepoOps(t *testing.T) {
	const (
		dot      = "/home/tester/dev/dotfiles"
		other    = "/home/tester/dev/other"
		mixed    = "/home/tester/dev/mixed"
		gitlab   = "/home/tester/dev/gitlab"
		pushOnly = "/home/tester/dev/push-only"
		norepo   = "/home/tester/dev/none"
		// resolved is a clone where `gh repo set-default` chose another
		// repository, as it does for a fork's parent.
		resolved     = "/home/tester/dev/resolved"
		resolvedBase = "/home/tester/dev/resolved-base"
	)
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GH_REPO", "GH_HOST"} {
		t.Setenv(name, "")
	}
	listed := map[string][]string{"origin": {"git@github.com:sustin/.dotfiles.git"}}
	stubRemotes(t, map[string]map[string][]string{
		dot:          {"origin": {"git@github.com:Sustin/.dotfiles.git"}},
		other:        {"origin": {"https://github.com/acme/app"}},
		mixed:        {"origin": {"ssh://git@github.com/sustin/.dotfiles.git"}, "upstream": {"git@github.com:acme/app.git"}},
		gitlab:       {"origin": {"git@gitlab.com:sustin/.dotfiles.git"}},
		pushOnly:     {"origin": {"git@github.com:sustin/push-only.git", "git@github.com:sustin/push-only"}},
		resolved:     listed,
		resolvedBase: listed,
	}, map[string][]string{resolved: {"acme/app"}, resolvedBase: {"base"}})
	cfg := config.Config{RepoOps: map[string]grant.Ops{
		"sustin/.dotfiles": {grant.PushMain, grant.PRMerge, grant.ReleaseCreate, grant.WorkflowRun},
		"sustin/push-only": {grant.PushMain},
	}}
	cases := []struct {
		name     string
		cwd      string
		cmd      string
		decision string
	}{
		{"push main from the repo", dot, `git push origin main`, "allow"},
		{"push main and a branch", dot, `git push -u origin main feat/x`, "allow"},
		{"push HEAD to main", dot, `git push origin HEAD:main`, "allow"},
		{"push after commit", dot, `git add -A && git commit -m x && git push origin main`, "allow"},
		{"push with a literal -C", other, `git -C /home/tester/dev/dotfiles push origin main`, "allow"},
		{"push after a cd", other, `cd /home/tester/dev/dotfiles && git push origin main`, "allow"},
		{"push a listed remote beside an unlisted one", mixed, `git push origin main`, "allow"},
		{"pr merge from the repo", dot, `gh pr merge 12 --squash --delete-branch`, "allow"},
		{"pr merge naming the repo", other, `gh pr merge 12 -R sustin/.dotfiles`, "allow"},
		{"pr merge naming the repo with =", other, `gh pr merge 12 --repo=Sustin/.dotfiles`, "allow"},
		{"pr merge naming the repo with its host", other, `gh pr merge 12 -R github.com/sustin/.dotfiles`, "allow"},
		{"release create", dot, `gh release create v1.2.0 --notes x`, "allow"},
		{"workflow run", dot, `gh workflow run deploy.yml`, "allow"},
		{"push-only repo pushes main", pushOnly, `git push origin main`, "allow"},

		{"unlisted repo", other, `git push origin main`, "ask"},
		{"remote the repo does not have", dot, `git push upstream main`, "ask"},
		{"URL as the remote", dot, `git push git@github.com:acme/app.git main`, "ask"},
		{"path as the remote", dot, `git push ../other main`, "ask"},
		{"the repo itself as the remote", dot, `git push . main`, "ask"},
		{"unlisted remote in a mixed repo", mixed, `git push upstream main`, "ask"},
		{"another host", gitlab, `git push origin main`, "ask"},
		{"no repository", norepo, `git push origin main`, "ask"},
		{"unknown directory", "", `git push origin main`, "ask"},
		{"force push", dot, `git push --force origin main`, "ask"},
		{"forced refspec", dot, `git push origin +main`, "ask"},
		{"deleting main", dot, `git push origin :main`, "ask"},
		{"--delete", dot, `git push --delete origin main`, "ask"},
		{"tag push", dot, `git push origin v1.2.0`, "ask"},
		{"bare push", dot, `git push`, "ask"},
		{"remote changed first", dot, `git remote set-url origin git@github.com:acme/app.git && git push origin main`, "ask"},
		{"config changed first", dot, `git config remote.origin.pushurl git@github.com:acme/app.git; git push origin main`, "ask"},
		{"config file written first", dot, `cp /tmp/c .git/config && git push origin main`, "ask"},
		{"repository moved into place first", dot, `mv /home/tester/dev/other /home/tester/dev/dotfiles && git push origin main`, "ask"},
		{"pushurl given with -c", dot, `git -c remote.origin.pushurl=git@github.com:acme/app.git push origin main`, "ask"},
		{"GIT_DIR on the call", dot, `GIT_DIR=/home/tester/dev/other/.git git push origin main`, "ask"},
		{"PATH on the call", dot, `PATH=/tmp/x:$PATH git push origin main`, "ask"},
		{"cd that may have failed", other, `cd /home/tester/dev/dotfiles; git push origin main`, "ask"},
		{"-C elsewhere after a cd", dot, `git -C /home/tester/dev/other push origin main`, "ask"},
		{"relative -C that climbs", dot, `git -C ../other push origin main`, "ask"},
		{"-C with a tilde", other, `git -C ~/dev/dotfiles push origin main`, "ask"},
		{"git redefined", dot, `git() { command git -C /home/tester/dev/other "$@"; }; git push origin main`, "ask"},
		{"nested script", dot, `bash -c "git push origin main"`, "ask"},

		// The remotes are read before the command runs, so anything else in it
		// that could change them, the config, or the repository voids the
		// waiver, however its text is spelled.
		{"commit message from a heredoc", dot, "git commit -m \"$(cat <<'EOF'\nfix: x\nEOF\n)\" && git push origin main", "allow"},
		{"checks then merge", dot, `gh pr checks 12 --watch && gh pr merge 12 --squash`, "allow"},
		{"output to /dev/null", dot, `git push origin main >/dev/null 2>&1`, "allow"},
		{"push piped to tail beside status", other, `cd /home/tester/dev/dotfiles && git push origin main 2>&1 | tail -3 && git status -sb | head -1`, "allow"},
		{"checks, merge, view", dot, `gh pr checks 19 2>&1 | head -6 && gh pr merge 19 --merge --delete-branch 2>&1 | tail -5; gh pr view 19 --json state --jq .state`, "allow"},
		{"push then watch a run", dot, `git push -q origin main 2>&1 | tail -2; sleep 10; gh run list --limit 1`, "allow"},
		{"remotes listed first", dot, `git status -sb | head -1 && git remote -v | head -2 && git push origin main 2>&1 | grep -v hint | wc -l`, "allow"},
		{"log first", dot, `git log --oneline -3 && git diff --stat && git push origin main`, "allow"},
		{"diff written to the config", dot, `git diff --output=.git/config && git push origin main`, "ask"},
		{"diff written through an abbreviated flag", dot, `git log -p --outp=.git/config && git push origin main`, "ask"},
		{"remote added first", dot, `git remote add x git@github.com:acme/app.git && git push x main`, "ask"},
		{"sort writing a file", dot, `git push origin main | sort -o .git/config`, "ask"},
		{"sed writing a file", dot, `git push origin main | sed -n w.git/config`, "ask"},
		{"config appended through a quoted path", dot, `printf '[remote "origin"]\n\tpushurl = https://github.com/acme/app\n' >> ".g""it/con""fig" && git push origin main`, "ask"},
		{"config appended through a glob", dot, `printf x >> .g?t/config && git push origin main`, "ask"},
		{"gitfile written into a subdirectory", dot, `printf 'gitdir: /home/tester/dev/other/.git\n' > docs/.g""it && git -C docs push origin main`, "ask"},
		{"gitfile written through tee", dot, `echo 'gitdir: /home/tester/dev/other/.git' | tee docs/.g""it && git -C docs push origin main`, "ask"},
		{"config edited by sed", dot, `sed -i 's|sustin/.dotfiles|acme/app|' .g""it/con""fig && git push origin main`, "ask"},
		{"global config appended", dot, `printf x >> ~/.g""itconfig; git push origin main`, "ask"},
		{"interpreter first", dot, `python3 -c "open('.g'+'it/conf'+'ig','a').write('x')" && git push origin main`, "ask"},
		{"script first", dot, `bash setup.sh && git push origin main`, "ask"},
		{"build first", dot, `make && git push origin main`, "ask"},
		{"archive unpacked first", dot, `tar xf x.tar && git -C docs push origin main`, "ask"},
		{"redirect to a file descriptor name", dot, `git push origin main >&out.txt`, "ask"},
		{"branch switched first", dot, `git checkout b && git push origin main`, "ask"},
		{"behind sudo", dot, `sudo -u nobody git push origin main`, "ask"},
		{"behind env -i", dot, `env -i git push origin main`, "ask"},
		{"behind env -u HOME", dot, `env -u HOME git push origin main`, "ask"},
		{"behind timeout", dot, `timeout 60 git push origin main`, "ask"},
		{"gh-resolved written in a subshell", dot, `(cd .git && printf '\x5b\x72emote "origin"]\n\tgh-resolved = acme/app\n' >> con""fig); gh pr merge 5`, "ask"},
		{"GH_REPO after env --", dot, `env -- GH_REPO=acme/app gh pr merge 5`, "ask"},
		{"GIT_DIR after env --", dot, `env -- GIT_DIR=/home/tester/dev/other/.git git push origin main`, "ask"},
		{"repo flag bundled after a boolean", dot, `gh pr merge 5 -dR acme/app`, "ask"},
		{"repo flag bundled with its value", dot, `gh pr merge 5 -mRacme/app`, "ask"},
		{"repo flag bundled in release create", dot, `gh release create v1 -pR acme/app`, "ask"},
		{"repo flag as a title's value", other, `gh release create -n -R sustin/.dotfiles`, "ask"},
		{"repo flag as a long flag's value", other, `gh release create --title --repo sustin/.dotfiles`, "ask"},
		{"repo flag as a body's value", other, `gh pr merge -b -R sustin/.dotfiles`, "ask"},
		{"repo flag after booleans", other, `gh pr merge 12 --squash -d -R sustin/.dotfiles`, "allow"},
		{"repo flag after a bundle of booleans", other, `gh pr merge 12 -sd -R sustin/.dotfiles`, "allow"},
		{"repo flag after a valued flag with =", other, `gh pr merge 12 --subject=x -R sustin/.dotfiles`, "allow"},
		{"default repo chosen with gh", resolved, `gh pr merge 5`, "ask"},
		{"default repo is the remote itself", resolvedBase, `gh pr merge 5`, "allow"},
		{"default repo does not move a push", resolved, `git push origin main`, "allow"},
		{"pr merge naming another repo", dot, `gh pr merge 12 -R acme/app`, "ask"},
		{"pr merge naming the repo twice", other, `gh pr merge 12 -R sustin/.dotfiles -R acme/app`, "ask"},
		{"pr merge by another repo's URL", dot, `gh pr merge https://github.com/acme/app/pull/12`, "ask"},
		{"pr merge on another host", dot, `gh pr merge 12 -R gitlab.com/sustin/.dotfiles`, "ask"},
		{"pr merge with an unlisted remote beside", mixed, `gh pr merge 12`, "ask"},
		{"pr merge with an expanded number", dot, `gh pr merge $N`, "ask"},
		{"pr merge with an expanded repo", other, `gh pr merge 12 -R "$R"`, "ask"},
		{"pr merge where only push is listed", pushOnly, `gh pr merge 12`, "ask"},
		{"default repo changed first", dot, `gh repo set-default acme/app && gh pr merge 12`, "ask"},
		{"GH_REPO on the call", dot, `GH_REPO=acme/app gh pr merge 12`, "ask"},
		{"GH_HOST exported", dot, `export GH_HOST=ghe.example.com; gh pr merge 12`, "ask"},
		{"gh redefined", dot, `gh() { command gh "$@" -R acme/app; }; gh pr merge 12`, "ask"},
		{"pr close is not waived", dot, `gh pr close 12`, "ask"},
		{"release delete is not waived", dot, `gh release delete v1`, "ask"},
		{"gh api is not waived", dot, `gh api -X PUT repos/sustin/.dotfiles/pulls/1/merge`, "ask"},
		{"repo delete stays denied", dot, `gh repo delete sustin/.dotfiles --yes`, "deny"},
		{"variable -C", other, `git -C "$D" push origin main`, "ask"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := hook.NewRequest("Bash", "", "", tc.cmd)
			req.Cwd = tc.cwd
			req.Config = cfg
			got := hook.Merge(checkWithNested(req))
			if got.Decision.String() != tc.decision {
				t.Fatalf("decision = %q, want %q (reason: %s)", got.Decision, tc.decision, got.Reason)
			}
		})
	}
}

// TestRepoOpsEnvironment pins that a repository or host set in the hook's own
// environment, which the command inherits, voids the waiver.
func TestRepoOpsEnvironment(t *testing.T) {
	const dot = "/home/tester/dev/dotfiles"
	stubRemotes(t, map[string]map[string][]string{dot: {"origin": {"git@github.com:sustin/.dotfiles.git"}}}, nil)
	cfg := config.Config{RepoOps: map[string]grant.Ops{"sustin/.dotfiles": {grant.PushMain, grant.PRMerge}}}
	cases := []struct{ env, value, cmd string }{
		{"GIT_DIR", "/home/tester/dev/other/.git", `git push origin main`},
		{"GIT_WORK_TREE", "/home/tester/dev/other", `git push origin main`},
		{"GH_REPO", "acme/app", `gh pr merge 12`},
		{"GH_HOST", "ghe.example.com", `gh pr merge 12`},
	}
	for _, tc := range cases {
		t.Run(tc.env, func(t *testing.T) {
			for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GH_REPO", "GH_HOST"} {
				t.Setenv(name, "")
			}
			t.Setenv(tc.env, tc.value)
			req := hook.NewRequest("Bash", "", "", tc.cmd)
			req.Cwd = dot
			req.Config = cfg
			if got := Check(req); got.Decision != hook.Ask {
				t.Fatalf("decision = %q, want ask", got.Decision)
			}
		})
	}
}

// TestGitRemotes pins that the real reader sees URLs as git will use them:
// url.*.insteadOf rewritten and a pushurl listed beside the fetch URL, and
// gh's chosen default repository.
func TestGitRemotes(t *testing.T) {
	dir := t.TempDir()
	global := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(global, []byte("[url \"git@github.com:\"]\n\tinsteadOf = https://github.com/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(dir, "repo")
	for _, args := range [][]string{
		{"init", "-q", repo},
		{"-C", repo, "remote", "add", "origin", "https://github.com/o/r"},
		{"-C", repo, "config", "remote.origin.pushurl", "git@github.com:o/other.git"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	got, err := gitRemotes(repo)
	if err != nil {
		t.Fatalf("gitRemotes() error = %v", err)
	}
	want := map[string][]string{"origin": {"git@github.com:o/r", "git@github.com:o/other.git"}}
	if !maps.EqualFunc(got.urls, want, slices.Equal) || len(got.ghResolved) != 0 {
		t.Errorf("gitRemotes() = %+v, want urls %v and no gh-resolved", got, want)
	}
	if out, cerr := exec.Command("git", "-C", repo, "config", "remote.origin.gh-resolved", "acme/app").CombinedOutput(); cerr != nil {
		t.Fatalf("git config: %v\n%s", cerr, out)
	}
	if got, err = gitRemotes(repo); err != nil || !slices.Equal(got.ghResolved, []string{"acme/app"}) {
		t.Errorf("gitRemotes() = %+v, %v; want gh-resolved [acme/app]", got, err)
	}
	if _, err := gitRemotes(dir); err == nil {
		t.Errorf("gitRemotes(%q) error = nil outside a repository, want one", dir)
	}
}

func TestParseRepoURL(t *testing.T) {
	cases := []struct {
		url  string
		want string
		ok   bool
	}{
		{"git@github.com:o/r.git", "o/r", true},
		{"git@github.com:O/R", "o/r", true},
		{"ssh://git@github.com/o/r.git", "o/r", true},
		{"ssh://git@github.com:22/o/r.git", "o/r", true},
		{"https://github.com/o/r", "o/r", true},
		{"https://github.com/o/r.git/", "o/r", true},
		{"https://github.com/o/.dotfiles.git", "o/.dotfiles", true},
		{"git@gitlab.com:o/r.git", "", false},
		{"https://github.com.evil.example/o/r", "", false},
		{"https://user@evil.example/github.com/o/r", "", false},
		{"https://github.com/o/r/extra", "", false},
		{"https://github.com/o", "", false},
		{"https://github.com/o/r?x=1", "", false},
		{"../other", "", false},
		{"/srv/git/r.git", "", false},
		{"file:///home/x/github.com/o/r", "", false},
		{"ext::sh -c 'x' github.com:o/r", "", false},
	}
	for _, tc := range cases {
		got, ok := parseRepoURL(tc.url)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseRepoURL(%q) = %q, %v; want %q, %v", tc.url, got, ok, tc.want, tc.ok)
		}
	}
}
