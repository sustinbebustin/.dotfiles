package shell

import (
	"strconv"
	"strings"
	"testing"
)

// render writes calls one per line: literal words as they are, the rest as
// `?`, with the directory in front when it differs from the test cwd.
func render(calls []Call) string {
	var lines []string
	for i := range calls {
		c := &calls[i]
		words := make([]string, 0, len(c.Args)+2)
		for _, a := range c.Args {
			if a.Literal {
				words = append(words, a.Text)
			} else {
				words = append(words, "?")
			}
		}
		for _, r := range c.Reads {
			words = append(words, "<"+r.Text)
		}
		for _, w := range c.Writes {
			words = append(words, ">"+w.Text)
		}
		line := strings.Join(words, " ")
		if c.Dir != "/w" {
			line = "[" + c.Dir + "] " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func TestParseReadsPlainCalls(t *testing.T) {
	tests := []struct {
		name, command, want string
	}{
		{"simple", `git push origin main`, "git push origin main"},
		{"path to the program", `/usr/bin/git status`, "/usr/bin/git status"},
		{"quotes", `git commit -m "a b" 'c d' e\ f`, "git commit -m a b c d e f"},
		{"chain", `a && b || c; d`, "a\nb\nc\nd"},
		{"pipeline", `a | b`, "a\nb"},
		{"tilde and home", `rm -rf ~/x $HOME/y "$HOME/z" "~/q"`, "rm -rf /h/x /h/y /h/z ~/q"},
		{"assigned variable", `B=main; git push origin $B "${B}x"`, "git push origin main mainx"},
		{"unknown variable", `git push origin $B`, "git push origin ?"},
		{
			"substitution is a call", `B=$(git branch --show-current); git push origin "$B"`,
			"git branch --show-current\ngit push origin ?",
		},
		{"loop variable", `x=a; for x in 1 2; do echo $x; done`, "echo ?"},
		{"a variable guarded against being unset", `D=/x; rm -rf "${D:?}/out" "${HOME:?no home}"`, "rm -rf /x/out /h"},
		{"a variable with a default it does not need", `D=/x; ls "${D:-/y}"`, "ls /x"},
		{"a default that is used", `ls "${NOPE:-/y}"`, "ls ?"},
		{"another kind of expansion", `D=/x; ls "${D:+/y}" "${D#/}"`, "ls ? ?"},
		{"brace list", `rm -rf dist/{a,b}`, "rm -rf dist/a dist/b"},
		{"brace list under home", `cat ~/{.npmrc,notes}.bak`, "cat /h/.npmrc.bak /h/notes.bak"},
		{"two brace lists", `ls {a,b}/{x,y}`, "ls a/x a/y b/x b/y"},
		{"quoted braces are text", `echo "{a,b}"`, "echo {a,b}"},
		{"brace list beside an unreadable part", `rm -rf "$D"/{a,b}`, "rm -rf ? ?"},
		{"brace list under a parent directory", `cat ../api/{a,b}.txt`, "cat ../api/a.txt ../api/b.txt"},
		{"brace list after several quoted parts", `cat /h/"a"/"b"/{c,d}`, "cat /h/a/b/c /h/a/b/d"},
		{"brace list with a parent directory in it", `cat {a,../b} x/{c,../../d}/e`, "cat a ../b x/c/e x/../../d/e"},
		{"nested brace lists", `ls {a,b{c,d}}`, "ls a bc bd"},
		{"zsh split in quotes", `ls "$=A" "a$"`, "ls ? a$"},
		{"brace sequence", `touch f{1..3}`, "touch ?"},
		{"brace list too large to expand", `echo {a,b}{a,b}{a,b}`, "echo ?"},
		{"brace list in a loop body, which is read twice", `for i in 1 2; do cat $i/{a,b} "$(cat {c,d})"; done`, "cat c d\ncat ? ? ?"},
		{"zsh split in bash text", `aws s3 ls $=A`, "aws s3 ls ?"},
		{"zsh flags", `git diff -- "${(@f)$(cat list)}"`, "cat list\ngit diff -- ?"},
		{"env prefix", `A=1 git push`, "git push"},
		{"redirects", `cat < in > out 2>&1`, "cat <in >out"},
		{"redirect on a loop", `while read l; do echo; done < .env`, "read l\necho\n<.env"},
		{"heredoc body is data", "cat > f <<'E'\ngit push origin main\nE", "cat >f"},
		{"comment", "# git push origin main\nls", "ls"},
		{"substitution in an export word", `export $(git push origin main)`, "git push origin main"},
		{"substitution in a quoted export", `export "X=$(git push)"`, "git push"},
		{"export by name keeps the value", `B=main; export B; git push origin "$B"`, "git push origin main"},
		{"unquoted value with spaces is several words", `P="--profile prod"; aws $P s3 ls`, "aws ? s3 ls"},
		{"quoted value with spaces is one word", `P="a b"; aws "$P" s3 ls`, "aws a b s3 ls"},
		{"empty unquoted variable vanishes", `SUDO=; $SUDO git push $SUDO origin`, "git push origin"},
		{"empty quoted variable stays", `E=; git push "$E" origin`, "git push  origin"},
		{"substitution in a heredoc body", "cat <<E\n$(git push)\nE", "git push\ncat"},
		{"reassigned home", `HOME=/t/h; rm -rf ~/dev "$HOME/x"`, "rm -rf /t/h/dev /t/h/x"},
		{"value changed on one side of a test", `B=main; [ -n "$X" ] && B=dev; git push origin $B`, "[ -n ? ]\ngit push origin ?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(Parse(tt.command, "/w", "/h").Calls); got != tt.want {
				t.Errorf("Parse(%q)\n got: %q\nwant: %q", tt.command, got, tt.want)
			}
		})
	}
}

func TestParseFollowsCd(t *testing.T) {
	tests := []struct {
		name, command, want string
	}{
		{"relative", `cd sub && git push`, "cd sub\n[/w/sub] git push"},
		{"absolute", `cd /r; git push`, "cd /r\n[/r] git push"},
		{"subshell is scoped", `(cd /r && a); b`, "cd /r\n[/r] a\nb"},
		{"unreadable", `cd "$D" && git push`, "cd ?\n[] git push"},
		{"relative after unreadable", `cd "$D"; cd x; a`, "cd ?\n[] cd x\n[] a"},
		{"home", `cd; a`, "cd\n[/h] a"},
		{"pipeline stage is scoped", `cd /r | a; b`, "cd /r\na\nb"},
		{"behind a builtin wrapper", `command cd /r && a`, "cd /r\n[/r] a"},
		{"behind a program the shell does not move", `env cd /r && a`, "cd /r\na"},
		{"first in a chain, then a new statement", `cd /r && a; b`, "cd /r\n[/r] a\n[/r] b"},
		{"after a test that may fail", `t && cd /r; b`, "t\ncd /r\n[] b"},
		{"later in a chain", `a && cd /r && b; c`, "a\ncd /r\n[/r] b\n[] c"},
		{"after or", `t || cd /r; b`, "t\ncd /r\n[] b"},
		{"if without else", `if t; then cd /r; fi; b`, "t\ncd /r\n[] b"},
		{"else does not inherit then", `if t; then cd /r; else b; fi`, "t\ncd /r\nb"},
		{"branches that agree", `if t; then cd /r; else cd /r; fi; b`, "t\ncd /r\ncd /r\n[/r] b"},
		{"case arms do not share", `case $x in a) cd /r;; b) b;; esac; c`, "cd /r\nb\n[] c"},
		{"loop body on a later pass", `for i in 1 2; do a; cd /r; done; b`, "[] a\n[] cd /r\n[] b"},
		{"while body", `while t; do cd /r; done; b`, "[] t\n[] cd /r\n[] b"},
		{"background job", `cd /r & b`, "cd /r\n[] b"},
		{"background job that stays put", `sleep 1 & b`, "sleep 1\nb"},
		{"function body runs wherever it is called", `f() { a; }; cd /r; f`, "[] a\ncd /r\n[/r] f"},
		{"redirect on a group opens where the group began", `{ cd /r; cat; } < in`, "cd /r\n[/r] cat\n<in"},
		{"pushd -n stays", `pushd -n /r; b`, "pushd -n /r\nb"},
		{"zsh chdir", `chdir /r; b`, "chdir /r\n[/r] b"},
		{"two operands", `cd /r x; b`, "cd /r x\n[] b"},
		{"env -C", `env -C /r git push`, "[] git push"},
		{"sudo -D", `sudo -D /r git push`, "[] git push"},
		{"sudo -i", `sudo -i git push`, "[] git push"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(Parse(tt.command, "/w", "/h").Calls); got != tt.want {
				t.Errorf("Parse(%q)\n got: %q\nwant: %q", tt.command, got, tt.want)
			}
		})
	}
}

func TestParseRemovesWrappers(t *testing.T) {
	tests := []struct {
		name, command, want string
	}{
		{"env", `env -u X A=b git push`, "git push"},
		{"dotenv", `dotenv -e .env.local -- supabase db reset --linked`, "supabase db reset --linked"},
		{"op run", `op run --env-file=.env -- git push`, "git push"},
		{"doppler run", `doppler run -- aws s3 ls`, "aws s3 ls"},
		{"dotenv printing values runs nothing", `dotenv -f .env list`, "dotenv -f .env list"},
		{"dotenv through a package runner", `npx dotenv -e .env -- git push`, "git push"},
		{"dotenv through pnpm exec", `pnpm exec dotenv -e .env -- git push`, "git push"},
		{"a runner without a loader keeps its words", `pnpm run build -- --watch`, "pnpm run build -- --watch"},
		{"mise exec", `mise exec -- git push`, "git push"},
		{"infisical run", `infisical run --env=prod -- git push`, "git push"},
		{"aws-vault exec", `aws-vault exec prod -- aws s3 ls`, "aws s3 ls"},
		{"gtimeout", `gtimeout 60 git push`, "git push"},
		{"env after the option terminator", `env -- X=1 git push`, "git push"},
		{"sudo", `sudo -u me git push`, "git push"},
		{"sudo short cluster", `sudo -Eu root git push`, "git push"},
		{"sudo attached value", `sudo -uroot git push`, "git push"},
		{"timeout", `timeout -k 5 30 git push`, "git push"},
		{"taskset list", `taskset -c 6-11,18-23 pnpm exec vite build`, "pnpm exec vite build"},
		{"taskset mask", `taskset 0x3 make`, "make"},
		{"stacked", `nohup nice -n 5 command git push`, "git push"},
		{"command -v looks up", `command -v git`, "command -v git"},
		{"xargs appends its input", `ls | xargs -0 -n 1 git diff --`, "ls\ngit diff -- ?"},
		{"unreadable operand is still one word", `timeout "$T" git push`, "git push"},
		{"unreadable env assignment", `env A="$X" git push`, "git push"},
		{"quoted unreadable env assignment", `env "A=$X" git push`, "git push"},
		{"env split string", `env -S 'git push origin main'`, "git push origin main"},
		{"env short cluster", `env -iu X git push`, "git push"},
		{"env dash", `env - A=b git push`, "git push"},
		{"sudo assignment", `sudo -u me A=b git push`, "git push"},
		{"sudo long option", `sudo --user me git push`, "git push"},
		{"timeout long options", `timeout --signal KILL --kill-after 5 30 git push`, "git push"},
		{"nice long option", `nice --adjustment 5 git push`, "git push"},
		{"ionice long option", `ionice --class 2 git push`, "git push"},
		{"stdbuf long option", `stdbuf --output L git push`, "git push"},
		{"xargs long flag without a value", `xargs --replace git push`, "git push ?"},
		{"xargs placeholder is not a word", `ls | xargs -I{} git -C {} push`, "ls\ngit -C ? push ?"},
		{"zsh repeat", `repeat 3 git push`, "git push"},
		{"a pile of wrappers ends the reading", strings.Repeat("nohup ", 40) + "git push", strings.TrimSpace(strings.Repeat("nohup ", 24)) + " git push"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(Parse(tt.command, "/w", "/h").Calls); got != tt.want {
				t.Errorf("Parse(%q)\n got: %q\nwant: %q", tt.command, got, tt.want)
			}
		})
	}
}

func TestParseReadsNestedScripts(t *testing.T) {
	tests := []struct {
		name, command, want string
	}{
		{"bash -c", `bash -c 'git push origin main'`, "bash -c git push origin main\ngit push origin main"},
		{"sh -ec", `sh -ec "cd /r && a"`, "sh -ec cd /r && a\ncd /r\n[/r] a"},
		{"eval", `eval 'gh pr merge 1'`, "eval gh pr merge 1\ngh pr merge 1"},
		{"interpolated script is unread", `bash -c "git push origin $B"`, "bash -c ?"},
		{"find -exec", `find . -name x -exec rm -rf {} +`, "find . -name x -exec rm -rf {} +\nrm -rf ?"},
		{"script file is opaque", `bash deploy.sh`, "bash deploy.sh"},
		{
			"shell options with a value", `bash -euo pipefail -c 'git push'`,
			"bash -euo pipefail -c git push\ngit push",
		},
		{"quoted heredoc to a shell", "bash <<'E'\ngit push\nE", "bash\ngit push"},
		{"heredoc to a shell reading stdin", "bash -s <<'E'\ncd /r\ngit push\nE", "bash -s\ncd /r\n[/r] git push"},
		{"interpolated heredoc is unread", "bash <<E\ngit push $B\nE", "bash"},
		{"heredoc to a script file is data", "bash run.sh <<'E'\ngit push\nE", "bash run.sh"},
		{"trap handler", `trap 'rm -rf ~' EXIT`, "trap rm -rf ~ EXIT\n[] rm -rf /h"},
		{"trap reset", `trap - EXIT`, "trap - EXIT"},
		{"trap after the option terminator", `trap -- 'git push' EXIT`, "trap -- git push EXIT\n[] git push"},
		{"eval after the option terminator", `eval -- 'git push'`, "eval -- git push\ngit push"},
		{"bash -c after the option terminator", `bash -c -- 'git push'`, "bash -c -- git push\ngit push"},
		{"heredoc to a shell with long options", "bash --noprofile --norc <<'E'\ngit push\nE", "bash --noprofile --norc\ngit push"},
		{"heredoc to a shell with set options", "bash -euo pipefail <<'E'\ngit push\nE", "bash -euo pipefail\ngit push"},
		{"heredoc to bash -s with arguments", "bash -s -- a b <<'E'\ngit push\nE", "bash -s -- a b\ngit push"},
		{"here-string to a shell", `bash <<< 'git push'`, "bash\ngit push"},
		{"heredoc to a shell behind a substitution", "FOO=$(date) bash <<'E'\ngit push\nE", "date\nbash\ngit push"},
		{"rebase exec attached to the short flag", `git rebase -x'git push' main`, "git rebase -xgit push main\n[] git push"},
		{
			"rebase exec", `git rebase -x 'git push -f' main`,
			"git rebase -x git push -f main\n[] git push -f",
		},
		{
			"rebase exec attached", `git rebase -i --exec='make test' main`,
			"git rebase -i --exec=make test main\n[] make test",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(Parse(tt.command, "/w", "/h").Calls); got != tt.want {
				t.Errorf("Parse(%q)\n got: %q\nwant: %q", tt.command, got, tt.want)
			}
		})
	}
}

func TestParseFallsBackToRoughWords(t *testing.T) {
	tests := []struct {
		name, command, want string
	}{
		// `${^A}` is zsh that the zsh parser rejects too.
		{"plain call survives", `echo ${^A}; git push origin main`, "echo ?\ngit push origin main"},
		{
			"keywords dropped", `for r in a b; do git -C $r push origin "main"; done ${^A}`,
			"for r in a b\ngit -C ? push origin main\n?",
		},
		{"redirect target dropped", `echo ${^A} > out.txt 2>&1; ls`, "echo ?\nls"},
		{"subshell", `(cd /r && gh pr merge 1) ${^A}`, "cd /r\n[/r] gh pr merge 1\n[/r] ?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Parse(tt.command, "/w", "/h")
			if s.Exact {
				t.Fatalf("Parse(%q) was read exactly; the case no longer exercises the fallback", tt.command)
			}
			if got := render(s.Calls); got != tt.want {
				t.Errorf("Parse(%q)\n got: %q\nwant: %q", tt.command, got, tt.want)
			}
		})
	}
}

func TestCallVar(t *testing.T) {
	saved := lookupEnv
	lookupEnv = func(string) (string, bool) { return "", false }
	t.Cleanup(func() { lookupEnv = saved })

	tests := []struct {
		name, command string
		value         string
		set, known    bool
	}{
		{"prefix", `AWS_PROFILE=p aws s3 ls`, "p", true, true},
		{"exported earlier", `export AWS_PROFILE=p; aws s3 ls`, "p", true, true},
		// A plain assignment reaches a program only when the name is exported.
		{"assigned earlier, not exported", `AWS_PROFILE=p; aws s3 ls`, "", true, false},
		{"assigned, then exported by name", `AWS_PROFILE=p; export AWS_PROFILE; aws s3 ls`, "p", true, true},
		{"quoted export", `export "AWS_PROFILE=p"; aws s3 ls`, "p", true, true},
		{"declare -x", `declare -x AWS_PROFILE=p; aws s3 ls`, "p", true, true},
		{"export of unreadable words", `export $(cat vars | xargs); aws s3 ls`, "", false, false},
		{"exported on one side of a test", `export AWS_PROFILE=a; [ -n "$X" ] && export AWS_PROFILE=p; aws s3 ls`, "", true, false},
		{"exported differently by each branch", `if t; then export AWS_PROFILE=a; else export AWS_PROFILE=p; fi; aws s3 ls`, "", true, false},
		{"exported the same by each branch", `if t; then export AWS_PROFILE=p; else export AWS_PROFILE=p; fi; aws s3 ls`, "p", true, true},
		{"exported in the background", `export AWS_PROFILE=p & aws s3 ls`, "", true, false},
		{"prefix reaches a nested shell", `AWS_PROFILE=p bash -c 'aws s3 ls'`, "p", true, true},
		{"prefix reaches a heredoc shell", "AWS_PROFILE=p bash <<'E'\naws s3 ls\nE", "p", true, true},
		{"prefix reaches find -exec", `AWS_PROFILE=p find . -exec aws s3 ls \;`, "p", true, true},
		{"unset by env", `export AWS_PROFILE=p; env -u AWS_PROFILE aws s3 ls`, "", true, false},
		{"emptied by env", `AWS_PROFILE=p env -i aws s3 ls`, "", true, false},
		{"reset by sudo", `AWS_PROFILE=p sudo aws s3 ls`, "", true, false},
		{"set through sudo", `sudo AWS_PROFILE=p aws s3 ls`, "p", true, true},
		{"unreadable env assignment", `env AWS_PROFILE="$X" aws s3 ls`, "", true, false},
		{"a function that exports", `f() { export AWS_PROFILE=b; }; export AWS_PROFILE=p; f; aws s3 ls`, "", true, false},
		{"a function that only runs things", `f() { ls; }; export AWS_PROFILE=p; f; aws s3 ls`, "p", true, true},
		// zsh runs the last stage of a pipeline in the shell itself.
		{"read at the end of a pipeline", `export AWS_PROFILE=p; echo b | read AWS_PROFILE; aws s3 ls`, "", true, false},
		{"exported in a loop at the end of a pipeline", `export AWS_PROFILE=p; cat f | while read p; do export AWS_PROFILE=$p; done; aws s3 ls`, "", true, false},
		{"exported earlier in a pipeline", `export AWS_PROFILE=p; export AWS_PROFILE=b | cat; aws s3 ls`, "p", true, true},
		{"exported by an anonymous function", `export AWS_PROFILE=p; () { export AWS_PROFILE=b; }; aws s3 ls`, "b", true, true},
		{"prefix reaches eval", `export AWS_PROFILE=p; AWS_PROFILE=b eval 'aws s3 ls'`, "b", true, true},
		{"prefix on eval may not last", `export AWS_PROFILE=p; AWS_PROFILE=b eval 'ls'; aws s3 ls`, "", true, false},
		{"printf -v", `export AWS_PROFILE=p; printf -v AWS_PROFILE b; aws s3 ls`, "", true, false},
		{"rough reading", `echo ${^A}; AWS_PROFILE=p aws s3 ls`, "", false, false},
		{"through env", `env AWS_PROFILE=p aws s3 ls`, "p", true, true},
		{"unreadable value", `AWS_PROFILE=$(pick) aws s3 ls`, "", true, false},
		{"not set", `aws s3 ls`, "", false, true},
		{"sourced file may set it", `source ./env.sh; aws s3 ls`, "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := Parse(tt.command, "/w", "/h").Calls
			c := &calls[len(calls)-1]
			if c.Name() != "aws" {
				t.Fatalf("last call is %q, want aws", c.Name())
			}
			value, set, known := c.Var("AWS_PROFILE")
			if value != tt.value || set != tt.set || known != tt.known {
				t.Errorf("Var = (%q, set %v, known %v), want (%q, set %v, known %v)",
					value, set, known, tt.value, tt.set, tt.known)
			}
		})
	}
}

func TestCallVarOfANameAlreadyExported(t *testing.T) {
	saved := lookupEnv
	lookupEnv = func(name string) (string, bool) { return "old", name == "AWS_PROFILE" }
	t.Cleanup(func() { lookupEnv = saved })

	calls := Parse(`AWS_PROFILE=p; aws s3 ls`, "/w", "/h").Calls
	if value, set, known := calls[len(calls)-1].Var("AWS_PROFILE"); value != "p" || !set || !known {
		t.Errorf("Var = (%q, set %v, known %v), want the assigned value: the name is in the environment, so assigning it changes what the program sees", value, set, known)
	}
}

func TestCallVarsUnknown(t *testing.T) {
	tests := []struct {
		name, command string
		want          bool
	}{
		{"plain", `git push`, false},
		{"after a function that moves", `f() { cd /r; }; f; git push`, true},
		{"after a function that only runs things", `f() { ls; }; f; git push`, false},
		{"inside a function", `f() { git push; }`, true},
		{"after a function that calls one that moves", `f() { g; }; g() { cd /r; }; f; git push`, true},
		{"after a function that calls one that only runs things", `f() { g; }; g() { ls; }; f; git push`, false},
		{"after functions that call each other", `f() { g; }; g() { f; }; f; git push`, false},
		{"after a trap that runs before every command", `trap 'A=1' DEBUG; git push`, true},
		{"after a trap for the end", `trap 'A=1' EXIT; git push`, false},
		{"after a trap that only runs things", `trap 'ls' DEBUG; git push`, false},
		{"after a script nested too deep to read", `eval 'eval "eval \"eval A=1\""'; git push`, true},
		{"after a function that declares another", `f() { g() { ls; }; }; f; git push`, true},
		{"behind sudo", `sudo git push`, true},
		{"rough reading", `echo ${^A}; git push`, true},
		{"after unreadable eval", `eval "$X"; git push`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := Parse(tt.command, "/w", "/h").Calls
			c := &calls[len(calls)-1]
			if c.Name() != "git" {
				t.Fatalf("last call is %q, want git", c.Name())
			}
			if c.VarsUnknown != tt.want {
				t.Errorf("VarsUnknown = %v, want %v", c.VarsUnknown, tt.want)
			}
		})
	}
}

func TestCallBody(t *testing.T) {
	tests := []struct {
		name, command string
		// want is the function's body as render writes it, or "none" when the
		// last call runs no function sure to be in place.
		want string
	}{
		{"declared before the call", `p() { a "$@"; }; p x`, "a ?"},
		{"a variable set before the declaration", `E=1; p() { a $E; }; p`, "a 1"},
		{"a variable changed before the call", `E=1; p() { a $E; }; E=2; p`, "a 2"},
		{"a variable set for the call", `E=1; p() { a $E; }; E=2 p`, "a 2"},
		{"the directory of the call", `p() { a; }; cd /r; p`, "[/r] a"},
		{"the last declaration", `p() { a; }; p() { b; }; p`, "b"},
		{"in a substitution", `p() { a; }; x=$(p)`, "a"},
		{"in an evaluated script", `p() { a; }; eval 'p x'`, "a"},
		{"declared by an evaluated script", `eval 'p() { a "$X"; }'; p`, "a ?"},
		{"calling itself", `p() { p; }; p`, "p"},

		{"not declared", `p`, "none"},
		{"declared on one side of a test", `t && p() { a; }; p`, "none"},
		{"declared in a subshell", `(p() { a; }); p`, "none"},
		{"declared differently by each branch", `if t; then p() { a; }; else p() { b; }; fi; p`, "none"},
		{"removed", `p() { a; }; unset -f p; p`, "none"},
		{"removed in zsh", `p() { a; }; unfunction p; p`, "none"},
		{"removed by a pattern", `p() { a; }; unfunction -m 'p*'; p`, "none"},
		{"removed by unhash", `p() { a; }; unhash -f p; p`, "none"},
		{"disabled", `p() { a; }; disable -f p; p`, "none"},
		{"replaced through zsh's functions", `p() { a; }; functions[p]=b; p`, "none"},
		{"copied over", `p() { a; }; functions -c b p; p`, "none"},
		{"removed by an anonymous function", `p() { a; }; () { unset -f p; }; p`, "none"},
		{"removed at the end of a pipeline", `p() { a; }; true | unset -f p; p`, "none"},
		{"too long to read at every call", `p() { a ` + strings.Repeat("x", maxBody) + `; }; p`, "none"},
		{"removed by an unreadable name", `p() { a; }; unset -f "$X"; p`, "none"},
		{"past the function", `p() { a; }; command p`, "none"},
		{"past the function by path", `p() { a; }; /bin/p`, "none"},
		{"behind a program", `p() { a; }; env p`, "none"},
		{"in another shell", `p() { a; }; bash -c 'p'`, "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := "none"
			calls := Parse(tt.command, "/w", "/h").Calls
			if body, ok := calls[len(calls)-1].Body(); ok {
				got = render(body)
			}
			if got != tt.want {
				t.Errorf("Body of the last call in %q = %q, want %q", tt.command, got, tt.want)
			}
		})
	}
}

func TestArgWhole(t *testing.T) {
	tests := []struct {
		word string
		want bool
	}{
		{`"$X"`, true},
		{`"a $(b) c"`, true},
		{`a="$X"`, true},
		{`"${X}y"`, true},
		{`"$1"`, true},
		{`"${X:-$@}"`, false},
		{`"${1:+$@}"`, false},
		{`"${X/a/$@}"`, false},
		{`"$X[@]"`, false},
		{`"$=X"`, false},
		{`"$X"(N)`, false},
		{`$X`, false},
		{`"a"$X`, false},
		{`$(b)`, false},
		{`"$@"`, false},
		{`"${@:2}"`, false},
		{`"${a[@]}"`, false},
		{`"${a[0]}"`, false},
		{`"${!X}"`, false},
		{`"$X"/*`, false},
		{`"$X"/{a,b}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.word, func(t *testing.T) {
			calls := Parse("p "+tt.word, "/w", "/h").Calls
			arg := calls[len(calls)-1].Args[1]
			if arg.Literal || arg.Whole != tt.want {
				t.Errorf("%s = %+v, want an unreadable word with Whole %v", tt.word, arg, tt.want)
			}
		})
	}
}

func TestParseIsInexactWhenANestedScriptIsReadRoughly(t *testing.T) {
	if s := Parse(`bash -c 'git push origin main; echo ${^A}'`, "/w", "/h"); s.Exact {
		t.Error("Exact = true for a nested script no parser accepted")
	}
	if s := Parse(`bash -c 'git push origin main'`, "/w", "/h"); !s.Exact {
		t.Error("Exact = false for a nested script the parser accepted")
	}
}

// These inputs are small enough to arrive in a real tool call and used to
// exhaust memory or the stack.
func TestParseSurvivesHostileInput(t *testing.T) {
	t.Run("a value doubled until it is huge", func(t *testing.T) {
		calls := Parse("a=xxxxxxxxxx;"+strings.Repeat("a=$a$a$a$a;", 14)+"echo $a", "/w", "/h").Calls
		if got := render(calls); got != "echo ?" {
			t.Errorf("got %q, want the oversized value to be unreadable", got)
		}
	})
	t.Run("deep nesting", func(t *testing.T) {
		s := Parse(strings.Repeat("(", 250_000), "/w", "/h")
		if s.Exact || len(s.Calls) != 0 {
			t.Errorf("got %d calls, exact %v; want the command left unread", len(s.Calls), s.Exact)
		}
	})
	t.Run("many variables and many calls", func(t *testing.T) {
		var b strings.Builder
		for i := range 2000 {
			b.WriteString("v")
			b.WriteString(strconv.Itoa(i))
			b.WriteString("=1;")
		}
		b.WriteString(strings.Repeat("a && ", 20_000))
		b.WriteString("a")
		if n := len(Parse(b.String(), "/w", "/h").Calls); n != 20_001 {
			t.Errorf("got %d calls, want 20001", n)
		}
	})
	t.Run("nested loops", func(t *testing.T) {
		src := strings.Repeat("for i in 1; do ", 40) + "a" + strings.Repeat("; done", 40)
		if n := len(Parse(src, "/w", "/h").Calls); n == 0 {
			t.Error("got no calls")
		}
	})
}

func TestNameOfAnEmptyWord(t *testing.T) {
	c := Call{Args: []Arg{Lit("")}}
	if got := c.Name(); got != "" {
		t.Errorf("Name() = %q, want empty", got)
	}
}
