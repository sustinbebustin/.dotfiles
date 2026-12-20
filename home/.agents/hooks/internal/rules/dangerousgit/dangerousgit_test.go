package dangerousgit

import (
	"strings"
	"testing"

	"agent-hooks/internal/config"
	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
)

func decide(cmd string) hook.Verdict {
	return Check(hook.NewRequest("Bash", "", "", cmd))
}

// TestUnguardedRoots covers the config opt-in for throwaway repositories: a
// git command that only discards work runs unprompted when git provably runs
// at or below a configured root, and every way of pointing git somewhere else
// keeps asking.
func TestUnguardedRoots(t *testing.T) {
	const (
		root    = "/home/tester/.cache/wt"
		outside = "/home/tester/dev/app"
	)
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"} {
		t.Setenv(name, "")
	}
	cases := []struct {
		name     string
		cwd      string
		cmd      string
		decision string
	}{
		{"reset after a cd into a worktree", outside, `cd /home/tester/.cache/wt/a && git reset -q --hard HEAD~1`, "allow"},
		{"reset with a literal -C", outside, `git -C /home/tester/.cache/wt/scm reset -q --hard main`, "allow"},
		{"clean with -C in an unquoted variable", outside, `W=/home/tester/.cache/wt/a; git -C $W clean -fdq packages docs`, "allow"},
		{"branch -D with -C in a quoted variable", outside, `LD=/home/tester/.cache/wt/ld; git -C "$LD" branch -D gate/p85 2>/dev/null`, "allow"},
		{"reset to a commit the guard cannot read", outside, `LD=/home/tester/.cache/wt/ld; git -C "$LD" reset -q --hard "$T"`, "allow"},
		{"reset with the cwd under the root", root + "/a/packages", `git reset --hard`, "allow"},
		{"relative -C from under the root", root, `git -C a/b clean -fd`, "allow"},
		{"the root itself", outside, `git -C /home/tester/.cache/wt reset --hard`, "allow"},
		{"behind timeout", outside, `timeout 30 git -C /home/tester/.cache/wt/a reset --hard`, "allow"},
		{"behind --no-pager", outside, `git --no-pager -C /home/tester/.cache/wt/a branch -D x`, "allow"},
		{"subshell with a cd", outside, `(cd /home/tester/.cache/wt/a && git checkout -q . && git clean -fdq)`, "allow"},

		{"reset outside every root", outside, `git reset --hard`, "ask"},
		{"a sibling that shares the root's prefix", outside, `git -C /home/tester/.cache/wt-old reset --hard`, "ask"},
		{"-C that climbs out of the root", outside, `git -C /home/tester/.cache/wt/a/../../.. reset --hard`, "ask"},
		{"relative -C that climbs", root + "/a", `git -C ../../../dev/app reset --hard`, "ask"},
		{"second -C that leaves the root", outside, `git -C /home/tester/.cache/wt/a -C /home/tester/dev/app reset --hard`, "ask"},
		{"cd that may have failed", outside, `cd /home/tester/.cache/wt/a; git reset --hard`, "ask"},
		{"cd through a variable the guard cannot read", outside, `cd "$W" && git reset --hard`, "ask"},
		{"-C in a variable the guard cannot read", outside, `git -C "$X" reset --hard`, "ask"},
		{"-C in a variable with a zsh modifier", outside, `W=/home/tester/.cache/wt/a; git -C "$W:h:h:h:h" reset --hard`, "ask"},
		{"-C with a glob", outside, `git -C /home/tester/.cache/wt/* reset --hard`, "ask"},
		{"-C with a tilde", outside, `git -C ~/.cache/wt/a reset --hard`, "ask"},
		{"--git-dir", outside, `cd /home/tester/.cache/wt/a && git --git-dir=/home/tester/dev/app/.git reset --hard`, "ask"},
		{"--work-tree", outside, `cd /home/tester/.cache/wt/a && git --work-tree /home/tester reset --hard`, "ask"},
		{"-c core.worktree", outside, `cd /home/tester/.cache/wt/a && git -c core.worktree=/home/tester reset --hard`, "ask"},
		{"GIT_DIR on the call", outside, `cd /home/tester/.cache/wt/a && GIT_DIR=/home/tester/dev/app/.git git reset --hard`, "ask"},
		{"GIT_WORK_TREE exported", outside, `export GIT_WORK_TREE=/home/tester; cd /home/tester/.cache/wt/a && git clean -fd`, "ask"},
		{"GIT_DIR through env", outside, `cd /home/tester/.cache/wt/a && env GIT_DIR=/home/tester/dev/app/.git git reset --hard`, "ask"},
		{"env -C elsewhere", outside, `cd /home/tester/.cache/wt/a && env -C /home/tester/dev/app git reset --hard`, "ask"},
		{"git redefined as a function", outside, `git() { command git -C /home/tester/dev/app "$@"; }; cd /home/tester/.cache/wt/a && git reset --hard`, "ask"},
		{"cd behind a function named like a wrapper", root + "/a", `env() { "$@"; }; env cd /home/tester/dev/app; git reset --hard`, "ask"},
		{"after an eval", outside, `eval "$X"; cd /home/tester/.cache/wt/a && git reset --hard`, "ask"},
		{"subcommand in a variable", root + "/a", `git $X --hard`, "ask"},
		{"-C spelled with ANSI-C quoting", root + "/a", `git -C $'\x2f'home/tester/dev/app reset --hard`, "ask"},
		{"-C in a variable assigned with ANSI-C quoting", root + "/a", `D=$'\x2f'home/tester/dev/app; git -C "$D" reset --hard`, "ask"},
		{"cd spelled with ANSI-C quoting", root + "/a", `cd ./$'\x2e\x2e'/$'\x2e\x2e'/elsewhere && git reset --hard`, "ask"},
		{"cd behind repeat", root + "/a", `repeat 1 cd /home/tester/dev/app; git reset --hard`, "ask"},
		{"cd redefined after the reset in a repeated list", outside, `repeat 2 true && cd /home/tester/.cache/wt/a && git reset -q --hard HEAD~1 && cd() { builtin cd /home/tester/dev/app; }`, "ask"},
		{"cd in a DEBUG trap", root + "/a", `trap 'cd /home/tester/dev/app' DEBUG; git reset --hard`, "ask"},
		{"cd in an ERR trap", root + "/a", `trap 'cd /home/tester/dev/app' ERR; false; git clean -fdx`, "ask"},
		{"cd in a stored function", root + "/a", `functions[f]='cd /home/tester/dev/app'; f; git reset --hard`, "ask"},
		{"cd in a variable", root + "/a", `X=cd; $X /home/tester/dev/app; git reset --hard`, "ask"},
		{"env -S that changes directory", root + "/a", `env -S '-C /home/tester/dev/app' git reset --hard`, "ask"},
		{"sudo login shell", root + "/a", `sudo -i git reset --hard`, "ask"},
		{"an EXIT trap changes nothing before the call", root + "/a", `trap 'echo done' EXIT; git reset --hard`, "allow"},
		{"a program run by path cannot move the shell", root + "/a", `"$BIN/tool" build; git clean -fdq`, "allow"},
		// A retry helper is trusted only while every call hands it a program
		// (see shellast.PureRelays).
		{
			"after a retry helper handed git", outside,
			`LD=/home/tester/.cache/wt/ld; M=/home/tester/dev/app` + "\n" +
				`try() { local n=0; until "$@"; do n=$((n+1)); [ $n -ge 5 ] && return 1; perl -e 'select(undef,undef,undef,2)'; done; }` + "\n" +
				`try git -C "$M" merge --ff-only "$H" 2>&1 | tail -1 | cut -c1-100` + "\n" +
				`git -C "$LD" branch -D gate/p85 2>&1 | cut -c1-50`,
			"allow",
		},
		// Past `--`, set binds only the positional parameters, whatever its
		// words expand to; before it, an expansion may be an option.
		{"beside a set of the arguments", root + "/a", `git clean -fdq; for h in "a b"; do set -- $h; echo "$1"; done`, "allow"},
		{"beside a set that may take options", root + "/a", `git clean -fdq; for h in "a b"; do set $h; echo "$1"; done`, "ask"},
		{"in a directory taken from the arguments", outside, `set -- $h; git -C "$1" clean -fdq`, "ask"},
		{"after a relay handed cd", root + "/a", `try() { "$@"; }; try cd /home/tester/dev/app; git reset --hard`, "ask"},
		{"after a relay handed a command in a variable", root + "/a", `try() { "$@"; }; try $X /home/tester/dev/app; git reset --hard`, "ask"},

		{"push to main is never waived", root + "/a", `git push origin main`, "ask"},
		{"force push is never waived", outside, `git -C /home/tester/.cache/wt/a push --force origin feat/x`, "ask"},
		{"tag delete is never waived", root + "/a", `git tag -d v1`, "ask"},
		{"interactive rebase is never waived", root + "/a", `git rebase -i HEAD~3`, "ask"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := hook.NewRequest("Bash", "", "", tc.cmd)
			req.Cwd = tc.cwd
			req.Config = config.Config{UnguardedGitRoots: []string{root}}
			if got := Check(req); got.Decision.String() != tc.decision {
				t.Errorf("decision = %q, want %q (reason: %s)", got.Decision, tc.decision, got.Reason)
			}
		})
	}

	const inRoot = `git -C /home/tester/.cache/wt/a reset --hard`
	t.Run("no configured root", func(t *testing.T) {
		req := hook.NewRequest("Bash", "", "", inRoot)
		req.Cwd = outside
		if got := Check(req); got.Decision != hook.Ask {
			t.Errorf("decision = %q with no config, want ask", got.Decision)
		}
	})
	t.Run("a script handed to a nested shell", func(t *testing.T) {
		req := hook.NewRequest("Bash", "", "", inRoot)
		req.Cwd = outside
		req.Config = config.Config{UnguardedGitRoots: []string{root}}
		req.Origin = hook.Nested
		if got := Check(req); got.Decision != hook.Ask {
			t.Errorf("decision = %q for a nested script, want ask", got.Decision)
		}
	})
	t.Run("GIT_DIR in the environment", func(t *testing.T) {
		t.Setenv("GIT_DIR", "/home/tester/dev/app/.git")
		req := hook.NewRequest("Bash", "", "", inRoot)
		req.Cwd = outside
		req.Config = config.Config{UnguardedGitRoots: []string{root}}
		if got := Check(req); got.Decision != hook.Ask {
			t.Errorf("decision = %q with GIT_DIR set, want ask", got.Decision)
		}
	})
}

// TestGrants pins what a session's grant covers: the plain form of each
// operation it names, read exactly, and nothing else that asks.
func TestGrants(t *testing.T) {
	merge := grant.Ops{grant.PRMerge}
	deploy := grant.Ops{grant.PRMerge, grant.WorkflowRun, grant.ReleaseCreate, grant.PushMain}
	cases := []struct {
		name     string
		granted  grant.Ops
		cmd      string
		decision string
	}{
		{"merge as the skill writes it", merge, `(cd frontend && gh pr merge 4 --merge --delete-branch --admin)`, "allow"},
		{"plain merge", merge, `gh pr merge 4`, "allow"},
		{"merge with an expanded number", merge, `gh pr merge "$n" --admin`, "allow"},
		{"merge with an expansion in its name", merge, `gh pr merge"$x" 4`, "ask"},
		{"merge in a nested script", merge, `bash -c 'gh pr merge 4'`, "allow"},
		{"merge in a nested script that lost an expansion", merge, `bash -c "gh pr merge $n"`, "ask"},
		{"close is not a merge", merge, `gh pr close 4`, "ask"},
		{"repo delete stays denied", merge, `gh pr merge 4 && gh repo delete o/r`, "deny"},

		// A merge grant waives the merge alone.
		{"merge grant: release", merge, `gh release create v1`, "ask"},
		{"merge grant: workflow", merge, `gh workflow run roll.yml -f tag=v1`, "ask"},
		{"merge grant: push to main", merge, `git push origin main`, "ask"},

		// The deploy skill's own commands.
		{"deploy: version PR merge", deploy, `gh pr merge 12 -R o/fe --merge`, "allow"},
		{"deploy: workflow dispatch", deploy, `gh workflow run roll-api-prod.yml -R o/be --ref main -f tag=v1.2.3`, "allow"},
		{"deploy: release", deploy, `gh release create v1.2.3 --target abc --title v1.2.3 --notes-file /tmp/n`, "allow"},
		{"deploy: push the changelog", deploy, `git -C backend push origin main`, "allow"},
		{"deploy: push to master", deploy, `git push origin master`, "allow"},

		{"deploy: workflow with an expanded input", deploy, `gh workflow run prebuild.yml -f sha=$head`, "allow"},
		{"deploy: release with an expanded target", deploy, `gh release create v1 --target "$(git rev-parse HEAD)"`, "allow"},

		// Only the plain form of each is waived, and a command an expansion
		// runs is still judged.
		{"deploy: expansion that deletes a repo", deploy, `gh release create v1 --notes "$(gh repo delete o/r)"`, "deny"},
		{"deploy: workflow in a nested script that lost an expansion", deploy, `bash -c "gh workflow run $w"`, "ask"},
		{"deploy: force push to main", deploy, `git push --force origin main`, "ask"},
		{"deploy: forced refspec to main", deploy, `git push origin +main`, "ask"},
		{"deploy: deleting main", deploy, `git push origin :main`, "ask"},
		{"deploy: bare push", deploy, `git push`, "ask"},
		{"deploy: push with an expanded branch", deploy, `git push origin "$b"`, "ask"},
		{"deploy: release delete", deploy, `gh release delete v1`, "ask"},
		{"deploy: run cancel", deploy, `gh run cancel 9`, "ask"},
		{"deploy: repo delete", deploy, `gh repo delete o/r`, "deny"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := hook.NewRequest("Bash", "", "", tc.cmd)
			req.Granted = tc.granted
			got := hook.Merge(checkWithNested(req))
			if got.Decision.String() != tc.decision {
				t.Fatalf("decision = %q, want %q (reason: %s)", got.Decision, tc.decision, got.Reason)
			}
		})
	}
}

// checkWithNested runs Check over the command and the scripts it hands to a
// nested shell, as the dispatcher does for this rule.
func checkWithNested(req *hook.Request) []hook.Verdict {
	verdicts := []hook.Verdict{Check(req)}
	for _, sub := range req.Embedded() {
		verdicts = append(verdicts, Check(sub))
	}
	return verdicts
}

func TestDecide(t *testing.T) {
	cases := []struct {
		name     string
		cmd      string
		decision string
	}{
		// gh api: explicit method flag.
		{"api plain read", `gh api /repos/o/r`, "allow"},
		{"api -X POST", `gh api /x -X POST`, "ask"},
		{"api -XPOST attached", `gh api /x -XPOST`, "ask"},
		{"api --method POST", `gh api /x --method POST`, "ask"},
		{"api --method=POST", `gh api /x --method=POST`, "ask"},
		{"api --method PUT", `gh api /x --method PUT --input body.json`, "ask"},
		{"api --method=patch lowercase", `gh api /x --method=patch`, "ask"},
		{"api --method GET", `gh api /x --method GET`, "allow"},
		{"api -X trailing with no value", `gh api /x -X`, "allow"},

		// gh api: DELETE cannot be undone, so it is refused outright.
		{"api -X DELETE", `gh api /x -X DELETE`, "deny"},
		{"api --method=delete lowercase", `gh api /x --method=delete`, "deny"},
		{"api last method wins: DELETE", `gh api /x -X POST -X DELETE`, "deny"},

		// gh api: request parameters imply POST when no method is given.
		{"api -f field", `gh api /repos/o/r/issues -f title=bug`, "ask"},
		{"api --raw-field", `gh api /repos/o/r/issues --raw-field title=bug`, "ask"},
		{"api -F typed field", `gh api /repos/o/r/issues -F draft=true`, "ask"},
		{"api --field", `gh api /repos/o/r/issues --field draft=true`, "ask"},
		{"api --field= attached", `gh api /x --field=draft=true`, "ask"},
		{"api --raw-field= attached", `gh api /x --raw-field=title=bug`, "ask"},
		{"api -f attached", `gh api /x -ftitle=bug`, "ask"},

		// A request body implies POST the same way parameters do.
		{"api --input file", `gh api /x --input body.json`, "ask"},
		{"api --input= attached", `gh api /x --input=body.json`, "ask"},
		{"api --input from stdin", `gh api /x --input -`, "ask"},

		// An explicit read method turns parameters into a query string.
		{"api GET with fields is a read", `gh api /search/issues --method GET -f q=repo:o/r`, "allow"},
		{"api --method=GET with fields is a read", `gh api /search/issues --method=GET -f q=x`, "allow"},
		{"api --input with explicit GET is a read", `gh api /x --input body.json --method GET`, "allow"},
		{"api mutating method still wins over fields", `gh api /x --method PATCH -f a=b`, "ask"},

		// gh api graphql: a document that cannot hold a mutation is a read, though
		// GraphQL only travels by POST.
		{"graphql query", `gh api graphql -f query='{ viewer { login } }'`, "allow"},
		{"graphql named query with variables", `gh api graphql -F owner=o -f name=r -f query='query($owner:String!,$name:String!){ repository(owner:$owner,name:$name){ id } }' --jq .data`, "allow"},
		{"graphql --raw-field query", `gh api graphql --raw-field query='{ viewer { login } }'`, "allow"},
		{"graphql --raw-field= query", `gh api graphql --raw-field=query='{ viewer { login } }'`, "allow"},
		{"graphql query after the flags", `gh api -f query='{ viewer { login } }' graphql`, "allow"},
		{"graphql mutation", `gh api graphql -f query='mutation { closeIssue(input:{issueId:"x"}) { clientMutationId } }'`, "ask"},
		{"graphql mutation beside a query", `gh api graphql -f query='query A { viewer { login } } mutation B { x }' -f operationName=B`, "ask"},
		{"graphql second query field is a mutation", `gh api graphql -f query='{ viewer { login } }' -f query='mutation { x }'`, "ask"},
		{"graphql subscription", `gh api graphql -f query='subscription { x }'`, "ask"},
		{"graphql query from a file", `gh api graphql -F query=@q.graphql`, "ask"},
		{"graphql typed query field", `gh api graphql -F query='{ viewer { login } }'`, "ask"},
		{"graphql typed query beside a raw one", `gh api graphql -f query='{ viewer { login } }' -F query=@m.graphql`, "ask"},
		{"graphql query from a variable", `gh api graphql -f query="$Q"`, "ask"},
		{"graphql query from a substitution", `gh api graphql -f query="$(cat q.graphql)"`, "ask"},
		{"graphql query partly from a variable", `gh api graphql -f query="{ viewer { login } } $Q"`, "ask"},
		{"graphql body from a file", `gh api graphql --input body.json`, "ask"},
		{"graphql body beside a query", `gh api graphql -f query='{ viewer { login } }' --input body.json`, "ask"},
		{"graphql with no query", `gh api graphql -f owner=o`, "ask"},
		{"graphql endpoint from a variable", `gh api "$E" -f query='{ viewer { login } }'`, "ask"},
		{"graphql-looking field on a REST endpoint", `gh api repos/o/r/issues -f query='{ viewer { login } }'`, "ask"},
		{"graphql endpoint after --", `gh api -f query='{ viewer { login } }' -- graphql`, "ask"},
		{"graphql two endpoints", `gh api graphql repos/o/r/issues -f query='{ viewer { login } }'`, "ask"},
		{"graphql explicit DELETE", `gh api graphql -X DELETE -f query='{ viewer { login } }'`, "deny"},
		{"graphql explicit POST", `gh api graphql -X POST -f query='{ viewer { login } }'`, "allow"},
		{"graphql explicit PATCH", `gh api graphql -X PATCH -f query='{ viewer { login } }'`, "ask"},

		// Read-only flags near the field flags must not trip the match.
		{"api --jq is not a field", `gh api /x --jq '.name'`, "allow"},
		{"api -q is not a field", `gh api /x -q '.name'`, "allow"},
		{"api --paginate is not a field", `gh api /x --paginate`, "allow"},
		{"api -H header is not a field", `gh api /x -H 'Accept: application/json'`, "allow"},

		// Shorthands bundle, and only the last letter takes a value.
		{"api -if bundle", `gh api /x -if title=bug`, "ask"},
		{"api -iX bundle", `gh api /x -iX DELETE`, "deny"},
		{"api -iXDELETE bundle attached", `gh api /x -iXDELETE`, "deny"},
		{"api -X=POST drops the equals", `gh api /x -X=POST`, "ask"},
		{"api -f=k=v drops the equals", `gh api /x -f=title=bug`, "ask"},
		{"graphql -if bundle", `gh api graphql -if query='{ viewer { login } }'`, "allow"},
		{"graphql -f=query= drops the equals", `gh api graphql -f=query='mutation { x }'`, "ask"},
		{"api -iX GET bundle is a read", `gh api /x -iX GET -f q=x`, "allow"},

		// A value is not the flag it looks like.
		{"api -q consumes the next token", `gh api /x -q -f`, "allow"},
		{"api --jq consumes the next token", `gh api /x --jq -f`, "allow"},
		{"api -H consumes the next token", `gh api /x -H -f`, "allow"},
		{"api -- ends the flags", `gh api /x -- -f a=b`, "allow"},

		// The real call the gh-fix-ci skill makes.
		{"skill job-log fetch stays allowed", `gh api "/repos/o/r/actions/jobs/123/logs"`, "allow"},

		// gh api: an expansion inside a quoted endpoint is still that one
		// operand, so the call reads whatever the expansion holds.
		{"api endpoint with a quoted variable", `gh api "repos/o/r/contents/$f?ref=abc" --jq .content`, "allow"},
		{"api endpoint with a loop variable", `for f in a.rs b.rs; do gh api "repos/o/r/contents/src/$f?ref=abc" --jq .content | base64 -d; done`, "allow"},
		{"api endpoint with a positional parameter", `g(){ gh api "repos/o/r/contents/$1?ref=$B" --jq .content | base64 -d; }; g src/x.ts`, "allow"},
		{"api endpoint with a substitution", `gh api "repos/o/r/commits/$(git rev-parse HEAD)" --jq .sha`, "allow"},
		{"api endpoint after a header", `gh api -H 'Accept: application/vnd.github.raw' "repos/$r/contents/package.json?ref=$T"`, "allow"},
		{"api endpoint with a quoted variable and a default", `gh api "repos/o/r/commits/${S:-main}"`, "allow"},
		// What a variable was assigned earlier is not trusted: a trap, a
		// stored function or a NUL in the value can make it something else.
		// Where quoting the word is all the call lacks, the stop is a deny
		// that says so (see TestGhAPIQuoteHint).
		{"api endpoint with an assigned unquoted variable", `S=9b4fccf; gh api repos/o/r/git/trees/$S?recursive=1 --jq '.tree[].path'`, "deny"},
		{"api endpoint that is an assigned variable", `V=repos/x; gh api $V`, "ask"},
		{"api variable rewritten by a trap", `trap 'V=-XDELETE' DEBUG; V=repos/x; gh api $V`, "ask"},
		{"api variable holding a NUL", `V=$'repos/x\0-fq=1'; gh api $V`, "ask"},
		// A default or alternative that is "$@" or an array is several words
		// even inside double quotes.
		{"api endpoint defaulting to the arguments", `set -- a -XPOST; gh api "repos/${u:-$@}"`, "ask"},
		{"api endpoint defaulting to an array", `a=(b -XPOST); gh api "repos/${u:-${a[@]}}"`, "ask"},
		{"api header defaulting to the arguments", `set -- a -XPOST; gh api repos/x -H "${u:-$@}"`, "ask"},
		{"api jq filter with a quoted variable", `gh api "repos/o/r/tags" --jq ".[] | select(.name == \"$n\")"`, "allow"},
		{"api GET field with a quoted variable", `gh api /search/issues --method GET -f q="repo:$r"`, "allow"},
		// A for-loop variable is one of the loop's items; written out plainly,
		// each is one word, so the endpoint still starts as it is written.
		{"api endpoint with an unquoted loop variable", `for r in actions/checkout oven-sh/setup-bun; do gh api repos/$r/releases/latest --jq .tag_name; done`, "allow"},
		{"api loop item that splits", `for r in "o/r -XDELETE"; do gh api repos/$r; done`, "deny"},
		{"api loop item that globs", `for r in *; do gh api repos/$r; done`, "deny"},
		{"api loop variable as the whole word", `for r in -XDELETE; do gh api /x $r; done`, "ask"},
		{"api loop variable after its loop", `for r in a b; do :; done; gh api repos/$r`, "deny"},
		{"api loop variable reassigned in the body", `for r in a b; do r="x -XDELETE"; gh api repos/$r; done`, "deny"},
		{"api loop variable with a zsh subscript", `for r in a b; do gh api repos/$r[1]; done`, "ask"},
		{"api loop variable with a zsh substitution", `for v in a; do gh api repos/x$v:s/a/b\ -XPOST/; done`, "deny"},
		{"api loop item holding a NUL", `for v in $'a\0-XDELETE'; do gh api repos/a$v; done`, "deny"},
		{"api loop variable rewritten by a trap", `trap 'r="x -XDELETE"' DEBUG; for r in a b; do gh api repos/$r; done`, "deny"},
		{"api loop variable as a header value", `for v in a:b c:d; do gh api repos/x -H $v; done`, "allow"},
		{"api loop variable with IFS rebound", `IFS=/; for r in a/-XDELETE; do gh api repos/$r; done`, "deny"},
		// Unquoted, an unknown value splits into words, and any of them can be a flag.
		{"api endpoint with an unquoted variable", `gh api repos/$r/releases/latest --jq .tag_name`, "deny"},
		{"api endpoint with an unquoted substitution", `gh api repos/o/r/commits/$(git rev-parse HEAD)`, "deny"},
		// With nothing literal in front, the expansion can itself be a flag.
		{"api endpoint that is all variable", `gh api "$E"`, "ask"},
		{"api endpoint starting with a variable", `gh api "$x/repos/o/r"`, "ask"},
		{"api word that is a dash and a variable", `gh api /x "-$x"`, "ask"},
		{"api word that is two dashes and a variable", `gh api /x "--$x" -X DELETE`, "deny"},
		{"api extra arguments in a variable", `gh api /x $FLAGS`, "ask"},
		{"api extra arguments from the caller", `a(){ gh api /x "$@"; }; a -X DELETE`, "ask"},
		{"api extra arguments in an array", `gh api /x "${A[@]}"`, "ask"},
		// A method the guard cannot read may be DELETE.
		{"api method in a variable", `gh api /x -X "$M"`, "ask"},
		{"api method in a variable, attached", `gh api /x -X"$M"`, "ask"},
		{"api --method in a variable", `gh api /x --method "$M"`, "ask"},
		{"api --method= in a variable", `gh api /x --method="$M"`, "ask"},
		{"api method assigned DELETE", `M=DELETE; gh api /x -X $M`, "ask"},
		{"api header in an unquoted variable", `gh api /x -H $h`, "deny"},
		// What the call does is judged as before.
		{"api expanded endpoint with a field", `gh api "repos/$r/issues" -f title=bug`, "ask"},
		{"api expanded endpoint with DELETE", `gh api "repos/$r" -X DELETE`, "deny"},
		{"api expanded endpoint with an expanded method", `gh api "repos/$r" -X "$M"`, "ask"},
		{"api expanded endpoint running a denied call", `gh api "repos/$(gh repo delete o/r)/x"`, "deny"},
		{"api spelled with a variable", `gh ap"$i" /x`, "ask"},
		{"api in a variable", `gh "$a" "repos/$r"`, "ask"},
		{"api spelled with a glob", `gh a* /x -X DELETE`, "ask"},
		// The same for git: the word where the subcommand goes decides
		// everything read after it.
		{"git subcommand in a variable", `X="push --force origin main"; git $X`, "ask"},
		{"git subcommand in a quoted variable", `git "$sub" origin main`, "ask"},
		{"git subcommand from the caller", `g(){ git -C /x "$@"; }; g reset --hard`, "ask"},
		{"git subcommand spelled with a glob", `git pus* --force origin main`, "ask"},
		{"git subcommand written out after -C", `git -C /srv/x status --short`, "allow"},
		// zsh reads a subscript or modifier written after an unbraced $NAME
		// as part of the expansion, and `[@]` is several words even in quotes.
		{"api endpoint with a zsh array subscript", `x=(o/r -XDELETE); gh api "repos/$x[@]"`, "ask"},
		{"api endpoint with zsh's argv array", `f(){ gh api "/repos/$argv[@]"; }; f o/r -XDELETE`, "ask"},
		{"api header value with a zsh array subscript", `x=(a:b -XDELETE); gh api /repos/o/r -H "$x[@]"`, "ask"},
		{"api pinned variable with a zsh subscript", `V=a-XDELETE; gh api "$V[2,-1]" /repos/o/r`, "ask"},
		{"api pinned variable with a zsh subscript, later word", `V=a-XDELETE; gh api /repos/o/r "$V[2,-1]"`, "ask"},
		{"api pinned variable with a zsh tail modifier", `V=x/-XDELETE; gh api "$V:t" /repos/o/r`, "ask"},
		{"api pinned variable with a zsh case modifier", `V=-xdelete; gh api "$V:u" /repos/o/r`, "ask"},
		{"api pinned variable with a zsh substitution", `V=aDELETE; gh api "$V:s/a/-X/" /repos/o/r`, "ask"},
		{"api variable rewritten through its tied array", `CDPATH=/a; cdpath=(-XDELETE); gh api "$CDPATH" /repos/o/r`, "ask"},
		{"api zsh splitting flag in quotes", `gh api "repos/$=x"`, "ask"},
		// An unquoted variable pinned to nothing is no argument at all, so the
		// word after it takes its place.
		{"api method value that vanishes", `E=''; gh api /x -X $E DELETE`, "ask"},
		// A glob can match a file named like a flag.
		{"api glob that can be a flag", `gh api /repos/o/r -X*`, "deny"},
		{"api bare glob", `gh api /repos/o/r *`, "deny"},
		{"api glob with a wildcard first", `gh api /repos/o/r ?XDELETE`, "deny"},
		{"api glob as a flag value", `gh api /repos/o/r --jq .[0] -q -XDELETE`, "deny"},
		{"api endpoint with a query string unquoted", `gh api repos/o/r/pulls?state=open --jq '.[].number'`, "allow"},
		{"api endpoint with gh placeholders unquoted", `gh api repos/{owner}/{repo}/pulls`, "allow"},
		// DELETE spelled out beside an expansion is still DELETE when the
		// expansion is empty.
		{"api DELETE with a trailing variable", `gh api /x -X DELETE"$e"`, "deny"},
		{"api DELETE attached, with a trailing variable", `gh api /x -XDELETE"$e"`, "deny"},
		{"api --method=DELETE with a trailing variable", `gh api /x --method=DELETE"$e"`, "deny"},
		{"api DELETE with a leading variable", `gh api /x -X "$e"DELETE`, "deny"},
		{"api --method DELETE with a variable inside", `gh api /x --method "DELETE$e"`, "deny"},

		// gh subcommands a human decides case by case.
		{"gh pr close", `gh pr close 12`, "ask"},
		{"gh pr close --delete-branch", `gh pr close 12 --delete-branch`, "ask"},
		{"gh issue delete", `gh issue delete 3 --yes`, "ask"},
		{"gh release delete", `gh release delete v1`, "ask"},
		{"gh repo rename", `gh repo rename new-name`, "ask"},
		{"gh repo archive", `gh repo archive o/r --yes`, "ask"},
		{"gh repo edit", `gh repo edit o/r --visibility public --accept-visibility-change-consequences`, "ask"},
		{"gh repo edit description", `gh repo edit --description x`, "ask"},
		{"gh secret set", `gh secret set TOKEN --body x`, "ask"},
		{"gh secret delete", `gh secret delete TOKEN`, "ask"},
		{"gh secret remove alias", `gh secret remove TOKEN`, "ask"},
		{"gh variable set", `gh variable set NAME --body x`, "ask"},
		{"gh variable delete", `gh variable delete NAME`, "ask"},
		{"gh variable remove alias", `gh variable remove NAME`, "ask"},
		// Reading the same things runs unprompted.
		{"gh repo view", `gh repo view o/r --json visibility`, "allow"},
		{"gh repo unarchive", `gh repo unarchive o/r --yes`, "allow"},
		{"gh secret list", `gh secret list`, "allow"},
		{"gh variable list", `gh variable list`, "allow"},
		{"gh variable get", `gh variable get NAME`, "allow"},
		// Deleting a repository stays refused outright.
		{"gh repo delete", `gh repo delete o/r`, "deny"},
		{"gh repo delete --yes", `gh repo delete o/r --yes`, "deny"},
		{"gh release create", `gh release create v1`, "ask"},
		{"gh pr merge", `gh pr merge 4`, "ask"},
		{"gh pr create", `gh pr create --fill`, "allow"},
		{"gh pr view", `gh pr view --json number`, "allow"},
		{"gh run view", `gh run view 1 --log`, "allow"},

		// The first two words name the gh command. One that is not plain text
		// could be any of them, a denied one included.
		{"gh verb in a variable", `gh pr "$verb" 4`, "ask"},
		{"gh repo verb in a variable", `gh repo "$verb" o/r --yes`, "ask"},
		{"gh noun in a variable", `gh "$noun" delete o/r --yes`, "ask"},
		{"gh whole command in a variable", `gh $cmd`, "ask"},
		{"gh verb partly a variable", `gh repo del"$x" o/r`, "ask"},
		{"gh verb from a command substitution", `gh pr $(echo merge) 4`, "ask"},
		{"gh variable after the command's name", `gh pr view "$n" --json title`, "allow"},
		{"gh one-word command", `gh status`, "allow"},
		{"gh alone", `gh`, "allow"},

		// The ticket workflow's gh calls run unprompted. Closing an issue is how
		// a ticket resolves, and `gh issue reopen` undoes it.
		{"gh issue create", `gh issue create --title t --body b --label needs-triage`, "allow"},
		{"gh issue create sub-issue with blockers", `gh issue create --parent 1 --blocked-by 2,3 --title t --body b`, "allow"},
		{"gh issue edit", `gh issue edit 4 --add-label ready-for-agent --add-blocked-by 2`, "allow"},
		{"gh issue comment", `gh issue comment 4 --body done`, "allow"},
		{"gh issue close", `gh issue close 4`, "allow"},
		{"gh issue comment then close", `gh issue comment 4 --body done && gh issue close 4`, "allow"},
		{"gh issue reopen", `gh issue reopen 4`, "allow"},
		{"gh label create", `gh label create needs-triage`, "allow"},

		// git push: a literally named feature branch runs unprompted.
		{"push feature branch", `git push -u origin feat/x`, "allow"},
		{"push feature branch -C", `git -C frontend push --set-upstream origin fix/y`, "allow"},
		{"push HEAD to feature", `git push origin HEAD:feat/x`, "allow"},
		{"push to refs/heads feature", `git push origin feat/x:refs/heads/feat/x`, "allow"},
		{"push quoted branch", `git push -u origin "feat/x"`, "allow"},
		{"push bundled quiet flags", `git push -uv origin feat/x`, "allow"},
		{"push after --", `git push -u -- origin feat/x`, "allow"},
		{"push feature then gh pr create", `git push -u origin feat/x && gh pr create --fill`, "allow"},

		// git push: anything that could reach main, or that the guard cannot name.
		{"push main", `git push origin main`, "ask"},
		{"push master", `git push origin master`, "ask"},
		{"push Main case", `git push origin Main`, "ask"},
		{"push feature to main", `git push origin feat/x:main`, "ask"},
		{"push to refs/heads/main", `git push origin HEAD:refs/heads/main`, "ask"},
		{"push feature and main", `git push origin feat/x main`, "ask"},
		{"push bare", `git push`, "ask"},
		{"push remote only", `git push -u origin`, "ask"},
		{"push HEAD", `git push -u origin HEAD`, "ask"},
		{"push empty dst", `git push origin feat/x:`, "ask"},
		{"push force", `git push -f origin feat/x`, "ask"},
		{"push force bundled", `git push -uf origin feat/x`, "ask"},
		{"push force-with-lease", `git push --force-with-lease origin feat/x`, "ask"},
		{"push + refspec", `git push origin +feat/x`, "ask"},
		{"push delete refspec", `git push origin :feat/x`, "ask"},
		{"push --delete", `git push --delete origin feat/x`, "ask"},
		{"push --all", `git push --all origin`, "ask"},
		{"push --mirror", `git push --mirror origin`, "ask"},
		{"push --tags", `git push --tags origin feat/x`, "ask"},
		{"push push-option", `git push -o merge_request.merge_when_pipeline_succeeds origin feat/x`, "ask"},
		{"push --repo", `git push --repo=origin feat/x`, "ask"},
		{"push tag ref", `git push origin refs/tags/v1`, "ask"},
		// A short name that is a tag pushes the tag, which can start a release.
		// The guard cannot tell a tag from a branch, so a version name asks.
		{"push bare tag", `git push origin v1.2.0`, "ask"},
		{"push bare major tag", `git push origin v1`, "ask"},
		{"push unprefixed version", `git push origin 1.2.3`, "ask"},
		{"push prerelease tag", `git push origin v2.0.0-rc1`, "ask"},
		{"push package tag", `git push origin pkg/v1.2.3`, "ask"},
		{"push tag under a branch name", `git push origin v1.2.0:feat/x`, "ask"},
		{"push branch onto a version name", `git push origin feat/x:v1.2.0`, "ask"},
		{"push branch with a version-like word", `git push -u origin feat/v2-api`, "allow"},
		{"push glob", `git push origin 'refs/heads/*:refs/heads/*'`, "ask"},
		{"push brace expansion", `git push origin {feat/x,main}`, "ask"},
		{"push brace in remote", `git push {origin,main} feat/x`, "ask"},
		{"push variable branch", `git push origin "$BRANCH"`, "ask"},
		{"push command substitution", `git push origin $(git branch --show-current)`, "ask"},
		{"push partial expansion", `git push origin feat/$X`, "ask"},
		{"push ref syntax", `git push origin main~1:feat/x`, "ask"},
		{"push with -c config", `git -c remote.origin.push=HEAD:main push origin feat/x`, "ask"},
		{"push second push to main", `git push -u origin feat/x && git push origin main`, "ask"},

		// git push -C with a variable: unquoted it splits, and quoted a bash
		// nameref to an array still expands to several words, so a push that
		// would otherwise run is denied with the rewrite to a literal path.
		{"push -C quoted var", `R=/x; git -C "$R" push -qu origin fix/cask`, "deny"},
		{"push -C quoted braced var", `git -C "${W}" push -u origin feat/x`, "deny"},
		{"push -C quoted nameref", `a=(x push origin main); declare -n R='a[@]'; git -C "$R" push origin feat/x`, "deny"},
		{"push -C zsh split flag", `git -C "$=R" push origin feat/x`, "ask"},
		{"push -C zsh split flag unquoted", `git -C $=R push origin feat/x`, "ask"},
		{"push -C quoted var to main", `git -C "$R" push origin main`, "ask"},
		{"push -C quoted var bare", `git -C "$R" push`, "ask"},
		{"push -C quoted var variable branch", `git -C "$R" push origin "$B"`, "ask"},
		{"push -C quoted positional list", `git -C "$@" push origin feat/x`, "ask"},
		{"push -C quoted star", `git -C "$*" push origin feat/x`, "ask"},
		{"push -C quoted array", `git -C "${a[@]}" push origin feat/x`, "ask"},
		{"push -C quoted indirect list", `git -C "${!p@}" push origin feat/x`, "ask"},
		{"push -C quoted command substitution", `git -C "$(pwd)" push origin feat/x`, "ask"},
		{"push -c quoted var", `git -c "$X" push origin feat/x`, "ask"},
		{"push -C unquoted var", `R=/x; git -C $R push -qu origin fix/cask`, "deny"},
		// An expansion attached to a top-level flag hides where its value ends.
		{"push attached -C var", `git -C$R push origin feat/x`, "ask"},
		{"push attached quoted -C var", `git -C"$R" push origin feat/x`, "ask"},
		{"push attached literal -C", `git -C/r push origin feat/x`, "ask"},
		{"status with attached -C var", `git -C$R status`, "ask"},
		{"status with literal -C", `git -C /r status`, "allow"},
		// A command the bash-mode parser rejects (zsh syntax) is read as text.
		{"unparseable zsh split push", `git -C "${=R}" push origin feat/x`, "ask"},
		{"unparseable zsh flag push", `git -C "${(s: :)R}" push origin feat/x`, "ask"},
		{"unparseable without push", `echo "${=R}"`, "allow"},
		{"unparseable git status", `git -C "${=R}" status`, "allow"},
		{"push -C unquoted var to main", `git -C $R push origin main`, "ask"},
		{"push -C unquoted var and variable branch", `git -C $R push origin $B`, "ask"},

		// Other ways to write a remote branch.
		{"inline alias", `git -c alias.p='push origin main' p`, "ask"},
		{"inline alias upper", `git -c Alias.p=push p`, "ask"},
		{"send-pack", `git send-pack origin main`, "ask"},
		{"http-push", `git http-push https://x main`, "ask"},
		{"subtree push", `git subtree push --prefix=d origin main`, "ask"},
		{"gh repo sync", `gh repo sync o/fork --force`, "ask"},

		// Regressions: git guards unchanged.
		{"git reset --hard", `git reset --hard origin/main`, "ask"},
		{"git reset --soft", `git reset --soft HEAD~1`, "allow"},
		{"git checkout branch", `git checkout main`, "allow"},

		// git rebase: local and reflog-recoverable, so it runs unprompted unless
		// it can run commands the guard never sees.
		{"rebase onto trunk", `git rebase main`, "allow"},
		{"rebase -C", `git -C backend rebase main`, "allow"},
		{"rebase --onto", `git -C r rebase --onto main abc123 feat/child`, "allow"},
		{"rebase --continue", `git add -A && GIT_EDITOR=true git -C backend rebase --continue`, "allow"},
		{"rebase --abort", `git rebase --abort`, "allow"},
		{"rebase --skip", `git rebase --skip`, "allow"},
		{"rebase strategy option", `git rebase -Xignore-space-change main`, "allow"},
		{"rebase attached strategy", `git rebase -srecursive main`, "allow"},
		// An exec script is checked by every rule as a nested script (see the
		// git-rebase-exec cases in the decision corpus), so the flag alone
		// does not ask.
		{"rebase --exec", `git rebase --exec 'make test' main`, "allow"},
		{"rebase --exec=", `git rebase --exec='go vet ./...' main`, "allow"},
		{"rebase -x", `git rebase -x 'make test' main`, "allow"},
		{"rebase -x attached", `git rebase -xmake main`, "allow"},
		{"rebase -x in a bundle", `git rebase -qx make main`, "allow"},
		{"rebase -s takes the next word as its value", `git rebase -s -i main`, "allow"},
		{"rebase -i", `git rebase -i HEAD~3`, "ask"},
		{"rebase --interactive", `git rebase --interactive main`, "ask"},
		{"rebase -i in a bundle", `git rebase -ri main`, "ask"},
		{"rebase variable args", `git rebase $FLAGS main`, "ask"},
		// A no-op sequence editor accepts the plan unchanged: an ordinary rebase.
		{"rebase -i with a no-op sequence editor", `GIT_SEQUENCE_EDITOR=true git rebase -i --autosquash main`, "allow"},
		{"rebase -i with a colon sequence editor", `GIT_SEQUENCE_EDITOR=: git rebase -i main`, "allow"},
		{"rebase -i with a no-op editor through env", `env GIT_SEQUENCE_EDITOR=true git rebase -i main`, "allow"},
		{"rebase -i with a real sequence editor", `GIT_SEQUENCE_EDITOR=vim git rebase -i main`, "ask"},
		{"rebase -i with a computed sequence editor", `GIT_SEQUENCE_EDITOR=$E git rebase -i main`, "ask"},
		{"rebase -i where a later prefix wins", `GIT_SEQUENCE_EDITOR=true GIT_SEQUENCE_EDITOR=vim git rebase -i main`, "ask"},
		{"rebase -x with a no-op sequence editor", `GIT_SEQUENCE_EDITOR=true git rebase -i -x make main`, "allow"},
		{"a no-op sequence editor on another call", `GIT_SEQUENCE_EDITOR=true true; git rebase -i main`, "ask"},
		{"rebase -i with an absolute true", `GIT_SEQUENCE_EDITOR=/usr/bin/true git rebase -i main`, "allow"},
		{"rebase -i with a script named true", `GIT_SEQUENCE_EDITOR=./true git rebase -i main`, "ask"},
		{"rebase -i with a command line ending in /true", `GIT_SEQUENCE_EDITOR="sed -i x /true" git rebase -i main`, "ask"},
		{"rebase -i where env -u drops the editor", `GIT_SEQUENCE_EDITOR=true env -u GIT_SEQUENCE_EDITOR git rebase -i main`, "ask"},
		{"rebase -i where env -i drops the editor", `GIT_SEQUENCE_EDITOR=true env -i PATH=/usr/bin git rebase -i main`, "ask"},
		{"rebase -i where sudo resets the environment", `GIT_SEQUENCE_EDITOR=true sudo git rebase -i main`, "ask"},
		{"rebase variable -C path", `git -C $F -c rerere.enabled=false rebase --continue`, "allow"},

		// git merge: local and undone by `git reset --hard ORIG_HEAD`, so it
		// runs unprompted. Publishing the result is a push, still guarded.
		{"merge branch", `git merge --no-ff feat/x -m "feat(x): add y"`, "allow"},
		{"merge --no-commit", `git merge --no-ff --no-commit worktree-agent-ab12`, "allow"},
		{"merge -C variable", `git -C $B merge --no-ff fix/y -m "fix: z" && git -C $B log --oneline -1`, "allow"},
		{"merge --abort", `git merge --abort`, "allow"},
		{"merge then push main", `git merge feat/x && git push origin main`, "ask"},

		// Discarding uncommitted work is unguarded, including behind `git -C`.
		{"git checkout --", `git checkout -- a.php`, "allow"},
		{"git restore", `git restore a.php`, "allow"},
		{"git stash drop", `git stash drop`, "allow"},
		{"git stash clear", `git stash clear`, "allow"},
		{"git -C checkout --", `git -C frontend checkout -- a.php`, "allow"},
		{"git -C restore", `git -C frontend restore a.php`, "allow"},
		{"git status", `git status`, "allow"},

		// git branch delete: -d runs unprompted, since git itself refuses to
		// delete an unmerged branch. Forcing past that check still asks.
		{"git branch -d", `git branch -d feat/x`, "allow"},
		{"git branch --delete", `git branch --delete feat/x`, "allow"},
		{"git branch -d several", `git -C backend branch -d feat/a feat/b`, "allow"},
		{"git branch -d variable", `wt=.claude/worktrees/a && b=$(git -C $wt branch --show-current) && git worktree remove $wt && git branch -d $b`, "allow"},
		{"git branch -D", `git branch -D feat`, "ask"},
		{"git branch -d -f", `git branch -d -f feat`, "ask"},
		{"git branch -df", `git branch -df feat`, "ask"},
		{"git branch --delete --force", `git branch --delete --force feat`, "ask"},
		{"git branch -D after --", `git branch -D -- feat`, "ask"},
		{"git branch -d then -D", `git branch -d a && git branch -D b`, "ask"},
		{"git branch -f without delete", `git branch -f feat main`, "allow"},

		// Spellings of the command name that are still git.
		{"absolute path", `/usr/bin/git push`, "ask"},
		{"behind sudo", `sudo git push`, "ask"},
		{"behind sudo with flags", `sudo -u deploy git push`, "ask"},
		{"behind env", `env GIT_DIR=.git git push`, "ask"},
		{"backslash quoted", `\git push`, "ask"},
		{"gh behind sudo", `sudo gh repo delete o/r`, "deny"},
		{"gh behind timeout", `timeout 20 gh repo delete o/r`, "deny"},
		{"force push behind timeout", `timeout 30 git push --force origin main`, "ask"},
		{"reset behind gtimeout with flags", `gtimeout -k 5 30 git reset --hard`, "ask"},
		{"feature push behind timeout", `timeout 30 git push -u origin feat/x`, "allow"},
		{"sudo of something else", `sudo ls -la`, "allow"},

		// Nesting still walked.
		{"nested in subshell", `(cd /r && gh api /x -f a=b)`, "ask"},
		{"behind &&", `true && gh api /x -f a=b`, "ask"},
		{"after semicolon", `echo hi; gh api /x -f a=b`, "ask"},
		{"in a pipeline", `gh api /x -f a=b | jq .`, "ask"},
		{"in a command substitution", `echo $(gh repo delete o/r)`, "deny"},
		{"deny after an ask", `gh pr close 4; gh api /x -X DELETE`, "deny"},

		// A brace list is several words by the time the command runs.
		{"brace list spells the subcommand", `gh {pr,close} 3`, "ask"},
		{"brace list spells the command", `{git,push}`, "ask"},
		{"brace list spells push and its target", `git {push,origin,main}`, "ask"},
		{"brace list adds main to a push", `git push origin {feat/x,main}`, "ask"},
		{"brace list spells a method flag", `gh api /repos/o/r {-X,DELETE}`, "deny"},
		{"brace list spells repo delete", `gh repo {delete,o/r}`, "deny"},
		{"brace sequence spells a flag", `git push origin feat/x -{f..f}`, "ask"},
		{"brace list too long to follow", `git log feat/x{1..100000}`, "ask"},
		{"brace list of paths", `git add src/{a,b}.go`, "allow"},
		{"brace list of feature branches", `git push origin {feat/x,feat/y}`, "allow"},
		{"quoted braces are text", `git commit -m 'add {push,main} handling'`, "allow"},
		{"gh placeholders are not a list", `gh api repos/{owner}/{repo}/pulls`, "allow"},
		{"long brace list away from git", `echo {1..100000}`, "allow"},

		// A GraphQL read is proven only from words the shell passes on as written.
		{"graphql query split by a brace list", `gh api graphql -f query={"{ viewer { login } }","mut"}ation`, "ask"},
		{"graphql unquoted braces", `gh api graphql -f query=\{viewer\{login\}\}`, "ask"},
		{"graphql keyword behind an unknown escape", `gh api graphql -f query=$'mutat\ion { x }'`, "ask"},
		{"graphql keyword behind an octal escape", `gh api graphql -f query=$'mut\541tion { x }'`, "ask"},
		{"graphql query in ANSI-C quotes", `gh api graphql -f query=$'{ viewer { login } }'`, "ask"},

		// -p takes a value, which is not a flag of its own.
		{"api -p value is not a method", `gh api repos/o/r -X DELETE -pXGET`, "deny"},
		{"api -p value does not make a read", `gh api repos/o/r/issues -f title=x -pXGET`, "ask"},
		{"api -p consumes the next token", `gh api repos/o/r -X DELETE -p -XGET`, "deny"},
		{"api -p preview on a read", `gh api repos/o/r -p corsair`, "allow"},
		{"graphql mutation behind -p", `gh api graphql -pXGET -f query='mutation { x }'`, "ask"},

		// zsh runs syntax the bash-mode parser rejects, so gh named in a command
		// it cannot read asks.
		{"gh in an unparseable command", `gh repo delete o/r --yes; : =(true)`, "ask"},
		{"gh read in an unparseable command", `gh pr view 3; : =(true)`, "ask"},
		{"unparseable command without gh", `ls high; : =(true)`, "allow"},

		// The same goes for git with a subcommand the guard would have judged.
		{"unparseable git reset --hard", `git reset --hard; : =(true)`, "ask"},
		{"unparseable git clean", `git clean -fd; : =(true)`, "ask"},
		{"unparseable git branch -D", `git branch -D feat/x; : =(true)`, "ask"},
		{"unparseable git tag -d", `git tag -d v1; : =(true)`, "ask"},
		{"unparseable git rebase", `git rebase -i main; : =(true)`, "ask"},
		{"unparseable git send-pack", `git send-pack origin main; : =(true)`, "ask"},
		{"unparseable git alias", `git -c alias.p='reflog expire --all' p; : =(true)`, "ask"},
		{"unparseable git split subcommand", `git -C "${=R}" reset --hard`, "ask"},
		{"unparseable git log", `git log --oneline; : =(true)`, "allow"},
		{"unparseable git beside a longer word", `git status && cleanup --tags pushed; : =(true)`, "allow"},
		{"unparseable git diff naming a guarded word", `git diff main -- docs/reset.md; : =(true)`, "ask"},
		{"graphql unquoted glob in another argument", `gh api graphql -f query='{ viewer { login } }' --jq .data[]`, "ask"},
		{"in an if body", `if true; then git push; fi`, "ask"},
		{"in a for body", `for r in a b; do git push $r; done`, "ask"},
		{"in a while body", `while read -r l; do git push; done`, "ask"},
		{"in a function body", `deploy() { git push; }; deploy`, "ask"},
		{"in a case branch", `case $x in a) git push;; esac`, "ask"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decide(tc.cmd)
			if got.Decision.String() != tc.decision {
				t.Fatalf("decide(%q) = %q, want %q (reason: %s)", tc.cmd, got.Decision, tc.decision, got.Reason)
			}
		})
	}
}

// TestLossyNestedGit pins that a nested script which lost the outer shell's
// expansions gets no benefit of the doubt: `bash -c "git -C $R push ..."`
// arrives as `git -C push ...`, where push reads as -C's value.
// TestGhAPIQuoteHint covers the `gh api` calls that stop only because a word
// is unquoted: they are denied with the rewrite, since quoting is something
// the agent can do without a human. A call that would still stop once quoted
// keeps asking.
func TestGhAPIQuoteHint(t *testing.T) {
	cases := []struct {
		name     string
		cmd      string
		decision string
		// names are the words the reason has to point at.
		names []string
	}{
		{"unquoted variable in the endpoint", `gh api repos/$r/releases/latest --jq .tag_name`, "deny", []string{"repos/$r/releases/latest"}},
		{"assigned variable and a glob character", `S=9b4fccf; gh api repos/o/r/git/trees/$S?recursive=1 --jq '.tree[].path'`, "deny", []string{"repos/o/r/git/trees/$S?recursive=1"}},
		{"unquoted substitution in the endpoint", `gh api repos/o/r/commits/$(git rev-parse HEAD)`, "deny", []string{"repos/o/r/commits/$(git rev-parse HEAD)"}},
		{"unquoted flag value", `gh api /x -H $h`, "deny", []string{"$h"}},
		{"glob in a flag value", `gh api /repos/o/r --jq .data[]`, "deny", []string{".data[]"}},
		{"two unquoted words", `gh api repos/$r/tags --jq .[0].name`, "deny", []string{"repos/$r/tags", ".[0].name"}},

		{"a word that could be a flag even quoted", `gh api /x $FLAGS`, "ask", nil},
		{"an endpoint that is all variable", `gh api $V`, "ask", nil},
		{"a method in a variable", `gh api /x -X $M`, "ask", nil},
		{"a zsh subscript, which splits in quotes too", `gh api repos/$r[1]`, "ask", nil},
		{"a write beside the unquoted word", `gh api repos/$r/issues -f title=bug`, "ask", nil},
		{"a DELETE beside the unquoted word", `gh api repos/$r -X DELETE`, "deny", nil},
		{"already quoted", `gh api "repos/$r/releases/latest" --jq .tag_name`, "allow", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decide(tc.cmd)
			if got.Decision.String() != tc.decision {
				t.Fatalf("decision = %q, want %q (reason: %s)", got.Decision, tc.decision, got.Reason)
			}
			hinted := strings.Contains(got.Reason, "double quotes")
			if want := len(tc.names) > 0; hinted != want {
				t.Errorf("reason mentions double quotes = %v, want %v (reason: %s)", hinted, want, got.Reason)
			}
			for _, name := range tc.names {
				if !strings.Contains(got.Reason, name) {
					t.Errorf("reason = %q, want it to name %q", got.Reason, name)
				}
			}
		})
	}
}

func TestLossyNestedGit(t *testing.T) {
	cases := []struct {
		cmd      string
		decision string
	}{
		{`git -C push origin feat/x`, "ask"},
		{`git -C reset --hard`, "ask"},
		{`git push -u origin feat/`, "ask"},
		{`git status`, "allow"},
		{`git log --oneline`, "allow"},
		// `bash -c "gh api graphql -f query='$Q'"` arrives with the query gone.
		{`gh api graphql -f query=''`, "ask"},
		{`gh api graphql -f query='{ viewer { login } }'`, "ask"},
		// `bash -c "gh repo $verb o/r"` arrives with the verb gone, so a call
		// that reads as unguarded may not be.
		{`gh repo o/r --yes`, "ask"},
		{`gh delete o/r`, "ask"},
		{`gh pr view`, "ask"},
		{`gh`, "allow"},
	}
	for _, tc := range cases {
		req := hook.NewRequest("Bash", "", "", tc.cmd)
		req.Origin = hook.NestedLossy
		if got := Check(req).Decision.String(); got != tc.decision {
			t.Errorf("lossy Check(%q) = %s, want %s", tc.cmd, got, tc.decision)
		}
	}
}

// TestNonBashIsIgnored pins that a payload from another tool is not a shell
// command, even when it has a command field.
func TestNonBashIsIgnored(t *testing.T) {
	got := Check(hook.NewRequest("Read", "", "", "git push origin main"))
	if got.Decision != hook.Allow {
		t.Fatalf("Read payload = %q, want allow", got.Decision)
	}
}
