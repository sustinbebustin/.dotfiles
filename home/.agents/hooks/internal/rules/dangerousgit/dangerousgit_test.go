package dangerousgit

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
)

// repo is the fake checkout the tests run in.
type repo struct {
	// branch is what is checked out; "" is a detached HEAD or no repository.
	branch string
	// remotes maps a remote's name to its URLs; nil means they cannot be read.
	remotes map[string][]string
	// branches are the other branches that exist, local or remote-tracking,
	// which `git checkout <name>` switches to. Any other name is a path.
	branches []string
	// missing are directories that do not exist yet.
	missing []string
	// pushRemotes are the values of remote.pushDefault and
	// branch.<name>.pushRemote.
	pushRemotes []string
}

// fake replaces the places the rule reads a real repository from, and clears
// the variables that would move git or gh elsewhere.
func fake(t *testing.T, r *repo) {
	t.Helper()
	oldBranch, oldRemotes, oldExists, oldRef, oldTarget := currentBranch, readRemotes, dirExists, branchExists, pushTarget
	t.Cleanup(func() {
		currentBranch, readRemotes, dirExists, branchExists, pushTarget = oldBranch, oldRemotes, oldExists, oldRef, oldTarget
	})
	currentBranch = func(string) (string, bool) { return r.branch, r.branch != "" }
	// The branch named tracks-main pushes to main; the rest push to their own name.
	pushTarget = func(_, branch string) (string, bool) { return "main", branch == "tracks-main" }
	readRemotes = func(string) (repoRemotes, error) {
		if r.remotes == nil {
			return repoRemotes{}, errors.New("not a repository")
		}
		return repoRemotes{urls: r.remotes, pushRemotes: r.pushRemotes}, nil
	}
	dirExists = func(dir string) bool { return !slices.Contains(r.missing, dir) }
	branchExists = func(_, name string) bool { return slices.Contains(r.branches, name) }
	for _, name := range os.Environ() {
		if k, _, _ := strings.Cut(name, "="); strings.HasPrefix(k, "GIT_") || strings.HasPrefix(k, "GH_") {
			t.Setenv(k, "") // registers the restore of the original value
			if err := os.Unsetenv(k); err != nil {
				t.Fatalf("unsetting %s: %v", k, err)
			}
		}
	}
}

func bash(cmd string) *hook.Request {
	req := hook.NewRequest("Bash", "", "", cmd)
	req.Cwd, req.Home = "/repo", "/home/u"
	return req
}

func TestPush(t *testing.T) {
	cases := []struct {
		name   string
		cmd    string
		branch string
		want   hook.Decision
	}{
		// A feature branch is the everyday push.
		{"named feature branch", `git push origin feat/x`, "feat/x", hook.Allow},
		{"upstream to a feature branch", `git push -u origin feat/x`, "main", hook.Allow},
		{"bare push on a feature branch", `git push`, "feat/x", hook.Allow},
		{"HEAD on a feature branch", `git push -u origin HEAD`, "feat/x", hook.Allow},
		{"bare push behind a pipe", `git push 2>&1 | tail -3`, "feat/x", hook.Allow},
		{"bare push after add and commit", `git add -A && git commit -m wip && git push`, "feat/x", hook.Allow},
		{"a branch named for a version of an api", `git push origin feat/v2-api`, "feat/v2-api", hook.Allow},
		{"dry run of nothing risky", `git push --dry-run origin feat/x`, "feat/x", hook.Allow},
		{"push outside any repository fails by itself", `git push`, "", hook.Allow},

		// Protected branches.
		{"main by name", `git push origin main`, "feat/x", hook.Ask},
		{"master by name", `git push origin master`, "feat/x", hook.Ask},
		{"main as the destination", `git push origin feat/x:main`, "feat/x", hook.Ask},
		{"main as a full ref", `git push origin HEAD:refs/heads/main`, "feat/x", hook.Ask},
		{"bare push on main", `git push`, "main", hook.Ask},
		{"remote only on main", `git push origin`, "main", hook.Ask},
		{"HEAD on main", `git push origin HEAD`, "main", hook.Ask},
		{"bare push on main behind a pipe", `git push 2>&1 | tail -3`, "main", hook.Ask},
		{"bare push on main in a subshell", `(cd /repo && git push)`, "main", hook.Ask},
		{"bare push on main with -C", `git -C /repo push`, "main", hook.Ask},

		// The branch a bare push writes after an earlier switch in the command.
		{"switch to main then push", `git switch main && git pull && git push`, "feat/x", hook.Ask},
		{"checkout main then push", `git checkout main && git merge feat/x && git push`, "feat/x", hook.Ask},
		{"new branch off main then push", `git checkout -b feat/y && git push -u origin HEAD`, "main", hook.Allow},
		{"switch -c off main then push", `git switch -c feat/y main && git push`, "main", hook.Allow},
		{"switch to a branch then push", `git switch feat/y && git push`, "main", hook.Allow},
		{"checkout of a branch then push", `git checkout feat/y && git push`, "main", hook.Allow},
		{"checkout of a file leaves main checked out", `git checkout README.md && git push`, "main", hook.Ask},
		{"checkout of paths leaves main checked out", `git checkout -- src && git push`, "main", hook.Ask},
		{"switch to an unreadable branch then push", `git switch "$B" && git push`, "feat/x", hook.Ask},
		{"switch back then push", `git switch - && git push`, "feat/x", hook.Ask},
		{"restore from a commit leaves main checked out", `git checkout origin/main -- package-lock.json && git push`, "main", hook.Ask},
		{"restore of a path from HEAD leaves main checked out", `git checkout HEAD README.md && git push`, "main", hook.Ask},
		{"restore of a deleted file leaves main checked out", `git checkout GONE.md && git push`, "main", hook.Ask},
		{"a switch in another directory", `git -C ../other checkout feat/y && git push`, "main", hook.Ask},
		{"a switch in a subshell elsewhere", `(cd ../other && git checkout -b feat/z) && git push`, "main", hook.Ask},
		{"tracking checkout of main", `git checkout --track origin/main && git push`, "feat/x", hook.Ask},
		{"short tracking checkout of main", `git checkout -t origin/main && git push`, "feat/x", hook.Ask},
		{"new branch named main, attached", `git checkout -Bmain origin/main && git push`, "feat/x", hook.Ask},
		{"switch creating main, attached", `git switch --create=main && git push`, "feat/x", hook.Ask},
		{"switch creating main, short attached", `git switch -cmain && git push`, "feat/x", hook.Ask},
		{"branch renamed to main", `git branch -M main && git push -u origin HEAD`, "feat/x", hook.Ask},
		{"new branch, attached", `git checkout -bfeat/z && git push`, "main", hook.Allow},

		// A repository that is not there yet has no branch to read.
		{"clone then push inside it", `git clone https://github.com/acme/app new && cd new && git commit -am x && git push`, "", hook.Ask},
		{"clone then push with -C", `git clone https://github.com/acme/app new && git -C new push`, "", hook.Ask},
		{"init then push", `git init && git add . && git commit -m x && git push -u origin HEAD`, "", hook.Ask},
		{"another git dir", `git --git-dir=../onmain/.git push`, "feat/x", hook.Ask},
		{"another git dir by variable", `GIT_DIR=../onmain/.git git push`, "feat/x", hook.Ask},
		{"another directory through env", `env -C ../onmain git push`, "feat/x", hook.Ask},
		{"one-off config does not hide the branch", `git -c user.name=x push`, "feat/x", hook.Allow},

		// Refspec and option spellings.
		{"main under heads/", `git push origin heads/main`, "feat/x", hook.Ask},
		{"main under heads/ as the destination", `git push origin HEAD:heads/main`, "feat/x", hook.Ask},
		{"every branch by pattern", `git push origin 'refs/heads/*'`, "feat/x", hook.Ask},
		{"every ref by pattern", `git push origin 'refs/*:refs/*'`, "feat/x", hook.Ask},
		{"a tag under tags/", `git push origin tags/foo`, "feat/x", hook.Ask},
		{"abbreviated force with lease", `git push --force-w origin feat/x`, "feat/x", hook.Ask},
		{"abbreviated delete", `git push --del origin feat/x`, "feat/x", hook.Ask},
		{"abbreviated mirror", `git push --mir`, "feat/x", hook.Ask},
		{"abbreviated all", `git push --al origin`, "feat/x", hook.Ask},
		{"abbreviated tags", `git push --tag`, "feat/x", hook.Ask},
		{"force with an unreadable lease", `git push --force-with-lease="$B:$S" origin feat/x`, "feat/x", hook.Ask},
		{"an option that takes the next word", `git push --recurse-submodules check origin`, "main", hook.Ask},
		{"an unreadable source onto main", `git push origin "$SHA":main`, "feat/x", hook.Ask},
		{"an unreadable source onto main, quoted whole", `git push origin "$SHA:main"`, "feat/x", hook.Ask},
		{"a substitution onto main, quoted whole", `git push origin "$(git rev-parse HEAD):refs/heads/main"`, "feat/x", hook.Ask},
		{"a tag whose name cannot be read", `git push origin "refs/tags/$V"`, "feat/x", hook.Ask},
		{"a tag made by the command", `git tag cli-v1.2.3 && git push origin cli-v1.2.3`, "feat/x", hook.Ask},
		{"an annotated tag made by the command", `git tag -a release-2026-12-23 -m cut && git push origin release-2026-12-23`, "feat/x", hook.Ask},
		{"a branch after listing tags", `git tag -l && git push origin feat/x`, "feat/x", hook.Allow},
		{"checkout of main with a trailing terminator", `git checkout main -- && git push`, "feat/x", hook.Ask},
		{"a bare push whose upstream is main", `git push`, "tracks-main", hook.Ask},
		{"an unreadable source onto a feature branch", `git push origin "$SHA":feat/x`, "feat/x", hook.Allow},
		{"a push option that spells force", `git push -oforce origin feat/x`, "feat/x", hook.Allow},
		{"a dry run to main", `git push -n origin main`, "feat/x", hook.Allow},
		{"help", `git push --help`, "main", hook.Allow},
		{"a long dry run to main", `git push --dry-run --force origin main`, "feat/x", hook.Allow},
		{"a branch under a version-like folder", `git push origin release/1.2`, "feat/x", hook.Allow},
		{"a branch whose last part is a version", `git push origin feat/v2`, "feat/x", hook.Allow},
		{"an option git itself has before the subcommand", `git --attr-source HEAD push origin main`, "feat/x", hook.Ask},

		// The directory decides the branch; unknown, the push asks.
		{"bare push after an unreadable cd", `cd "$D" && git push`, "feat/x", hook.Ask},
		{"named branch after an unreadable cd", `cd "$D" && git push origin feat/x`, "feat/x", hook.Allow},

		// Forced, deleting and broad pushes ask whatever the branch.
		{"force", `git push --force origin feat/x`, "feat/x", hook.Ask},
		{"force with lease", `git push --force-with-lease origin feat/x`, "feat/x", hook.Ask},
		{"force with lease and a value", `git push --force-with-lease=feat/x:abc origin feat/x`, "feat/x", hook.Ask},
		{"short force", `git push -f origin feat/x`, "feat/x", hook.Ask},
		{"short force in a cluster", `git push -uf origin feat/x`, "feat/x", hook.Ask},
		{"forced refspec", `git push origin +feat/x`, "feat/x", hook.Ask},
		{"delete flag", `git push origin --delete feat/x`, "feat/x", hook.Ask},
		{"short delete", `git push -d origin feat/x`, "feat/x", hook.Ask},
		{"delete refspec", `git push origin :feat/x`, "feat/x", hook.Ask},
		{"mirror", `git push --mirror`, "feat/x", hook.Ask},
		{"all branches", `git push --all origin`, "feat/x", hook.Ask},
		{"tags", `git push --tags`, "feat/x", hook.Ask},
		{"follow-tags is not tags", `git push --follow-tags origin feat/x`, "feat/x", hook.Allow},
		{"a tag by keyword", `git push origin tag v1.2.3`, "feat/x", hook.Ask},
		{"a tag by name", `git push origin v1.2.3`, "feat/x", hook.Ask},
		{"a tag by ref", `git push origin refs/tags/nightly`, "feat/x", hook.Ask},
		{"subtree push", `git subtree push --prefix dist origin gh-pages`, "feat/x", hook.Ask},

		// However the call is launched.
		{"behind env", `env GIT_TRACE=1 git push origin main`, "feat/x", hook.Ask},
		{"behind a prefix assignment", `GIT_SSH_COMMAND='ssh -v' git push origin main`, "feat/x", hook.Ask},
		{"behind timeout", `timeout 60 git push origin main`, "feat/x", hook.Ask},
		{"by path", `/usr/bin/git push origin main`, "feat/x", hook.Ask},
		{"in a nested shell", `bash -c 'git push origin main'`, "feat/x", hook.Ask},
		{"in a nested shell with flags", `bash -lc "cd /repo && git push origin main"`, "feat/x", hook.Ask},
		{"through eval", `eval "git push origin main"`, "feat/x", hook.Ask},
		{"behind sudo with clustered options", `sudo -Eu root git push origin main`, "feat/x", hook.Ask},
		{"behind env and an option terminator", `env -- X=1 git push origin main`, "feat/x", hook.Ask},
		{"in a shell with valued options", `bash -euo pipefail -c 'git push --force origin feat/x'`, "feat/x", hook.Ask},
		{"in a heredoc fed to a shell", "bash <<'EOF'\ngit push --force origin feat/x\nEOF", "feat/x", hook.Ask},
		{"in a rebase exec", `git rebase -qx 'git push --force origin main' main`, "feat/x", hook.Ask},
		{"after options before the subcommand", `git -c push.default=current --no-pager push origin main`, "feat/x", hook.Ask},
		{"branch in a variable set by the command", `B=main; git push origin "$B"`, "feat/x", hook.Ask},
		{"in a zsh-only command", `for f in ${(@f)"$(git diff --name-only)"}; do echo $f; done; git push origin main`, "feat/x", hook.Ask},
		{"in a command no parser accepts", `echo ${^A}; git push origin main`, "feat/x", hook.Ask},

		// Not this rule's business: unreadable, local, or not a push at all.
		{"an unreadable refspec", `git push origin "$BRANCH"`, "feat/x", hook.Allow},
		{"an unreadable subcommand", `git "$SUB" origin main`, "feat/x", hook.Allow},
		{"the words in a message", `git commit -m "git push origin main"`, "feat/x", hook.Allow},
		{"the words echoed", `echo git push origin main`, "feat/x", hook.Allow},
		{"the words in a search", `rg -n "git push --force" docs`, "feat/x", hook.Allow},
		{"a heredoc body", "cat <<'EOF'\ngit push origin main\nEOF", "feat/x", hook.Allow},
		{"local history rewrite", `git rebase -i main && git reset --hard HEAD~1 && git branch -D old`, "feat/x", hook.Allow},
		{"read-only git through xargs", `git diff --name-only main | xargs git diff --stat`, "feat/x", hook.Allow},
		{"fetch and pull", `git fetch origin main && git pull --rebase origin main`, "feat/x", hook.Allow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake(t, &repo{
				branch:   tc.branch,
				remotes:  map[string][]string{"origin": {"git@github.com:acme/app.git"}},
				branches: []string{"feat/y"},
				missing:  []string{"/repo/new", "/elsewhere"},
			})
			got := Check(bash(tc.cmd))
			if got.Decision != tc.want {
				t.Errorf("%s\n  = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.want)
			}
		})
	}
}

func TestGh(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want hook.Decision
	}{
		{"pr merge", `gh pr merge 12 --squash --delete-branch`, hook.Ask},
		{"pr merge in a subshell", `(cd frontend && gh pr merge 580 --merge --delete-branch --admin) 2>&1 | tail -5`, hook.Ask},
		{"pr merge behind a repo flag", `gh -R acme/app pr merge 12`, hook.Ask},
		{"pr merge in a nested shell", `sh -c 'gh pr merge 12'`, hook.Ask},
		{"pr close", `gh pr close 12`, hook.Ask},
		{"release create", `gh release create v1.0.0 --generate-notes`, hook.Ask},
		{"release delete", `gh release delete v1.0.0`, hook.Ask},
		{"workflow run", `gh workflow run deploy.yml -f env=prod`, hook.Ask},
		{"run rerun", `gh run rerun 123`, hook.Ask},
		{"secret set", `gh secret set TOKEN --body x`, hook.Ask},
		{"variable delete", `gh variable delete NAME`, hook.Ask},
		{"repo edit", `gh repo edit --visibility public`, hook.Ask},
		{"repo delete", `gh repo delete acme/app --yes`, hook.Deny},
		{"issue delete", `gh issue delete 4`, hook.Ask},

		{"api write by method", `gh api -X DELETE repos/acme/app/git/refs/heads/x`, hook.Ask},
		{"api write by attached method", `gh api --method=PUT repos/acme/app/pulls/1/merge`, hook.Ask},
		{"api write by field", `gh api repos/acme/app/issues -f title=x`, hook.Ask},
		{"api write by bundled method", `gh api /repos/acme/app/issues/1 -iX PATCH`, hook.Ask},
		{"api write by attached method", `gh api -XPOST repos/acme/app/dispatches`, hook.Ask},
		{"api write by bundled field", `gh api /repos/acme/app/issues -if title=bug`, hook.Ask},
		{"api write by attached field", `gh api -fa=b /repos/acme/app/issues`, hook.Ask},
		{"api delete of a repository", `gh api --method=DELETE /repos/acme/app`, hook.Deny},
		{"api delete of a repository, bundled", `gh api repos/acme/app -iX DELETE`, hook.Deny},
		{"api graphql mutation", `gh api graphql -f query='mutation { closeIssue(input: {}) { clientMutationId } }'`, hook.Ask},
		{"api read", `gh api repos/acme/app/pulls/1 --jq .title`, hook.Allow},
		{"api read with an explicit method and field", `gh api -X GET search/issues -f q=is:open`, hook.Allow},
		{"api graphql query", `gh api graphql -f query='query { viewer { login } }'`, hook.Allow},
		{"api with an unreadable method", `gh api -X "$M" repos/acme/app`, hook.Allow},
		{"api delete of an unreadable repository", `gh api "repos/$O/$R" -X DELETE`, hook.Ask},
		{"api write to an unreadable endpoint", `gh api "repos/$O/$R/pulls/5/merge" -X PUT`, hook.Ask},
		{"api write after an unreadable header", `gh api -H "X: $T" repos/o/r/pulls/5/merge -X PUT`, hook.Ask},
		{"api write by an unreadable long field", `gh api repos/o/r/issues --field=title="$T"`, hook.Ask},
		{"api write by an unreadable short field", `gh api repos/o/r/issues -ftitle="$T"`, hook.Ask},
		{"api graphql mutation with a variable in it", `gh api graphql -f query="mutation { x(id: \"$ID\") { y } }"`, hook.Ask},
		{"api graphql from a file", `gh api graphql -F query=@merge.graphql`, hook.Ask},
		{"api graphql with a body file", `gh api graphql --input body.json`, hook.Ask},
		{"api graphql with a body on stdin", "gh api graphql --input - <<'EOF'\n{\"query\":\"mutation { mergePullRequest(input: {}) { clientMutationId } }\"}\nEOF", hook.Ask},
		{"api delete of a repository by URL", `gh api -X DELETE https://api.github.com/repos/o/r`, hook.Deny},
		{"release new", `gh release new v1`, hook.Ask},

		// Discussion through the API is what `gh pr comment` and `gh pr review` do.
		{"api reply to a review comment", `gh api repos/acme/app/pulls/13/comments/4895453445/replies --method POST -f body=done`, hook.Allow},
		{"api review", `gh api -X POST repos/acme/app/pulls/2/reviews --input review.json`, hook.Allow},
		{"api review comment", `gh api -X POST /repos/acme/app/pulls/2/comments --input c.json`, hook.Allow},
		{"api issue comment", `gh api repos/acme/app/issues/7/comments -f body=hi`, hook.Allow},
		{"api edit of a comment", `gh api -X PATCH repos/acme/app/pulls/comments/4983794217 -f body="$NEW"`, hook.Allow},
		{"api delete of a comment", `gh api -X DELETE repos/acme/app/issues/comments/12`, hook.Allow},
		{"api edit of a pull request", `gh api -X PATCH repos/acme/app/pulls/12 -f state=closed`, hook.Ask},
		// `gh pr edit` and `gh issue edit` change a title or body without a prompt.
		{"api edit of a pull request's body", `gh api repos/acme/app/pulls/24 -X PATCH -F body=@/tmp/pr-body.md --jq '.html_url + "x"' < /dev/null`, hook.Allow},
		{"api edit of an issue's title and body", `gh api -X PATCH /repos/acme/app/issues/7 -f title=x -f body="$B" --jq "$Q"`, hook.Allow},
		{"api edit of a body and the state", `gh api -X PATCH repos/acme/app/pulls/12 -f body=x -f state=closed`, hook.Ask},
		{"api edit of a body and the base", `gh api -X PATCH repos/acme/app/pulls/12 -f body=x -fbase=main`, hook.Ask},
		{"api edit from a body file", `gh api -X PATCH repos/acme/app/pulls/12 -f body=x --input b.json`, hook.Ask},
		{"api edit with a field that may split", `gh api -X PATCH repos/acme/app/pulls/12 -f body=$B`, hook.Ask},
		{"api edit with an array zsh splits", `A=(x -f state=closed); gh api -X PATCH repos/acme/app/pulls/12 -f body="$A[@]"`, hook.Ask},
		{"api edit with a default that splits", `gh api -X PATCH repos/acme/app/pulls/12 -f body="${B:-$@}"`, hook.Ask},
		{"api edit beside an unreadable word", `gh api -X PATCH repos/acme/app/pulls/12 -f body=x "$MORE"`, hook.Ask},
		{"api edit with an unreadable field", `gh api -X PATCH repos/acme/app/pulls/12 -f "$FIELD"`, hook.Ask},
		{"api edit of a repository dressed as a pull request", `gh api -X PATCH 'repos/acme/app?archived=true&x=/pulls/12' -f title=x`, hook.Ask},
		{"api delete of a repository dressed as a comment", `gh api -X DELETE 'repos/acme/app?x=/issues/comments/12'`, hook.Deny},
		{"api delete of a repository with a fragment", `gh api -X DELETE 'repos/acme/app#/issues/comments/12'`, hook.Deny},
		{"api write dressed as a review", `gh api -X POST 'repos/acme/app?x=/pulls/1/reviews' -f a=b`, hook.Ask},
		{"help as an option's value", `gh pr merge 12 --body -h`, hook.Ask},
		{"help as a shorthand's value", `gh pr merge 12 -t --help`, hook.Ask},
		{"help as an api option's value", `gh api -X DELETE repos/acme/app/git/refs/heads/x -q -h`, hook.Ask},
		{"help after a boolean flag", `gh pr merge --squash --help`, hook.Allow},
		{"api edit of a repository's body", `gh api -X PATCH repos/acme/app -f body=x`, hook.Ask},
		{"api merge is not discussion", `gh api -X PUT repos/acme/app/pulls/12/merge`, hook.Ask},
		{"api dismissal of a review", `gh api -X PUT repos/acme/app/pulls/12/reviews/3/dismissals -f message=x`, hook.Ask},
		{"api comment on an unreadable pull request", `gh api -X POST "repos/acme/app/pulls/$N/comments" --input c.json`, hook.Ask},
		{"pr merge after an unreadable repository flag", `gh pr --repo="$R" merge 5`, hook.Ask},
		{"pr merge help", `gh pr merge --help`, hook.Allow},
		{"api graphql query that mentions the word", `gh api graphql -f query='query { repo(name:"mutation-lib") { id } }'`, hook.Allow},
		{"api graphql named mutation", `gh api graphql -f query='mutation Close($id: ID!) { closeIssue(input: {issueId: $id}) { clientMutationId } }'`, hook.Ask},

		{"pr view", `gh pr view 580 --json state,mergeCommit --jq .state`, hook.Allow},
		{"pr create", `gh pr create --fill`, hook.Allow},
		{"pr checks", `gh pr checks 12 --watch`, hook.Allow},
		{"run view", `gh run view 123 --log-failed`, hook.Allow},
		{"release view", `gh release view v1.0.0`, hook.Allow},
		{"workflow list", `gh workflow list`, hook.Allow},
		{"an unreadable verb", `gh pr "$VERB" 12`, hook.Allow},
		{"the words in a body", `gh pr comment 12 --body "run gh pr merge when green"`, hook.Allow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake(t, &repo{branch: "feat/x", remotes: map[string][]string{"origin": {"git@github.com:acme/app.git"}}})
			got := Check(bash(tc.cmd))
			if got.Decision != tc.want {
				t.Errorf("%s\n  = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.want)
			}
		})
	}
}

// TestWaivers pins what lifts a prompt: the session's grant, or the config
// listing the repository the call provably writes to.
func TestWaivers(t *testing.T) {
	listed := map[string]grant.Ops{"acme/app": {grant.PushMain, grant.PRMerge, grant.ReleaseCreate, grant.WorkflowRun}}
	app := map[string][]string{"origin": {"git@github.com:acme/app.git"}}
	cases := []struct {
		name        string
		cmd         string
		remotes     map[string][]string
		pushRemotes []string
		repos       map[string]grant.Ops
		granted     grant.Ops
		env         map[string]string
		want        hook.Decision
	}{
		{name: "push to main in a listed repository", cmd: `git push origin main`, remotes: app, repos: listed, want: hook.Allow},
		{name: "bare push on main in a listed repository", cmd: `git push 2>&1 | tail -3`, remotes: app, repos: listed, want: hook.Allow},
		{name: "after a followed cd", cmd: `cd /repo/sub && git push origin main`, remotes: app, repos: listed, want: hook.Allow},
		{name: "https remote", cmd: `git push origin main`, remotes: map[string][]string{"origin": {"https://github.com/Acme/App"}}, repos: listed, want: hook.Allow},
		{name: "pr merge in a listed repository", cmd: `gh pr merge 12 --squash`, remotes: app, repos: listed, want: hook.Allow},
		{name: "pr merge naming a listed repository", cmd: `gh pr merge 12 -R acme/app`, remotes: nil, repos: listed, want: hook.Allow},
		{name: "release create in a listed repository", cmd: `gh release create v1 --generate-notes`, remotes: app, repos: listed, want: hook.Allow},
		{name: "workflow run in a listed repository", cmd: `gh workflow run ci.yml`, remotes: app, repos: listed, want: hook.Allow},
		{name: "release create with unreadable option values", cmd: `n="$(mktemp)"; gh release create v1 --target "$(git -C /repo rev-parse HEAD)" --title "v1" --notes-file "$n" 2>&1 | tail -2`, remotes: app, repos: listed, want: hook.Allow},
		{name: "pr merge with an unreadable subject", cmd: `gh pr merge 12 --squash -t "$T" --body "$B"`, remotes: app, repos: listed, want: hook.Allow},

		// An unreadable word is one option's value only when quoted, and only
		// after an option sure to take it.
		{name: "an option value that may split", cmd: `gh release create v1 --target $T`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable operand", cmd: `gh release create v1 "$ASSET"`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable word after a boolean flag", cmd: `gh release create v1 --draft "$X"`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable word after an option that is itself a value", cmd: `gh release create v1 -t --target "$X"`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable word after an attached value", cmd: `gh release create v1 --target=main "$X"`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable repository", cmd: `gh release create v1 --target "$T" -R "$R"`, remotes: app, repos: listed, want: hook.Ask},
		{name: "another repository beside an unreadable value", cmd: `gh release create v1 --target "$T" -R acme/other`, remotes: app, repos: listed, want: hook.Ask},

		// The config waives one operation in one repository, nothing else.
		{name: "an unlisted repository", cmd: `git push origin main`, remotes: map[string][]string{"origin": {"git@github.com:acme/other.git"}}, repos: listed, want: hook.Ask},
		{name: "a second remote that is unlisted", cmd: `git push`, remotes: map[string][]string{"origin": {"git@github.com:acme/app.git"}, "fork": {"git@github.com:me/app.git"}}, repos: listed, want: hook.Ask},
		{name: "a push URL that is unlisted", cmd: `git push origin main`, remotes: map[string][]string{"origin": {"git@github.com:acme/app.git", "git@github.com:me/app.git"}}, repos: listed, want: hook.Ask},
		{name: "a remote that is not GitHub", cmd: `git push origin main`, remotes: map[string][]string{"origin": {"git@gitlab.com:acme/app.git"}}, repos: listed, want: hook.Ask},
		{name: "a URL in place of the remote", cmd: `git push git@github.com:acme/app.git main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "remotes that cannot be read", cmd: `git push origin main`, remotes: nil, repos: listed, want: hook.Ask},
		{name: "an operation the repository is not listed for", cmd: `gh pr merge 12`, remotes: app, repos: map[string]grant.Ops{"acme/app": {grant.PushMain}}, want: hook.Ask},
		{name: "a forced push is never waived", cmd: `git push --force origin main`, remotes: app, repos: listed, granted: grant.Ops{grant.PushMain}, want: hook.Ask},
		{name: "pr merge naming an unlisted repository", cmd: `gh pr merge 12 -R acme/other`, remotes: app, repos: listed, want: hook.Ask},
		{name: "pr merge by URL", cmd: `gh pr merge https://github.com/acme/other/pull/3`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a flag value that may swallow -R", cmd: `gh pr merge 12 -t -R acme/app`, remotes: map[string][]string{"origin": {"git@github.com:acme/other.git"}}, repos: listed, want: hook.Ask},

		// Anything that can move the call elsewhere fails the proof.
		{name: "an unreadable cd", cmd: `cd "$D" && git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a remote repointed first", cmd: `git remote set-url origin git@github.com:acme/other.git && git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a config change first", cmd: `git config url.x.insteadOf y; git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a remote repointed for one call", cmd: `git -c remote.origin.pushurl=git@github.com:acme/other.git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "another repository's git dir", cmd: `git --git-dir=../other/.git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "another repository's git dir, spaced", cmd: `git --git-dir ../other/.git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a harmless option before the subcommand", cmd: `git --no-pager push origin main`, remotes: app, repos: listed, want: hook.Allow},
		{name: "remotes listed first", cmd: `git remote -v | head -2 && git push origin main`, remotes: app, repos: listed, want: hook.Allow},
		{name: "a remote url read first", cmd: `git remote get-url origin; git remote show origin; git remote; git push origin main`, remotes: app, repos: listed, want: hook.Allow},
		{name: "a remote added first", cmd: `git remote add -f up git@github.com:acme/other.git && git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable remote call first", cmd: `git remote $X origin u && git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "GIT_DIR set for the call", cmd: `GIT_DIR=/other/.git git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "GH_REPO exported", cmd: `export GH_REPO=acme/other; gh pr merge 12`, remotes: app, repos: listed, want: hook.Ask},
		{name: "GH_REPO in the hook's environment", cmd: `gh pr merge 12`, remotes: app, repos: listed, env: map[string]string{"GH_REPO": "acme/other"}, want: hook.Ask},
		{name: "a sourced file before the call", cmd: `source ./env.sh; gh pr merge 12`, remotes: app, repos: listed, want: hook.Ask},
		{name: "an unreadable git call in the command", cmd: `git "$X" y; git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a command no parser accepts", cmd: `echo ${^A}; git push origin main`, remotes: app, repos: listed, want: hook.Ask},

		{name: "a push to another repository by flag", cmd: `git push --repo=https://github.com/acme/other.git`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a push to another repository by spaced flag", cmd: `git push --repo https://github.com/acme/other.git`, remotes: app, repos: listed, want: hook.Ask},
		{name: "another directory through env", cmd: `env -C ../other git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "another directory through sudo", cmd: `sudo -D ../other git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "config injected by environment", cmd: `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=remote.origin.pushurl GIT_CONFIG_VALUE_0=git@github.com:acme/other.git git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a bare push with a push remote that is a URL", cmd: `git push`, remotes: app, pushRemotes: []string{"https://github.com/acme/other.git"}, repos: listed, want: hook.Ask},
		{name: "a bare push with a push remote that is a listed remote", cmd: `git push`, remotes: app, pushRemotes: []string{"origin"}, repos: listed, want: hook.Allow},
		{name: "GH_REPO exported in quotes", cmd: `export "GH_REPO=$X"; gh pr merge 5`, remotes: app, repos: listed, want: hook.Ask},
		{name: "the default repository changed first", cmd: `gh repo set-default acme/other && gh pr merge 5`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a fork added as a remote first", cmd: `gh repo fork --remote && git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a repository viewed first", cmd: `gh repo view --json name && gh pr merge 5`, remotes: app, repos: listed, want: hook.Allow},
		{name: "a cd that may not have run", cmd: `[ -d nope ] && cd ../listed; git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a cd in the background", cmd: `cd ../listed & git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "a function that moves", cmd: `f() { cd ../other; }; f; git push origin main`, remotes: app, repos: listed, want: hook.Ask},
		{name: "GH_REPO set for a nested shell", cmd: `GH_REPO=acme/other bash -c 'gh pr merge 1'`, remotes: app, repos: listed, want: hook.Ask},

		// The grant names operations, not repositories.
		{name: "grant waives a merge anywhere", cmd: `cd "$D" && gh pr merge 12`, granted: grant.Ops{grant.PRMerge}, want: hook.Allow},
		{name: "grant waives a push to main", cmd: `git push origin main`, granted: grant.Ops{grant.PushMain}, want: hook.Allow},
		{name: "grant for another operation", cmd: `gh pr merge 12`, granted: grant.Ops{grant.PushMain}, want: hook.Ask},
		{name: "no grant and no config", cmd: `gh workflow run ci.yml`, remotes: app, want: hook.Ask},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake(t, &repo{branch: "main", remotes: tc.remotes, pushRemotes: tc.pushRemotes})
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			req := bash(tc.cmd)
			req.Config.RepoOps = tc.repos
			req.Granted = tc.granted
			got := Check(req)
			if got.Decision != tc.want {
				t.Errorf("%s\n  = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.want)
			}
		})
	}
}

func TestParseRepoURL(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Acme/App.git":           "acme/app",
		"https://github.com/acme/app":           "acme/app",
		"https://github.com/acme/app.git/":      "acme/app",
		"ssh://git@github.com/acme/app.git":     "acme/app",
		"ssh://git@github.com:22/acme/app":      "acme/app",
		"git@gitlab.com:acme/app.git":           "",
		"https://github.com.evil.io/acme/app":   "",
		"https://github.com/acme/app/extra":     "",
		"/srv/git/app.git":                      "",
		"https://user@github.com/acme/app.git":  "",
		"git@github.com:acme/app.git --mirror":  "",
		"https://github.com/acme/app.git?x=1#y": "",
	}
	for url, want := range cases {
		got, ok := parseRepoURL(url)
		if got != want || ok != (want != "") {
			t.Errorf("parseRepoURL(%q) = %q, %v; want %q", url, got, ok, want)
		}
	}
}
