package dangerousrm

import (
	"fmt"
	"testing"
	"time"

	"agent-hooks/internal/config"
	"agent-hooks/internal/hook"
)

func evaluate(cmd string) hook.Verdict {
	return Check(hook.NewRequest("Bash", "", "", cmd))
}

func TestEvaluate(t *testing.T) {
	cases := []struct {
		name     string
		cmd      string
		decision string
		reason   string
	}{
		{
			name:     "non-recursive rm is allowed",
			cmd:      `rm /etc/hosts`,
			decision: "allow",
		},
		// zsh runs syntax the parser rejects, so a command that does not
		// parse is judged on its text.
		{
			name:     "rm in a command that does not parse asks",
			cmd:      `rm -rf /Users/me/project; : =(true)`,
			decision: "ask",
		},
		{
			name:     "rm with its flags out of sight in a command that does not parse asks",
			cmd:      `F=-rf; rm $F /Users/me/project; : ${(P)x}`,
			decision: "ask",
		},
		{
			name:     "rm by path in a command that does not parse asks",
			cmd:      `/bin/rm -rf /Users/me/project; : =(true)`,
			decision: "ask",
		},
		{
			name:     "find -delete in a command that does not parse asks",
			cmd:      `v=HOME; find ${(P)v}/Documents -delete`,
			decision: "ask",
		},
		{
			name:     "a command that does not parse and names no rm is allowed",
			cmd:      `ls /Users/me/project/form; : =(true)`,
			decision: "allow",
		},
		{
			name:     "recursive rm outside tmp asks",
			cmd:      `rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "absolute path still resolves to rm",
			cmd:      `/bin/rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "sudo does not hide the rm",
			cmd:      `sudo rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "backslash quoting does not hide the rm",
			cmd:      `\rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "timeout does not hide the rm",
			cmd:      `timeout 30 rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "timeout with its own flags does not hide the rm",
			cmd:      `gtimeout -k 5 30 rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "timeout keeps the tmp exemption",
			cmd:      `timeout 30 rm -rf /tmp/probe`,
			decision: "allow",
		},
		{
			name:     "abbreviated timeout option does not hide the rm",
			cmd:      `timeout --sig KILL 5 rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "abbreviated timeout kill-after does not hide the rm",
			cmd:      `timeout --kill 5 30 rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "noglob does not hide the rm",
			cmd:      `noglob rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "nice does not hide the rm",
			cmd:      `nice -n 10 rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "caffeinate does not hide the rm",
			cmd:      `caffeinate -i -t 60 rm -rf /Users/me/project/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "cd behind env does not move the shell",
			cmd:      `env cd /tmp/x && rm -rf home`,
			decision: "ask",
		},
		{
			name:     "cd behind timeout does not move the shell",
			cmd:      `timeout 5 cd /tmp/x && rm -rf home`,
			decision: "ask",
		},
		{
			name:     "cd behind nohup does not move the shell",
			cmd:      `nohup cd /tmp/x && rm -rf home`,
			decision: "ask",
		},
		{
			name:     "cd behind command moves the shell",
			cmd:      `command cd /tmp/x && rm -rf home`,
			decision: "allow",
		},
		{
			name:     "cd behind builtin moves the shell",
			cmd:      `builtin cd /tmp/x && rm -rf home`,
			decision: "allow",
		},
		{
			name:     "error-if-unset expansion of a bound variable is its value",
			cmd:      `S=/tmp/claude/scratch; rm -rf "${S:?}/out"`,
			decision: "allow",
		},
		{
			name:     "error-if-unset expansion as a cd target",
			cmd:      `S=/tmp/claude/scratch; (cd "${S:?}" && rm -rf heapws *.png live.diff)`,
			decision: "allow",
		},
		{
			name:     "error-if-unset expansion with a message",
			cmd:      `S=/tmp/claude/scratch; rm -rf "${S:?scratch dir not set}/out" "${S?}/log"`,
			decision: "allow",
		},
		{
			name:     "error-if-unset expansion of a loop variable",
			cmd:      `for d in /tmp/a /tmp/b; do rm -rf "${d:?}"; done`,
			decision: "allow",
		},
		{
			name:     "error-if-unset expansion of a mktemp directory",
			cmd:      `d=$(mktemp -d); rm -rf "${d:?}"`,
			decision: "allow",
		},
		{
			name:     "error-if-unset expansion outside tmp still asks",
			cmd:      `S=/Users/me/project; rm -rf "${S:?}/out"`,
			decision: "ask",
		},
		{
			name:     "error-if-unset expansion of an unbound variable asks",
			cmd:      `rm -rf "${S:?}/out"`,
			decision: "ask",
		},
		{
			name:     "error-if-unset expansion of a variable bound in a chain that may stop",
			cmd:      `cd /tmp/x && S=/tmp/x/s; rm -rf "${S:?}/out"`,
			decision: "deny",
			reason:   reasonChainVar,
		},
		{
			name:     "default expansion is not the variable's value",
			cmd:      `S=/tmp/x; rm -rf "${S:-/Users/me}/out"`,
			decision: "ask",
		},
		{
			name:     "alternate expansion is not the variable's value",
			cmd:      `S=/tmp/x; rm -rf "${S:+/Users/me}/out"`,
			decision: "ask",
		},
		{
			name:     "a command inside the error message is still judged",
			cmd:      `S=/tmp/x; rm -rf "${S:?$(rm -rf /Users/me/project)}/out"`,
			decision: "ask",
		},
		{
			name:     "macOS per-user temp dir is exempt",
			cmd:      `rm -rf /var/folders/n2/b28chpsj719csb5l5j1j1kv40000gn/T/herdr-ide-bench-h2gtcB /private/var/folders/n2/b28chpsj719csb5l5j1j1kv40000gn/T/x/y`,
			decision: "allow",
		},
		{
			name:     "the macOS temp dir itself asks",
			cmd:      `rm -rf /var/folders/n2/b28chpsj719csb5l5j1j1kv40000gn/T`,
			decision: "ask",
		},
		{
			name:     "a glob over the macOS per-user dirs asks",
			cmd:      `rm -rf /var/folders/**/*/T/*`,
			decision: "ask",
		},
		{
			name:     "a recursive glob above the macOS temp dir asks",
			cmd:      `rm -rf /var/folders/*/**/T/*`,
			decision: "ask",
		},
		{
			name:     "the macOS per-user cache dir asks",
			cmd:      `rm -rf /var/folders/n2/b28chpsj719csb5l5j1j1kv40000gn/C/com.apple.x`,
			decision: "ask",
		},
		{
			name:     "climbing out of the macOS temp dir asks",
			cmd:      `rm -rf /var/folders/n2/b28chpsj719csb5l5j1j1kv40000gn/T/../../../../../Users/me`,
			decision: "ask",
		},
		{
			name:     "a path that only resembles the macOS temp dir asks",
			cmd:      `rm -rf /privatevar/folders/n2/abc/T/x /var/folders/T/x /Users/me/var/folders/n2/abc/T/x`,
			decision: "ask",
		},
		{
			name:     "literal tmp path is exempt",
			cmd:      `rm -rf /tmp/probe`,
			decision: "allow",
		},
		{
			name:     "sudo keeps the tmp exemption",
			cmd:      `sudo rm -rf /tmp/probe`,
			decision: "allow",
		},
		{
			name:     "an escaped target still reads as its path",
			cmd:      `rm -rf /tmp/my\ probe`,
			decision: "allow",
		},
		{
			name:     "private tmp path is exempt",
			cmd:      `rm -rf /private/tmp/claude-501/session/scratchpad/x`,
			decision: "allow",
		},
		{
			name:     "dotdot escape from tmp still asks",
			cmd:      `rm -rf /tmp/../Users/me`,
			decision: "ask",
			reason:   reasonGeneric,
		},

		// Variable resolution.
		{
			name:     "variable pointing into tmp is exempt",
			cmd:      "R=/tmp/probe\nrm -rf \"$R\"",
			decision: "allow",
		},
		{
			name:     "variable with suffix into tmp is exempt",
			cmd:      "R=/private/tmp/scratch\nrm -rf \"$R/src\"",
			decision: "allow",
		},
		{
			name:     "braced variable into tmp is exempt",
			cmd:      "R=/tmp/probe\nrm -rf \"${R}/a\"",
			decision: "allow",
		},
		{
			name:     "variable pointing into a repo asks",
			cmd:      "R=/Users/me/repo\nrm -rf \"$R/src\"",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "reassignment uses the latest binding before the rm",
			cmd:      "R=/tmp/a\nR=/Users/me/repo\nrm -rf \"$R\"",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "assignment after the rm does not apply",
			cmd:      "rm -rf \"$R\"\nR=/tmp/a",
			decision: "ask",
			reason:   reasonGeneric,
		},

		// Only bindings the shell reaches unconditionally, in the shell that
		// runs the rm, may exempt a target.
		{
			name:     "assignment in a subshell does not persist",
			cmd:      `R=/Users/me/repo; (R=/tmp/probe); rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "assignment in a pipeline stage does not persist",
			cmd:      `R=/Users/me/repo; R=/tmp/probe | true; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "assignment in an if body may not run",
			cmd:      `R=/Users/me/repo; if true; then R=/tmp/probe; fi; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "assignment in a for body may not run",
			cmd:      `R=/Users/me/repo; for d in a; do R=/tmp/probe; done; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "assignment on the right of && may not run",
			cmd:      `R=/Users/me/repo; false && R=/tmp/probe; rm -rf "$R"`,
			decision: "deny",
			reason:   reasonChainVar,
		},
		{
			name:     "a command prefix binds only for that command",
			cmd:      `R=/Users/me/repo; R=/tmp/probe true; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "background assignment does not persist",
			cmd:      `R=/Users/me/repo; R=/tmp/probe & rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "assignment on the left of && does persist",
			cmd:      `R=/tmp/probe && rm -rf "$R"`,
			decision: "allow",
		},
		{
			name:     "assignment in a brace block does persist",
			cmd:      `{ R=/tmp/probe; }; rm -rf "$R"`,
			decision: "allow",
		},
		{
			name:     "an exported assignment does persist",
			cmd:      `export R=/tmp/probe; rm -rf "$R"`,
			decision: "allow",
		},
		{
			name:     "a declared assignment does persist",
			cmd:      `declare R=/tmp/probe; rm -rf "$R"`,
			decision: "allow",
		},
		{
			name:     "an assignment inside an && chain reaches the rm later in that chain",
			cmd:      `cd /x && R=/tmp/probe && rm -rf "$R"`,
			decision: "allow",
		},
		{
			name:     "an assignment inside an && chain does not outlive it",
			cmd:      `true && R=/tmp/probe; rm -rf "$R"`,
			decision: "deny",
			reason:   reasonChainVar,
		},
		{
			name:     "a target safe only if an earlier chain ran is denied with a rewrite hint",
			cmd:      `cd /x && S=/tmp/s && make; rm -rf "$S/dist"`,
			decision: "deny",
			reason:   reasonChainVar,
		},
		{
			name:     "a target unsafe even if the chain ran still asks",
			cmd:      `cd /x && S=/Users/me/repo && make; rm -rf "$S/dist"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a target unsafe for another reason still asks",
			cmd:      `cd /x && S=/tmp/s && make; rm -rf "$S/dist" /Users/me/repo`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "an assignment before || does not reach the rm after it",
			cmd:      `true && R=/tmp/probe || rm -rf "$R"`,
			decision: "deny",
			reason:   reasonChainVar,
		},
		{
			name:     "an assignment inside an if body applies later in that body",
			cmd:      `if true; then R=/tmp/probe; rm -rf "$R"; fi`,
			decision: "allow",
		},
		{
			name:     "an assignment in the then branch does not reach the else branch",
			cmd:      `if true; then R=/tmp/probe; else rm -rf "$R"; fi`,
			decision: "ask",
			reason:   reasonGeneric,
		},

		// A binding that may or may not have been replaced is unknown, so a
		// scratch value bound earlier must not survive a conditional rebinding.
		{
			name:     "a conditional rebinding on the right of && hides an earlier tmp binding",
			cmd:      `R=/tmp/probe; true && R=/Users/me/repo; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a rebinding in an if body hides an earlier tmp binding",
			cmd:      `R=/tmp/probe; if true; then R=/Users/me/repo; fi; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a rebinding in a loop body hides an earlier tmp binding after the loop",
			cmd:      `R=/tmp/probe; for d in a; do R=/Users/me/repo; done; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a rebinding later in a loop body reaches the rm on the next iteration",
			cmd:      `R=/tmp/probe; for d in a b; do rm -rf "$R"; R=/Users/me/repo; done`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a rebinding in the last pipeline stage persists under zsh",
			cmd:      `R=/tmp/probe; true | R=/Users/me/repo; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "read rebinds its operands",
			cmd:      `R=/tmp/probe; read R; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "unset drops the binding",
			cmd:      `R=/tmp/probe; unset R; rm -rf "/tmp$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "eval can rebind anything",
			cmd:      `R=/tmp/probe; eval "$X"; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "source can rebind anything",
			cmd:      `R=/tmp/probe; . ./env.sh; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a nameref is not a literal binding",
			cmd:      `declare -n R=coverage; coverage=/Users/me/repo; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a function can rebind a variable when it is called",
			cmd:      `f() { R=/Users/me/repo; }; R=/tmp/probe; f; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "an rm inside a function body cannot know the caller's bindings",
			cmd:      `R=/tmp/probe; f() { rm -rf "$R"; }; R=/Users/me/repo; f`,
			decision: "ask",
			reason:   reasonGeneric,
		},

		// Word splitting.
		{
			name:     "an unquoted value with spaces splits into several targets",
			cmd:      `R="/tmp/a /Users/me/repo"; rm -rf $R`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a quoted value with spaces is one target",
			cmd:      `R="/tmp/a /Users/me/repo"; rm -rf "$R"`,
			decision: "allow",
		},

		// for loops over literal lists.
		{
			name:     "a loop variable over tmp items is exempt",
			cmd:      `for d in /tmp/a /tmp/b; do rm -rf "$d/x"; done`,
			decision: "allow",
		},
		{
			name:     "every loop item must be exempt",
			cmd:      `for d in /tmp/a /Users/me/repo; do rm -rf "$d"; done`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "loop items resolve through earlier assignments",
			cmd:      `O=/tmp/s; for d in $O/a $O/b; do rm -rf $d/x; done`,
			decision: "allow",
		},
		{
			name:     "a body assignment built from the loop variable is exempt",
			cmd:      `O=/tmp/s; for c in a b; do D=$O/b-$c; rm -rf $D; mkdir -p $D; done`,
			decision: "allow",
		},
		{
			name:     "loop items split from an unquoted value fail closed",
			cmd:      `L="/tmp/a /Users/me/repo"; for d in $L; do rm -rf "$d"; done`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a loop over the positional parameters is unknown",
			cmd:      `for d; do rm -rf "/tmp/$d"; done`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "the loop variable is unknown after the loop",
			cmd:      `for d in /tmp/a; do :; done; rm -rf "$d"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "builtin export rebinds",
			cmd:      `R=/tmp/x; builtin export R=/Users/me/repo; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "command declare rebinds",
			cmd:      `R=/tmp/x; command declare R=/Users/me/repo; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "an assigning expansion rebinds",
			cmd:      `R=""; : ${R:=/Users/me/repo}; rm -rf /tmp/x $R`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "zsh print -v rebinds",
			cmd:      `R=/tmp/x; print -v R /Users/me/repo; rm -rf "$R"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a changed IFS makes unquoted splitting unknown",
			cmd:      `IFS=/; R=/tmp/x; rm -rf $R`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "brace expansion can climb out of tmp",
			cmd:      `rm -rf /tmp/{a,../Users/me}`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a brace list of names under tmp is exempt",
			cmd:      `S=/tmp/s; rm -rf $S/{uibuild,uiout,ready.json}`,
			decision: "allow",
		},
		{
			name:     "several brace lists under tmp are exempt",
			cmd:      `rm -rf /tmp/{a,b}/{c,d}`,
			decision: "allow",
		},
		{
			name:     "a nested brace list fails closed",
			cmd:      `rm -rf /tmp/{a,{b,../c}}`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "an unbalanced brace fails closed",
			cmd:      `rm -rf /tmp/{a,b`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "brace expansion can climb out of an artifact directory",
			cmd:      `rm -rf node_modules/{x,../..}/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "a while body assignment applies later in that body",
			cmd:      `while read -r l; do R=/tmp/probe; rm -rf "$R"; done`,
			decision: "allow",
		},

		{
			name:     "unknown variable fails closed",
			cmd:      `rm -rf "$UNSET/src"`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "command substitution fails closed",
			cmd:      "rm -rf \"$(git rev-parse --show-toplevel)\"",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "default-value expansion fails closed",
			cmd:      `rm -rf "${R:-/tmp/x}"`,
			decision: "ask",
			reason:   reasonGeneric,
		},

		// Scratchpad hint: same command creates paths beneath the targets.
		{
			name: "probe then cleanup outside tmp gets the scratchpad hint",
			cmd: "R=/Users/me/repo\n" +
				`mkdir -p "$R/src/Pricing/Domain" "$R/src/Deployment/Domain"` + "\n" +
				`cat > "$R/src/Pricing/Domain/Probe.php" <<'PHP'` + "\nx\nPHP\n" +
				`rm -rf "$R/src/Pricing" "$R/src/Deployment"`,
			decision: "ask",
			reason:   reasonSameCommand,
		},
		{
			name:     "redirect-created file gets the scratchpad hint",
			cmd:      "echo hi > /Users/me/repo/probe/a.txt\nrm -rf /Users/me/repo/probe",
			decision: "ask",
			reason:   reasonSameCommand,
		},
		{
			name:     "removal unrelated to created paths stays generic",
			cmd:      "mkdir -p /Users/me/repo/probe\nrm -rf /Users/me/repo/src",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "only one of two targets created keeps it generic",
			cmd:      "mkdir -p /Users/me/repo/probe/x\nrm -rf /Users/me/repo/probe /Users/me/repo/src",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "creation after the rm does not earn the hint",
			cmd:      "rm -rf /Users/me/repo/probe\nmkdir -p /Users/me/repo/probe/x",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "cp source is not treated as created",
			cmd:      "cp /Users/me/repo/src/a.txt /Users/me/other/b.txt\nrm -rf /Users/me/repo/src",
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "input redirect is not a creation",
			cmd:      "wc -l < /Users/me/repo/probe/a.txt\nrm -rf /Users/me/repo/probe",
			decision: "ask",
			reason:   reasonGeneric,
		},

		// Nesting: rm must still be found inside compound structures.
		{
			name:     "rm inside a subshell is caught",
			cmd:      `(cd /Users/me/repo && rm -rf src)`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "rm behind && is caught",
			cmd:      `true && rm -rf /Users/me/repo/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "long recursive flag is caught",
			cmd:      `rm --recursive --force /Users/me/repo/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "target after -- is a path not a flag",
			cmd:      `rm -rf -- /tmp/probe`,
			decision: "allow",
		},

		// Artifact directories.
		{
			name:     "symfony cache subdirectory is exempt",
			cmd:      `rm -rf var/cache/test`,
			decision: "allow",
		},
		{
			name:     "artifact directory itself is exempt",
			cmd:      `rm -rf node_modules`,
			decision: "allow",
		},
		{
			name:     "artifact directory nested in a monorepo is exempt",
			cmd:      `rm -rf apps/web/.next`,
			decision: "allow",
		},
		{
			name:     "leading dot-slash and glob are exempt",
			cmd:      `rm -rf ./var/cache/*`,
			decision: "allow",
		},
		{
			name:     "several artifact targets are exempt together",
			cmd:      `rm -rf .pytest_cache __pycache__ coverage`,
			decision: "allow",
		},
		{
			name:     "variable pointing at an artifact directory is exempt",
			cmd:      `R=var/cache; rm -rf "$R/test"`,
			decision: "allow",
		},
		{
			name:     "absolute system var cache still asks",
			cmd:      `rm -rf /var/cache`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "home-relative artifact path still asks",
			cmd:      `rm -rf ~/var/cache`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "dotdot escape from an artifact directory still asks",
			cmd:      `rm -rf node_modules/../src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "var without cache still asks",
			cmd:      `rm -rf var`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "generic output names still ask",
			cmd:      `rm -rf dist build out target vendor`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "one non-artifact target among artifacts still asks",
			cmd:      `rm -rf node_modules src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "artifact-suffixed name is not an artifact directory",
			cmd:      `rm -rf node_modules_backup`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "cd into a repo then clear its cache is exempt",
			cmd:      `(cd /Users/me/project && rm -rf var/cache/test && vendor/bin/phpunit)`,
			decision: "allow",
		},

		// A directory `mktemp -d` just made.
		{
			name:     "a fresh mktemp directory is exempt",
			cmd:      `d=$(mktemp -d); echo hi >"$d/log"; rm -rf "$d"`,
			decision: "allow",
		},
		{
			name:     "a quoted mktemp substitution is exempt",
			cmd:      `d="$(mktemp -d)"; rm -rf "$d"`,
			decision: "allow",
		},
		{
			name: "a server probe cleaning up its mktemp directory is exempt",
			cmd: `b=.build/us; d=$(mktemp -d); $b serve --data "$d" >"$d/log" 2>&1 & pid=$!; ` +
				`for i in $(seq 1 50); do curl -s http://127.0.0.1:45783/ && break; done; ` +
				`kill $pid; wait $pid 2>/dev/null; tail -3 "$d/log"; rm -rf "$d"`,
			decision: "allow",
		},
		{
			name:     "an unquoted mktemp directory is denied with the quoting rewrite",
			cmd:      `d=$(mktemp -d); echo 22 > $d/.nvmrc; (cd $d && node --version); rm -rf $d`,
			decision: "deny",
			reason:   reasonUnquotedTemp,
		},
		{
			name:     "an unquoted path below a mktemp directory still asks",
			cmd:      `d=$(mktemp -d); rm -rf $d/x`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "an unquoted mktemp directory beside another target still asks",
			cmd:      `d=$(mktemp -d); rm -rf $d /home/me/src`,
			decision: "ask",
			reason:   reasonGeneric,
		},
		{
			name:     "an unquoted mktemp directory with a redefined mktemp still asks",
			cmd:      `mktemp() { echo /; }; d=$(mktemp -d); rm -rf $d`,
			decision: "ask",
		},
		{
			name:     "a path below a mktemp directory asks, since a failed mktemp leaves it at the root",
			cmd:      `d=$(mktemp -d); rm -rf "$d/x"`,
			decision: "ask",
		},
		{
			name:     "climbing out of a mktemp directory asks",
			cmd:      `d=$(mktemp -d); rm -rf "$d/.."`,
			decision: "ask",
		},
		{
			name:     "an unquoted mktemp directory may word-split and is denied with the rewrite",
			cmd:      `d=$(mktemp -d); rm -rf $d`,
			decision: "deny",
			reason:   reasonUnquotedTemp,
		},
		{
			name:     "a mktemp variable rebound before the rm asks",
			cmd:      `d=$(mktemp -d); d=/home/me; rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "mktemp with other arguments asks",
			cmd:      `d=$(mktemp -d /home/me/x); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a mktemp dry run asks",
			cmd:      `d=$(mktemp -u); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "mktemp with a redirect asks",
			cmd:      `d=$(mktemp -d 2>/dev/null); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a mktemp value with a suffix asks",
			cmd:      `d=$(mktemp -d)/sub; rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a cd into a mktemp directory leaves relative targets unknown",
			cmd:      `d=$(mktemp -d); cd "$d" && rm -rf x`,
			decision: "ask",
		},

		// A mktemp the command may have replaced.
		{
			name:     "a mktemp function makes the substitution unknown",
			cmd:      `mktemp() { echo /home/me; }; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a mktemp function declared with the keyword makes the substitution unknown",
			cmd:      `function mktemp { echo /home/me; }; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a PATH change makes the substitution unknown",
			cmd:      `PATH=/home/me/bin:$PATH; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "an exported PATH makes the substitution unknown",
			cmd:      `export PATH=/home/me/bin; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a zsh path array change makes the substitution unknown",
			cmd:      `path=(/home/me/bin $path); d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a zsh functions entry makes the substitution unknown",
			cmd:      `functions[mktemp]='echo /home/me'; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a hashed command path makes the substitution unknown",
			cmd:      `hash -p /bin/echo mktemp; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "an alias makes the substitution unknown",
			cmd:      "alias mktemp='echo /home/me'\nd=$(mktemp -d); rm -rf \"$d\"",
			decision: "ask",
		},
		{
			name:     "an eval makes the substitution unknown",
			cmd:      `eval "$X"; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a nameref write makes the variable it names unknown",
			cmd:      `d=/tmp/x; declare -n r=d; r=/home/me; rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "a let assignment makes the variable unknown",
			cmd:      `d=/tmp/x; let d=0; rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "an arithmetic assignment makes the variable unknown",
			cmd:      `d=/tmp/x; (( d = 1 )); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "an arithmetic increment makes the variable unknown",
			cmd:      `d=/tmp/x; (( d++ )); rm -rf "$d"`,
			decision: "ask",
		},
		{
			name:     "arithmetic on another variable leaves the target known",
			cmd:      `d=/tmp/x; for ((i=0; i<3; i++)); do :; done; rm -rf "$d"`,
			decision: "allow",
		},
		{
			name:     "a nameref makes the substitution unknown",
			cmd:      `declare -n p=PATH; p=/home/me/bin; d=$(mktemp -d); rm -rf "$d"`,
			decision: "ask",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluate(tc.cmd)
			if name := got.Decision.String(); name != tc.decision {
				t.Fatalf("decision = %q, want %q (reason: %s)", name, tc.decision, got.Reason)
			}
			if tc.reason != "" && got.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", got.Reason, tc.reason)
			}
		})
	}
}

// TestDoublingVariablesStayCheap pins that a binding is resolved once, however
// often it is looked up: a chain of variables that each double the one before
// would otherwise cost 2^n lookups and stall the hook.
func TestDoublingVariablesStayCheap(t *testing.T) {
	cmd := "V0=''"
	for i := 1; i <= 40; i++ {
		cmd += fmt.Sprintf("; V%d=$V%d$V%d", i, i-1, i-1)
	}
	cmd += `; rm -rf "/tmp/x$V40"`
	done := make(chan hook.Verdict, 1)
	go func() { done <- evaluate(cmd) }()
	select {
	case got := <-done:
		if got.Decision != hook.Allow {
			t.Fatalf("decision = %q, want allow", got.Decision)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resolving 40 doubling variables took over 5s")
	}
}

// TestDoublingValuesStayCheap is the same for the values themselves: each
// twice as long as the last, the fortieth would be a terabyte. A value longer
// than any path is not worked out, and the rm it reaches is not placed.
func TestDoublingValuesStayCheap(t *testing.T) {
	cmd := "V0=a"
	for i := 1; i <= 40; i++ {
		cmd += fmt.Sprintf("; V%d=$V%d$V%d", i, i-1, i-1)
	}
	cmd += `; rm -rf "/tmp/x$V40"`
	done := make(chan hook.Verdict, 1)
	go func() { done <- evaluate(cmd) }()
	select {
	case got := <-done:
		if got.Decision != hook.Ask {
			t.Fatalf("decision = %q, want ask", got.Decision)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resolving 40 doubling values took over 5s")
	}
}

// TestNonBashIsIgnored pins that a payload from another tool is not a shell
// command, even when it has a command field.
func TestNonBashIsIgnored(t *testing.T) {
	got := Check(hook.NewRequest("Read", "", "", "rm -rf /repo/src"))
	if got.Decision != hook.Allow {
		t.Fatalf("Read payload = %q, want allow", got.Decision)
	}
}

// allowedRoot is the configured root the tests below run against. Package
// config has already validated the roots a rule sees, so these are given in the
// absolute, cleaned form it produces.
const allowedRoot = "/home/tester/dev/app"

func evaluateIn(cwd, cmd string) hook.Verdict {
	req := hook.NewRequest("Bash", "", "", cmd)
	req.Cwd = cwd
	req.Config = config.Config{AllowedRmRoots: []string{allowedRoot}}
	return Check(req)
}

// TestHomeExpansion pins that $HOME and a leading ~ resolve to the hook's own
// home directory when the command never binds HOME, and through the binding
// when it does.
func TestHomeExpansion(t *testing.T) {
	t.Setenv("HOME", "/home/tester")
	cases := []struct {
		name     string
		cmd      string
		decision string
	}{
		{"tilde below the root", `rm -rf ~/dev/app/backend/tmp`, "allow"},
		{"bare tilde below the root", `rm -rf ~/dev/app/x ~/dev/app/y`, "allow"},
		{"$HOME below the root", `rm -rf $HOME/dev/app/backend/tmp`, "allow"},
		{"quoted $HOME below the root", `rm -rf "$HOME/dev/app/x"`, "allow"},
		{"variable built on $HOME", `R=$HOME/dev/app/x; rm -rf $R/y`, "allow"},
		{"variable built on tilde", `R=~/dev/app/x; rm -rf $R/y`, "allow"},
		{"climbing within the root", `RS=$HOME/dev/app/x/s; R=$RS/..; rm -rf $R/a $R/b`, "allow"},

		{"the root itself through tilde", `rm -rf ~/dev/app`, "ask"},
		{"outside the root through tilde", `rm -rf ~/dev`, "ask"},
		{"the home directory", `rm -rf ~`, "ask"},
		{"the home directory through $HOME", `rm -rf $HOME`, "ask"},
		{"HOME reassigned before tilde", `HOME=/srv; rm -rf ~/dev/app/x`, "ask"},
		{"HOME exported before $HOME", `export HOME=/srv; rm -rf $HOME/dev/app/x`, "ask"},
		{"HOME maybe reassigned", `if [ -n "$X" ]; then HOME=/srv; fi; rm -rf $HOME/dev/app/x`, "ask"},
		{"HOME read", `read HOME; rm -rf ~/dev/app/x`, "ask"},
		{"HOME unset", `unset HOME; rm -rf $HOME/dev/app/x`, "ask"},
		{"HOME as a loop variable", `for HOME in /srv; do rm -rf ~/dev/app/x; done`, "ask"},

		// Rebinds the resolver does not model must still keep the fallback off.
		{"quoted export of HOME", `export "HOME=/srv"; rm -rf ~/dev/app/x`, "ask"},
		{"quoted declare of HOME", `declare "HOME=/srv"; rm -rf "$HOME/dev/app/x"`, "ask"},
		{"partly quoted export of HOME", `export HOME"=/srv"; rm -rf ~/dev/app/x`, "ask"},
		{"quoted typeset name", `typeset 'HOME'=/srv; rm -rf ~/dev/app/x`, "ask"},
		{"trap action", `trap 'HOME=/srv' DEBUG; rm -rf ~/dev/app/x`, "ask"},
		{"trap action from a variable", `trap "$C" DEBUG; rm -rf ~/dev/app/x`, "ask"},
		{"zsh print -v attached", `print -vHOME /srv; rm -rf ~/dev/app/x`, "ask"},
		{"printf -v attached", `printf -vHOME /srv; rm -rf ~/dev/app/x`, "ask"},
		{"read -a attached", `read -aHOME <<< /srv; rm -rf ~/dev/app/x`, "ask"},
		{"zstyle -s", `zstyle :x y /srv; zstyle -s :x y HOME; rm -rf ~/dev/app/x`, "ask"},
		{"zformat", `zformat -f HOME /srv; rm -rf ~/dev/app/x`, "ask"},
		{"variable command word", `E=export; $E HOME=/srv; rm -rf ~/dev/app/x`, "ask"},
		{"variable command word with a built name", `E=export; N=HO; $E "${N}ME=/srv"; rm -rf ~/dev/app/x`, "ask"},
		{"printf -v to a variable name", `N=HO; printf -v "${N}ME" /srv; rm -rf ~/dev/app/x`, "ask"},
		{"declare from a variable", `declare "$X"; rm -rf ~/dev/app/x`, "ask"},
		{"indirect assignment", `n=HOME; : "${!n:=/srv}"; rm -rf ~/dev/app/x`, "ask"},
		{"bash function substitution", `${ HOME=/srv; }; rm -rf ~/dev/app/x`, "ask"},
		{"fd variable redirect", `exec {HOME}>/dev/null; rm -rf ~/dev/app/x`, "ask"},
		{"zsh typeset padding", `typeset -L3 HOME; rm -rf $HOME/dev/app/x`, "ask"},
		{"bash keeps a tilde before quotes literal", `rm -rf ~"/dev/app/x"`, "ask"},
		{"bash keeps a tilde before an expansion literal", `X=/dev/app/x; rm -rf ~$X`, "ask"},
		{"HOME bound inside a function body", `f() { rm -rf ~/dev/app/x; }; HOME=/srv; f`, "ask"},
		{"another user's home", `rm -rf ~tester/dev/app/x`, "ask"},
		{"quoted tilde is a literal directory", `rm -rf "~/dev/app/x"`, "ask"},
		{"escaped tilde is a literal directory", `rm -rf \~/dev/app/x`, "ask"},
		{"tilde inside a word is literal", `rm -rf x~/dev/app/x`, "ask"},
		{"HOME through eval", `eval "$X"; rm -rf ~/dev/app/x`, "ask"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluateIn("/elsewhere", tc.cmd); got.Decision.String() != tc.decision {
				t.Errorf("Check(%q) = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.decision)
			}
		})
	}

	t.Run("a nested script may inherit another HOME", func(t *testing.T) {
		// `HOME=/srv bash -c '...'`: the inner script is checked on its own.
		req := hook.NewRequest("Bash", "", "", `rm -rf ~/dev/app/x`)
		req.Cwd = "/elsewhere"
		req.Config = config.Config{AllowedRmRoots: []string{allowedRoot}}
		req.Origin = hook.Nested
		if got := Check(req); got.Decision != hook.Ask {
			t.Errorf("nested tilde = %s, want ask", got.Decision)
		}
	})

	t.Run("no home directory", func(t *testing.T) {
		t.Setenv("HOME", "")
		if got := evaluateIn("/elsewhere", `rm -rf $HOME/home/tester/dev/app/x`); got.Decision != hook.Ask {
			t.Errorf("empty HOME = %s, want ask", got.Decision)
		}
	})
}

// TestAllowedRoots covers the machine-local exemption: a recursive rm below a
// configured root runs unprompted, and everything the resolver cannot place
// below one still asks.
func TestAllowedRoots(t *testing.T) {
	cases := []struct {
		name     string
		cwd      string
		cmd      string
		decision string
		reason   string
	}{
		{
			name:     "absolute target below the root is exempt",
			cwd:      "/elsewhere",
			cmd:      `rm -rf /home/tester/dev/app/backend/tmp`,
			decision: "allow",
		},
		{
			name:     "zsh head modifier climbs to the root itself",
			cwd:      "/elsewhere",
			cmd:      `B=/home/tester/dev/app/backend; rm -rf "$B:h"`,
			decision: "ask",
		},
		{
			name:     "zsh subscript slices the value down to the root",
			cwd:      "/elsewhere",
			cmd:      `B=/home/tester/dev/app/backend; rm -rf "$B[1,20]"`,
			decision: "ask",
		},
		{
			name:     "a braced variable takes no zsh subscript",
			cwd:      "/elsewhere",
			cmd:      `B=/home/tester/dev/app/backend; rm -rf "${B}:h"`,
			decision: "allow",
		},
		{
			name:     "ANSI-C quoting spells a climb out of the root",
			cwd:      "/home/tester/dev/app/a/b",
			cmd:      `rm -rf $'\x2e\x2e/\x2e\x2e/\x2e\x2e/\x2e\x2e/elsewhere'`,
			decision: "ask",
		},
		{
			name:     "cd behind repeat moves the shell out of the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `repeat 1 cd /home/tester; rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "cd in a DEBUG trap moves the shell out of the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `trap 'cd /home/tester' DEBUG; rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "a trap rebinds the target's variable",
			cwd:      "/elsewhere",
			cmd:      `trap 'B=/home/tester' DEBUG; B=/home/tester/dev/app/backend; rm -rf "$B/docs"`,
			decision: "ask",
		},
		{
			name:     "an EXIT trap runs after everything else",
			cwd:      "/elsewhere",
			cmd:      `B=/home/tester/dev/app/backend; trap 'echo done' EXIT; rm -rf "$B/docs"`,
			decision: "allow",
		},
		{
			name:     "cd in a variable moves the shell out of the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `X=cd; $X /home/tester; rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "a program run by path cannot move the shell",
			cwd:      "/home/tester/dev/app",
			cmd:      `"$BIN/tool" build; rm -rf build/out`,
			decision: "allow",
		},
		// A find that removes everything it comes across is a recursive rm
		// of the places it searches (see shellast.FindRemoves).
		{
			name:     "find removing what it finds outside the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `find /home/tester/Documents -name '*.orig' -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find removing what it finds below the root",
			cwd:      "/elsewhere",
			cmd:      `find /home/tester/dev/app/build -name '*.orig' -exec rm -rf {} +`,
			decision: "allow",
		},
		{
			name:     "find removing what it finds in scratch",
			cwd:      "/elsewhere",
			cmd:      `find /tmp/build-x -name node_modules -exec rm -rf {} +`,
			decision: "allow",
		},
		{
			name:     "find in the directory it runs in, below the root",
			cwd:      "/home/tester/dev/app/web",
			cmd:      `find . -name node_modules -exec rm -rf {} +`,
			decision: "allow",
		},
		{
			name:     "find in the root itself is the root's rm",
			cwd:      "/home/tester/dev/app",
			cmd:      `find . -name node_modules -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find with no place, outside the root",
			cwd:      "/elsewhere",
			cmd:      `find -name node_modules -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find after a cd that succeeded",
			cwd:      "/elsewhere",
			cmd:      `cd /tmp/build-x && find . -mindepth 1 ! -name keep.log -exec rm -rf {} + && ls`,
			decision: "allow",
		},
		{
			name:     "find after a cd that may have failed",
			cwd:      "/elsewhere",
			cmd:      `cd /tmp/build-x; find . -mindepth 1 -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find in a variable the command sets",
			cwd:      "/elsewhere",
			cmd:      `D=/tmp/build-x; find "$D" -name '*.tmp' -exec rm -rf {} +`,
			decision: "allow",
		},
		{
			name:     "find in a variable the command does not set",
			cwd:      "/home/tester/dev/app",
			cmd:      `find "$D" -name '*.tmp' -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find with one place outside the root",
			cwd:      "/elsewhere",
			cmd:      `find /tmp/build-x /home/tester/Documents -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find -delete of everything outside the root",
			cwd:      "/elsewhere",
			cmd:      `find /home/tester/Documents -delete`,
			decision: "ask",
		},
		{
			name:     "find -delete of everything in scratch",
			cwd:      "/elsewhere",
			cmd:      `find /tmp/build-x -mindepth 1 -delete`,
			decision: "allow",
		},
		{
			name:     "find -delete of chosen files outside the root",
			cwd:      "/elsewhere",
			cmd:      `find /home/tester/Documents -name '*.pyc' -delete`,
			decision: "ask",
		},
		{
			name:     "find -delete of chosen files below the root",
			cwd:      "/home/tester/dev/app/web",
			cmd:      `find . -name '*.pyc' -delete`,
			decision: "allow",
		},
		{
			name:     "find running a plain rm outside the root",
			cwd:      "/elsewhere",
			cmd:      `find /home/tester/Documents -name '*.log' -exec rm -f {} +`,
			decision: "ask",
		},
		{
			name:     "find running a plain rm in scratch",
			cwd:      "/elsewhere",
			cmd:      `find /tmp/build-x -name '*.log' -exec rm -f {} +`,
			decision: "allow",
		},
		{
			name:     "find with its options ended by --",
			cwd:      "/home/tester/dev/app/web",
			cmd:      `find -- /home/tester/Documents -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find with bundled options",
			cwd:      "/home/tester/dev/app/web",
			cmd:      `find -Ls /home/tester/Documents -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find with a place given by -f",
			cwd:      "/home/tester/dev/app/web",
			cmd:      `find -f /home/tester/Documents . -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find -delete with its options ended by --",
			cwd:      "/elsewhere",
			cmd:      `find -- /home/tester/Documents -delete`,
			decision: "ask",
		},
		{
			name:     "find with its places read from a file",
			cwd:      "/home/tester/dev/app/web",
			cmd:      `find -files0-from list -exec rm -rf {} +`,
			decision: "ask",
		},
		{
			name:     "find behind a wrapper",
			cwd:      "/elsewhere",
			cmd:      `sudo find /home/tester/Documents -exec rm -rf {} +`,
			decision: "ask",
		},
		// zsh reads `*(...)` as a glob with qualifiers, and the e and +
		// qualifiers run code in the shell itself.
		{
			name:     "a glob qualifier that runs cd moves the shell out of the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `: *(e:'cd /home/tester':); rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "a glob qualifier that calls a function may move the shell",
			cwd:      "/home/tester/dev/app",
			cmd:      `ls *(+go); rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "a glob qualifier after the rm changes nothing for it",
			cwd:      "/home/tester/dev/app",
			cmd:      `rm -rf build/out; ls *(om[1])`,
			decision: "allow",
		},
		{
			name:     "env -S can change directory",
			cwd:      "/home/tester/dev/app",
			cmd:      `env -S '-C /home/tester' rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "a sudo login shell starts in another home",
			cwd:      "/home/tester/dev/app",
			cmd:      `sudo -i rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "cd behind noglob moves the shell out of the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `noglob cd /home/tester; rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "cd behind a function named like a wrapper may move the shell",
			cwd:      "/home/tester/dev/app",
			cmd:      `env() { "$@"; }; env cd /home/tester; rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "pushd behind a function named like a wrapper may move the shell",
			cwd:      "/home/tester/dev/app",
			cmd:      `(nohup() { "$@"; }; nohup pushd /home/tester; rm -rf Documents)`,
			decision: "ask",
		},
		{
			name:     "relative target resolves against the cwd",
			cwd:      "/home/tester/dev/app/backend",
			cmd:      `rm -rf build/artifacts`,
			decision: "allow",
		},
		{
			name:     "target through a variable is exempt",
			cwd:      "/elsewhere",
			cmd:      "B=/home/tester/dev/app/backend\nrm -rf $B/docs",
			decision: "allow",
		},
		{
			name:     "every target must be below a root",
			cwd:      "/home/tester/dev/app",
			cmd:      `rm -rf backend/tmp /etc/hosts`,
			decision: "ask",
		},
		{
			name:     "the root itself still asks",
			cwd:      "/elsewhere",
			cmd:      `rm -rf /home/tester/dev/app`,
			decision: "ask",
		},
		{
			name:     "a sibling sharing the root's prefix is not below it",
			cwd:      "/elsewhere",
			cmd:      `rm -rf /home/tester/dev/app-old/src`,
			decision: "ask",
		},
		{
			name:     "climbing out of the root is not below it",
			cwd:      "/home/tester/dev/app",
			cmd:      `rm -rf backend/../../other/src`,
			decision: "ask",
		},
		{
			name:     "a relative target with no cwd cannot be placed",
			cwd:      "",
			cmd:      `rm -rf backend/tmp`,
			decision: "ask",
		},
		{
			name:     "an unresolvable target is never exempt",
			cwd:      "/home/tester/dev/app",
			cmd:      `rm -rf "$(cat target)"`,
			decision: "ask",
		},
		{
			name:     "a non-recursive rm below a root was never asked about",
			cwd:      "/home/tester/dev/app",
			cmd:      `rm backend/tmp`,
			decision: "allow",
		},
		{
			name:     "brace expansion is not modelled",
			cwd:      "/elsewhere",
			cmd:      `rm -rf /home/tester/dev/app/backend/{tmp,..}`,
			decision: "ask",
		},

		// A cd moves where a relative target lands.
		{
			name:     "a cd out of the root moves relative targets with it",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd /home/tester && rm -rf dev`,
			decision: "ask",
		},
		{
			name:     "a cd in an earlier statement still moves relative targets",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd /home/tester; rm -rf dev`,
			decision: "ask",
		},
		{
			name:     "a cd into the root places relative targets there",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/backend && rm -rf build`,
			decision: "allow",
		},
		{
			name:     "a dot-relative cd is followed",
			cwd:      "/home/tester/dev/app/backend",
			cmd:      `cd .. && rm -rf frontend/x`,
			decision: "allow",
		},
		{
			name:     "a dot-relative cd can leave the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd .. && rm -rf other/x`,
			decision: "ask",
		},
		{
			name:     "a bare relative cd may follow CDPATH and is unknown",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd src && rm -rf x`,
			decision: "ask",
		},
		{
			name:     "a cd through a variable is followed",
			cwd:      "/elsewhere",
			cmd:      `W=/home/tester/dev/app/wt; cd "$W" && rm -rf x`,
			decision: "allow",
		},
		{
			name:     "a cd in a subshell does not move the rm after it",
			cwd:      "/elsewhere",
			cmd:      `(cd /home/tester/dev/app); rm -rf x`,
			decision: "ask",
		},
		{
			name:     "a conditional cd leaves the directory unknown",
			cwd:      "/home/tester/dev/app",
			cmd:      `test -d x && cd /home/tester; rm -rf dev`,
			decision: "ask",
		},
		{
			name:     "a function that cds leaves the directory unknown",
			cwd:      "/home/tester/dev/app",
			cmd:      `f() { cd /home/tester; }; f; rm -rf dev`,
			decision: "ask",
		},
		{
			name:     "a computed cd leaves the directory unknown",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd "$(mktemp -d)" && rm -rf x`,
			decision: "ask",
		},
		{
			name:     "a bare cd goes home",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd && rm -rf dev`,
			decision: "ask",
		},
		{
			name:     "env -C changes the directory too",
			cwd:      "/home/tester/dev/app",
			cmd:      `env -C /home/tester rm -rf dev`,
			decision: "ask",
		},
		{
			name:     "a cd that may fail leaves the start directory possible",
			cwd:      "/home/tester",
			cmd:      `cd /home/tester/dev/app/missing; rm -rf build`,
			decision: "ask",
		},
		{
			name:     "a cd heading a chain may have failed past the chain",
			cwd:      "/home/tester",
			cmd:      `cd /home/tester/dev/app && make; rm -rf build`,
			decision: "deny",
		},
		{
			name:     "a cd in an if condition may have failed",
			cwd:      "/home/tester",
			cmd:      `if cd /home/tester/dev/app; then :; fi; rm -rf build`,
			decision: "ask",
		},
		{
			name:     "a cd that may fail is fine when both directories are below the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd /home/tester/dev/app/wt; rm -rf build`,
			decision: "allow",
		},
		{
			name:     "a brace in a cd target is unknown",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd /home/tester/dev/app/{x,y} && rm -rf build`,
			decision: "ask",
		},
		{
			name:     "an attached env -C value moves the rm",
			cwd:      "/home/tester/dev/app",
			cmd:      `env -C/ rm -rf home`,
			decision: "ask",
		},
		{
			name:     "an attached sudo -D value moves the rm",
			cwd:      "/home/tester/dev/app",
			cmd:      `sudo -D/ rm -rf home`,
			decision: "ask",
		},
		{
			name:     "sudo --chdir does not hide the rm",
			cwd:      "/home/tester/dev/app",
			cmd:      `sudo --chdir / rm -rf home`,
			decision: "ask",
		},
		{
			name:     "a cd then a loop over relative items below the root is exempt",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/wt && for d in a/b c/d; do test -d $d && rm -r $d/testdata; done`,
			decision: "allow",
		},

		// A cd into /tmp places relative targets there.
		{
			name:     "relative targets after a cd into a tmp scratchpad are exempt",
			cwd:      "/home/tester/other",
			cmd:      `S=/tmp/claude/scratchpad/binsize; cd $S && (diff -ru a b > k.patch; true) && wc -l k.patch && rm -rf proto proto.full && ls`,
			decision: "allow",
		},
		{
			name:     "a relative target climbing out of tmp still asks",
			cwd:      "/home/tester/other",
			cmd:      `cd /tmp/x && rm -rf ../../home/tester`,
			decision: "ask",
		},
		{
			name:     "a cd into tmp that may have failed leaves the start directory possible",
			cwd:      "/home/tester/other",
			cmd:      `cd /tmp/x; rm -rf proto`,
			decision: "ask",
		},
		// Past a cd that may have failed, each directory the rm may run in
		// places the target on its own: under /tmp from one, below the root
		// from the other.
		{
			name:     "a cd into tmp that may have failed from below the root is exempt",
			cwd:      "/home/tester/dev/app/x",
			cmd:      `cd /tmp/x; rm -rf proto`,
			decision: "allow",
		},
		{
			name:     "a cd into tmp heading a chain is exempt from below the root",
			cwd:      "/home/tester/dev/app",
			cmd:      `cd /tmp/x && make; rm -rf build`,
			decision: "allow",
		},
		{
			name:     "a cd into tmp that may have failed from the root's parent reaches the root",
			cwd:      "/home/tester/dev",
			cmd:      `cd /tmp/x; rm -rf app`,
			decision: "ask",
		},
		{
			name:     "a climb after a cd into tmp that may have failed asks",
			cwd:      "/home/tester/dev/app/x",
			cmd:      `cd /tmp/link; rm -rf ../proj`,
			decision: "ask",
		},
		{
			name:     "a relative target from a tmp cwd is exempt",
			cwd:      "/tmp/claude/scratchpad",
			cmd:      `rm -rf proto`,
			decision: "allow",
		},

		// A `..` resolves against the physical directory, which a symlink under
		// /tmp can put anywhere.
		{
			name:     "a relative target climbing through a tmp symlink asks",
			cwd:      "/tmp/x",
			cmd:      `rm -rf link/../proj`,
			decision: "ask",
		},
		{
			name:     "a relative target climbing from a tmp cwd asks",
			cwd:      "/tmp/link",
			cmd:      `rm -rf ../victim`,
			decision: "ask",
		},
		{
			name:     "a relative target climbing after a cd into tmp asks",
			cwd:      "/home/tester/other",
			cmd:      `cd /tmp/link && rm -rf ../proj`,
			decision: "ask",
		},
		{
			name:     "a physical cd climbing through tmp asks",
			cwd:      "/home/tester/other",
			cmd:      `cd -P /tmp/link/.. && rm -rf proj`,
			decision: "ask",
		},
		{
			name:     "a dot-relative physical cd from tmp asks",
			cwd:      "/home/tester/other",
			cmd:      `cd /tmp/link && cd -P .. && rm -rf proj`,
			decision: "ask",
		},

		// A cd the command may have replaced.
		{
			name:     "a cd function makes the directory unknown",
			cwd:      "/home/tester/other",
			cmd:      `cd() { :; }; cd /tmp/x && rm -rf proj`,
			decision: "ask",
		},
		{
			name:     "an alias makes the directory unknown",
			cwd:      "/home/tester/other",
			cmd:      "alias g='cd /home/tester'\ncd /tmp/x && g && rm -rf proj",
			decision: "ask",
		},
		{
			name:     "an alias between the cd and the rm makes the directory unknown",
			cwd:      "/home/tester/other",
			cmd:      "cd /tmp/x && alias g='cd /home/tester'\ng && rm -rf proj",
			decision: "ask",
		},
		// A source before the rm makes the directory unknown; when moving the
		// rm ahead of it would make the rm exempt, the denial says so.
		{
			name:     "a source before the rm is denied with the rewrite",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/wt && . ./env.sh && rm -rf build`,
			decision: "deny",
			reason:   reasonSourceFirst,
		},
		{
			name:     "two sources before the rm are denied with the rewrite",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/wt && source ./globs.sh && . ./env.sh && rm -rf .scratch/pw-gate && make`,
			decision: "deny",
			reason:   reasonSourceFirst,
		},
		{
			name:     "a target through a variable the script may set gets no rewrite",
			cwd:      "/elsewhere",
			cmd:      `S=/home/tester/dev/app/wt; cd "$S" && . ./env.sh && rm -rf "$S/out"`,
			decision: "ask",
		},
		{
			name:     "a target the rewrite would not exempt gets no rewrite",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester && . ./env.sh && rm -rf Documents`,
			decision: "ask",
		},
		{
			name:     "eval before the rm gets no rewrite",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/wt && eval "$X" && rm -rf build`,
			decision: "ask",
		},
		{
			name:     "a source in a loop around the rm gets no rewrite",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/wt && for i in 1 2; do rm -rf build; . ./env.sh; done`,
			decision: "ask",
		},
		{
			name:     "a source after the rm cannot have redefined the cd before it",
			cwd:      "/elsewhere",
			cmd:      `cd /home/tester/dev/app/wt && rm -rf build && . ./env.sh && make`,
			decision: "allow",
		},
		// zsh's repeat runs a whole && list, or a { } block, again; the
		// parser reads it as a wrapper around one command.
		{
			name:     "a cd redefined after the rm in a repeated list reaches the next pass",
			cwd:      "/home/tester/other",
			cmd:      `repeat 2 true && cd /tmp/x && rm -rf proj && cd() { builtin cd /home/tester; }`,
			decision: "ask",
		},
		{
			name:     "a repeated relative cd climbs out of the root",
			cwd:      "/home/tester/dev/app/a/b",
			cmd:      `repeat 5 true && cd .. && rm -rf tester`,
			decision: "ask",
		},
		{
			name:     "a cd inside a repeated brace block is not missed",
			cwd:      "/tmp/s",
			cmd:      `repeat 1 { cd /home/tester; true }; rm -rf proj`,
			decision: "ask",
		},
		{
			name:     "a cd defined through an assigning expansion makes the directory unknown",
			cwd:      "/home/tester/other",
			cmd:      `: ${functions[cd]:=builtin cd /home/tester}; cd /tmp/x && rm -rf proj`,
			decision: "ask",
		},
		{
			name:     "a function defined through an assigning expansion may change directory",
			cwd:      "/tmp/s",
			cmd:      `: ${functions[g]:=builtin cd /home/tester}; g && rm -rf proj`,
			decision: "ask",
		},
		{
			name:     "a disabled cd builtin makes the directory unknown",
			cwd:      "/home/tester/other",
			cmd:      `disable cd; cd /tmp/x && rm -rf proj`,
			decision: "ask",
		},
		{
			name:     "a cd redefined later in a loop body reaches the next pass",
			cwd:      "/home/tester/other",
			cmd:      `for i in 1 2; do cd /tmp/x && rm -rf proj; cd() { builtin cd /home/tester; }; done`,
			decision: "ask",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluateIn(tc.cwd, tc.cmd)
			if name := got.Decision.String(); name != tc.decision {
				t.Fatalf("decision = %q, want %q (reason: %s)", name, tc.decision, got.Reason)
			}
			if tc.reason != "" && got.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", got.Reason, tc.reason)
			}
		})
	}
}

// TestRelayFunctions covers a function whose "$@" runs its caller's command.
// On its own that word could be cd or eval, and everything after it is
// unknown. It is trusted only when the function does nothing else to its
// arguments, every use of its name is a call the guard can see, and each call
// hands it a program. Each case removes a relative path, which is exempt only
// while the shell is known to be in the root.
func TestRelayFunctions(t *testing.T) {
	const (
		root  = "/home/tester/dev/app"
		retry = `try() { local n=0; until "$@"; do n=$((n+1)); [ $n -ge 5 ] && return 1; perl -e 'select(undef,undef,undef,2)'; done; }`
		rm    = `; rm -rf build/out`
	)
	cases := []struct {
		name     string
		cmd      string
		decision string
	}{
		{"a retry helper handed git", retry + `; try git fetch origin` + rm, "allow"},
		{"handed two programs", `try() { "$@"; }; try git fetch; try pnpm install` + rm, "allow"},
		{"handed a program by path", `try() { "$@"; }; try ./scripts/build.sh --fast` + rm, "allow"},
		{"handed a program behind env", `try() { "$@"; }; try env CI=1 pnpm test` + rm, "allow"},
		{"redirecting what it runs", `try() { "$@" 2>/dev/null; }; try git fetch` + rm, "allow"},
		{"called in a pipeline and a chain", `try() { "$@"; }; try git fetch 2>&1 | tail -1 && try git status` + rm, "allow"},

		{"handed cd", `try() { "$@"; }; try cd /home/tester` + rm, "ask"},
		{"handed cd behind builtin", `try() { "$@"; }; try builtin cd /home/tester` + rm, "ask"},
		{"handed eval", `try() { "$@"; }; try eval 'cd /home/tester'` + rm, "ask"},
		{"handed set, which changes what it runs next", `try() { "$@"; "$@"; }; try set -- cd /home/tester` + rm, "ask"},
		{"handed a command the guard does not know", `try() { "$@"; }; try frobnicate` + rm, "ask"},
		{"handed a command in a variable", `try() { "$@"; }; try $X /home/tester` + rm, "ask"},
		{"handed a quoted command name", `try() { "$@"; }; try "git" fetch` + rm, "ask"},
		{"handed itself", `try() { "$@"; }; try try cd /home/tester` + rm, "ask"},
		{"called behind a wrapper", `try() { "$@"; }; noglob try cd /home/tester` + rm, "ask"},
		{"called through another relay", `try() { "$@"; }; via() { "$@"; }; via try cd /home/tester` + rm, "ask"},
		{"called from a trap", `try() { "$@"; }; trap 'try cd /home/tester' DEBUG; try git fetch` + rm, "ask"},
		{"named in a variable", `try() { "$@"; }; f=try; $f cd /home/tester; try git fetch` + rm, "ask"},
		{"named in a string", `try() { "$@"; }; try git fetch; echo "will try again"` + rm, "ask"},
		{"defined twice", `try() { "$@"; }; try() { cd /home/tester; }; try git fetch` + rm, "ask"},
		{"defined in a branch", `if true; then try() { "$@"; }; fi; try git fetch` + rm, "ask"},
		{"defined behind a chain", `false && try() { "$@"; }; try git fetch` + rm, "ask"},
		{"called before it is defined", `try git fetch; try() { "$@"; }` + rm, "ask"},

		{"the body shifts its arguments", `try() { shift; "$@"; }; try git cd /home/tester` + rm, "ask"},
		{"the body sets its arguments", `try() { set -- cd /home/tester; "$@"; }; try git fetch` + rm, "ask"},
		{"the body assigns zsh's argv", `try() { argv=(cd /home/tester); "$@"; }; try git fetch` + rm, "ask"},
		{"the body assigns an argument by number", `try() { 1=cd; "$@"; }; try git /home/tester` + rm, "ask"},
		{"the body defaults an argument", `try() { : "${1:=cd}"; "$@"; }; try` + rm, "ask"},
		{"the body assigns an argument zsh's way", `try() { : "${1::=cd}"; "$@"; }; try git /home/tester` + rm, "ask"},
		{"the body declares a nameref", `try() { local -n r=argv; r=(cd /home/tester); "$@"; }; try git fetch` + rm, "ask"},
		{"the body declares with typeset", `try() { typeset argv; "$@"; }; try git fetch` + rm, "ask"},
		{"the body loops over argv", `try() { for argv in cd; do :; done; "$@"; }; try git /home/tester` + rm, "ask"},
		// zsh takes a number as a loop variable and binds that argument.
		{"the body loops over an argument by number", `try() { for 1 in cd; do :; done; "$@"; }; try git /home/tester` + rm, "ask"},
		{"the body selects into an argument by number", `try() { select 1 in cd; do break; done <<<1; "$@"; }; try git /home/tester` + rm, "ask"},
		{"the body runs a function the command defines", `git() { cd /home/tester; }; try() { git x; "$@"; }; try ls` + rm, "ask"},
		{"handed a function the command defines", `git() { cd /home/tester; }; try() { "$@"; }; try git x` + rm, "ask"},
		{"handed a path the command defines as a function", `./x() { cd /home/tester; }; try() { "$@"; }; try ./x` + rm, "ask"},
		{"the body reads into a variable", `try() { read argv; "$@"; }; try git fetch` + rm, "ask"},
		{"the body runs an unknown command", `try() { frobnicate; "$@"; }; try git fetch` + rm, "ask"},
		{"the body runs cd itself", `try() { cd /home/tester; "$@"; }; try git fetch` + rm, "ask"},
		{"the body defines a function", `try() { f() { "$@"; }; f cd /home/tester; }; try git fetch` + rm, "ask"},
		{"the relay has an assignment in front", `try() { IFS=/ "$@"; }; try git fetch` + rm, "ask"},
		{"the relay is unquoted", `try() { $@; }; try git fetch` + rm, "ask"},
		{"the relay is the first argument alone", `try() { "$1"; }; try git` + rm, "ask"},
		{"the relay sits behind a wrapper", `try() { command "$@"; }; try git fetch` + rm, "ask"},
		{"a function the shell calls by itself", `precmd() { "$@"; }; precmd git fetch` + rm, "ask"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluateIn(root, tc.cmd)
			if name := got.Decision.String(); name != tc.decision {
				t.Fatalf("decision = %q, want %q (reason: %s)", name, tc.decision, got.Reason)
			}
		})
	}
}

// TestNoConfigKeepsAsking pins that the exemption is opt-in: with no configured
// roots, the same commands decide exactly as they did before config existed.
func TestNoConfigKeepsAsking(t *testing.T) {
	for _, cmd := range []string{
		`rm -rf /home/tester/dev/app/backend/tmp`,
		`rm -rf backend/tmp`,
	} {
		req := hook.NewRequest("Bash", "", "", cmd)
		req.Cwd = "/home/tester/dev/app"
		if got := Check(req); got.Decision != hook.Ask {
			t.Errorf("%s = %q with no config, want ask", cmd, got.Decision)
		}
	}
}
