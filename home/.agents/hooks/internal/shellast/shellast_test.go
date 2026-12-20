package shellast

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func TestParseStatus(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want Status
	}{
		{"empty command", "", Absent},
		{"ordinary command", "ls -la", Parsed},
		{"unterminated quote", `echo "unterminated`, Unparseable},
		{"unclosed subshell", `cat x && (`, Unparseable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Parse(tc.cmd)
			if s.Status() != tc.want {
				t.Fatalf("Parse(%q).Status() = %v, want %v", tc.cmd, s.Status(), tc.want)
			}
			file, ok := s.File()
			if want := tc.want == Parsed; ok != want {
				t.Fatalf("File() ok = %v, want %v", ok, want)
			}
			if ok && file == nil {
				t.Fatal("File() returned ok with a nil AST")
			}
			if !ok && file != nil {
				t.Fatal("File() returned an AST alongside a false ok")
			}
		})
	}
}

// firstArg renders the first word of the first command in cmd.
func firstArg(t *testing.T, cmd string) string {
	t.Helper()
	file, ok := Parse(cmd).File()
	if !ok {
		t.Fatalf("Parse(%q) did not produce an AST", cmd)
	}
	got, hit := FirstCall(file, func(c *syntax.CallExpr) (string, bool) {
		if len(c.Args) == 0 {
			return "", false
		}
		return WordLit(c.Args[0]), true
	})
	if !hit {
		t.Fatalf("no call found in %q", cmd)
	}
	return got
}

func TestWordLit(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{`ls`, "ls"},
		{`'ls'`, "ls"},
		{`"ls"`, "ls"},
		{`"pre"post`, "prepost"},
		// Expansions render as nothing; that is what makes WordLit safe to use
		// for command-name matching but unfit for resolving paths.
		{`$CMD`, ""},
		{`"$HOME/.netrc"`, "/.netrc"},
		{`$(echo ls)`, ""},
		// Backslashes quote the character after them, so the shell runs `ls`
		// here. The parser keeps the source text, so WordLit has to undo it.
		{`\ls`, "ls"},
		{`l\s`, "ls"},
		{`\\ls`, `\ls`},
		// ANSI-C quoting: the shell decodes the escapes, so WordLit must too.
		{`$'\x2eenv'`, ".env"},
		{`$'.env\x2dprod'`, ".env-prod"},
		{`$'a\nb'`, "a\nb"},
		{`$'50%'`, "50%"},
		{`$'%s'`, "%s"},
		{`$'a\x00b'`, "a"},
		{`'\x2e'`, `\x2e`},
		// zsh, the shell these commands run in, drops the backslash of an escape
		// it does not know and keeps the low byte of an octal one.
		{`$'mutat\ion'`, "mutation"},
		{`$'\q'`, "q"},
		{`$'a\cb'`, "acb"},
		{`$'mut\541tion'`, "mutation"},
		{`$'.\545nv'`, ".env"},
		{`$'x\0141'`, "x\f1"},
		{`$'\x6dut'`, "mut"},
		{`$'a\Eb'`, "a\x1bb"},
		{`$'it\'s'`, "it's"},
		{`$'a\\b'`, `a\b`},
		{`$'a\\ib'`, `a\ib`},
		{`$'a\"b'`, `a"b`},
	}

	for _, tc := range cases {
		if got := firstArg(t, tc.cmd); got != tc.want {
			t.Errorf("WordLit of %q = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

func TestExpandBraces(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
		ok   bool
	}{
		{`gh pr view`, []string{"gh", "pr", "view"}, true},
		{`gh {pr,close} 3`, []string{"gh", "pr", "close", "3"}, true},
		{`{git,push}`, []string{"git", "push"}, true},
		{`git add src/{a,b}.go`, []string{"git", "add", "src/a.go", "src/b.go"}, true},
		{`gh api /x -{X,}DELETE`, []string{"gh", "api", "/x", "-XDELETE", "-DELETE"}, true},
		{`echo {a,b}{1,2}`, []string{"echo", "a1", "a2", "b1", "b2"}, true},
		{`echo {a,{b,c}}`, []string{"echo", "a", "b", "c"}, true},
		{`echo x{1..3}`, []string{"echo", "x1", "x2", "x3"}, true},
		{`echo {c..a}`, []string{"echo", "c", "b", "a"}, true},
		// Braces that list nothing, or that are quoted, stay text.
		{`gh api repos/{owner}/{repo}`, []string{"gh", "api", "repos/{owner}/{repo}"}, true},
		{`echo '{a,b}' "{c,d}"`, []string{"echo", "{a,b}", "{c,d}"}, true},
		{`echo {a,b`, []string{"echo", "{a,b"}, true},
		// Too many words to write out: returned as given.
		{`echo {1..100000}`, []string{"echo", "{1..100000}"}, false},
		{`echo {a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}`, []string{"echo", "{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}"}, false},
	}
	for _, tc := range cases {
		file, parsed := Parse(tc.cmd).File()
		if !parsed {
			t.Fatalf("Parse(%q) did not produce an AST", tc.cmd)
		}
		call, hit := FirstCall(file, func(c *syntax.CallExpr) (*syntax.CallExpr, bool) { return c, true })
		if !hit {
			t.Fatalf("no call found in %q", tc.cmd)
		}
		before := make([]string, len(call.Args))
		for i, w := range call.Args {
			before[i] = WordLit(w)
		}

		words, ok := ExpandBraces(call.Args)
		got := make([]string, len(words))
		for i, w := range words {
			got[i] = WordLit(w)
		}
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("ExpandBraces(%q) = %q, %v; want %q, %v", tc.cmd, got, ok, tc.want, tc.ok)
		}
		// The tree is shared with every other rule, so it must come back as it was.
		for i, w := range call.Args {
			if WordLit(w) != before[i] {
				t.Errorf("ExpandBraces(%q) rewrote argument %d: %q, was %q", tc.cmd, i, WordLit(w), before[i])
			}
		}
	}
}

func TestIsParamWord(t *testing.T) {
	cases := []struct {
		word string
		want bool
	}{
		{`"$R"`, true},
		{`"${R}"`, true},
		{`$R`, true},
		{`${R}`, true},
		{`dir`, false},
		{`"$R/x"`, false},
		{`"x$R"`, false},
		{`$R"$S"`, false},
		{`"$@"`, false},
		{`"$*"`, false},
		{`"$1"`, false},
		{`"${a[@]}"`, false},
		{`"${!p@}"`, false},
		{`"${!R}"`, false},
		{`"${R:-/}"`, false},
		{`"${#R}"`, false},
		{`"$(pwd)"`, false},
		{`'$R'`, false},
	}
	for _, tc := range cases {
		file, ok := Parse("x " + tc.word).File()
		if !ok {
			t.Fatalf("Parse(%q) did not produce an AST", tc.word)
		}
		got, _ := FirstCall(file, func(c *syntax.CallExpr) (bool, bool) {
			return IsParamWord(c.Args[1]), true
		})
		if got != tc.want {
			t.Errorf("IsParamWord(%s) = %t, want %t", tc.word, got, tc.want)
		}
	}
}

func TestWordLitNilWord(t *testing.T) {
	if got := WordLit(nil); got != "" {
		t.Errorf("WordLit(nil) = %q, want empty", got)
	}
}

func TestCommandName(t *testing.T) {
	cases := map[string]string{
		"aws":                "aws",
		"/usr/local/bin/aws": "aws",
		"./aws":              "aws",
		"":                   "",
		"dir/":               "",
	}
	for in, want := range cases {
		if got := CommandName(in); got != want {
			t.Errorf("CommandName(%q) = %q, want %q", in, got, want)
		}
	}
}

// invocation runs Invocation over the first call in cmd, rendering the result
// so a table can state it as plain text.
func invocation(t *testing.T, cmd string) (name string, rest []string) {
	t.Helper()
	file, ok := Parse(cmd).File()
	if !ok {
		t.Fatalf("Parse(%q) did not produce an AST", cmd)
	}
	call, hit := FirstCall(file, func(c *syntax.CallExpr) (*syntax.CallExpr, bool) { return c, true })
	if !hit {
		t.Fatalf("no call found in %q", cmd)
	}
	name, words := Invocation(call.Args, WordLit)
	rest = make([]string, len(words))
	for i, w := range words {
		rest[i] = WordLit(w)
	}
	return name, rest
}

// TestArg reads the word after `x` in each command. What it guards is the
// direction of every doubt: a word is never called more certain than the
// shell (zsh as much as bash) leaves it.
func TestArg(t *testing.T) {
	cases := []struct {
		cmd  string
		kind ArgKind
		text string
		lead string
	}{
		{`x repos/o/r`, ArgFixed, "repos/o/r", "repos/o/r"},
		{`x 'a b'"c d"`, ArgFixed, "a bc d", "a bc d"},
		{`x ""`, ArgFixed, "", ""},
		// A variable's value is never read, however plainly it was assigned:
		// bash ignores `FUNCNAME=abc`, so $FUNCNAME is no word at all.
		{`V=abc; x $V/y`, ArgUnknown, "/y", ""},
		{`FUNCNAME=abc; x $FUNCNAME`, ArgUnknown, "", ""},
		{`V=abc; x "p/$V"`, ArgOne, "p/", "p/"},
		// An expansion in double quotes stays in its word.
		{`x "repos/${S:-main}"`, ArgOne, "repos/", "repos/"},
		{`x "repos/${u:-$@}"`, ArgUnknown, "repos/", ""},
		{`x "repos/${u:+${a[@]}}"`, ArgUnknown, "repos/", ""},
		{`x "repos/${u/a/$@}"`, ArgUnknown, "repos/", ""},
		{`x "repos/$r/tags"`, ArgOne, "repos//tags", "repos/"},
		{`x "repos/$(git branch)"`, ArgOne, "repos/", "repos/"},
		{`x "$r/tags"`, ArgOne, "/tags", ""},
		{`x "-$r"`, ArgOne, "-", "-"},
		{`x $'a\x2db'`, ArgOne, "a-b", ""},
		{`V=x/y; x "repos/$V:t"`, ArgOne, "repos/:t", "repos/"},
		// A glob or brace list keeps what is written before it.
		{`x repos/o/r/pulls?state=open`, ArgGlobbed, "repos/o/r/pulls?state=open", "repos/o/r/pulls"},
		{`x repos/{owner}/{repo}`, ArgGlobbed, "repos/{owner}/{repo}", "repos/"},
		{`x -X*`, ArgGlobbed, "-X*", "-X"},
		{`x *`, ArgGlobbed, "*", ""},
		{`x ~/x`, ArgGlobbed, "~/x", ""},
		{`x =ls`, ArgGlobbed, "=ls", ""},
		{`x "a$r"*`, ArgGlobbed, "a*", "a"},
		// Anything that can split is unknown.
		{`x repos/$r`, ArgUnknown, "repos/", ""},
		{`x "$@"`, ArgUnknown, "", ""},
		{`x "a${A[@]}"`, ArgUnknown, "a", ""},
		{`x "repos/$x[@]"`, ArgUnknown, "repos/[@]", ""},
		{`V=a-b; x "$V[2,-1]"`, ArgUnknown, "[2,-1]", ""},
		{`V=a-b; x $V:u`, ArgUnknown, ":u", ""},
		{`x "repos/$=x"`, ArgUnknown, "repos/$=x", ""},
		{`x a#-b`, ArgUnknown, "a#-b", ""},
		{`x a\*b?`, ArgUnknown, "a*b?", ""},
		{`x $(ls)`, ArgUnknown, "", ""},
		{`E=''; x $E`, ArgUnknown, "", ""},
		{`E=''; x "$E"`, ArgOne, "", ""},
		// A for-loop variable over plain items is one of them: one word.
		{`for v in a/b c; do x repos/$v/tags; done`, ArgOne, "repos//tags", "repos/"},
		{`for v in a/b c; do x $v; done`, ArgOne, "", ""},
		{`for v in 'a b'; do x repos/$v; done`, ArgUnknown, "repos/", ""},
		// bash with extglob globs an unquoted `@(a|b)`.
		{`for v in '@(a|-b)'; do x repos/$v; done`, ArgUnknown, "repos/", ""},
		{`for v in a; do x repos/$v:s/a/b\ c/; done`, ArgUnknown, "repos/:s/a/b c/", ""},
		{`for v in $'a\0-b'; do x repos/$v; done`, ArgUnknown, "repos/", ""},
		{`trap 'v="a b"' DEBUG; for v in a; do x repos/$v; done`, ArgUnknown, "repos/", ""},
		{`functions[f]='v="a b"'; for v in a; do x repos/$v; done`, ArgUnknown, "repos/", ""},
		{`trap 'echo bye' EXIT; for v in a; do x repos/$v; done`, ArgOne, "repos/", "repos/"},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			file, word := wordAfterX(t, tc.cmd)
			got := TakeCensus(file).Arg(word)
			if want := (Arg{Kind: tc.kind, Text: tc.text, Lead: tc.lead}); got != want {
				t.Errorf("Arg = %+v, want %+v", got, want)
			}
		})
	}
}

// TestArgIfQuoted reads each word as if it stood in double quotes: what
// splits only for want of quotes becomes one word, and what splits inside
// quotes too stays unknown.
func TestArgIfQuoted(t *testing.T) {
	cases := []struct {
		cmd  string
		kind ArgKind
		text string
		lead string
	}{
		{`x repos/o/r`, ArgFixed, "repos/o/r", "repos/o/r"},
		{`x repos/$r/tags`, ArgOne, "repos//tags", "repos/"},
		{`x repos/o/r/commits/$(git rev-parse HEAD)`, ArgOne, "repos/o/r/commits/", "repos/o/r/commits/"},
		{`x repos/o/r/git/trees/$S?recursive=1`, ArgOne, "repos/o/r/git/trees/?recursive=1", "repos/o/r/git/trees/"},
		{`x .data[]`, ArgFixed, ".data[]", ".data[]"},
		{`x a#b`, ArgFixed, "a#b", "a#b"},
		{`x $FLAGS`, ArgOne, "", ""},
		// These are several words in quotes as well.
		{`x repos/$r[1]`, ArgUnknown, "repos/[1]", ""},
		{`x repos/${a[@]}`, ArgUnknown, "repos/", ""},
		{`x repos/$@`, ArgUnknown, "repos/", ""},
		{`x repos/$=r`, ArgUnknown, "repos/$=r", ""},
		{`x "repos/$r[@]"`, ArgUnknown, "repos/[@]", ""},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			file, word := wordAfterX(t, tc.cmd)
			got := TakeCensus(file).ArgIfQuoted(word)
			if want := (Arg{Kind: tc.kind, Text: tc.text, Lead: tc.lead}); got != want {
				t.Errorf("ArgIfQuoted = %+v, want %+v", got, want)
			}
		})
	}
}

// TestWordText pins what makes a pinned variable's value untrustworthy.
func TestWordText(t *testing.T) {
	cases := []struct {
		cmd  string
		text string
		ok   bool
	}{
		{`V=abc; x $V/y`, "abc/y", true},
		{`V=abc; x "p/$V"`, "p/abc", true},
		{`trap 'echo bye' EXIT; V=abc; x $V`, "abc", true},
		// zsh reads a subscript or modifier after an unbraced name.
		{`V=abc; x $V[2,3]`, "", false},
		{`V=a/b; x "$V:t"`, "", false},
		{`V=abc; x "${V}:t"`, "abc:t", true},
		// Unquoted and empty, the word is no argument at all.
		{`E=''; x $E`, "", false},
		{`E=''; x "$E"`, "", true},
		// zsh splits an unquoted value at a NUL, which the decoded text ends at.
		{`M=$'GET\0-XDELETE'; x $M`, "", false},
		{`M=$'GET\x00-XDELETE'; x "$M"`, "", false},
		// Code stored to run later can rebind anything.
		{`trap 'V=x' DEBUG; V=abc; x $V`, "", false},
		{`functions[f]='V=x'; V=abc; f; x $V`, "", false},
		// zsh rewrites a tied scalar when its array is assigned.
		{`CDPATH=/a; cdpath=(/b); x "$CDPATH"`, "", false},
		// Past the head of an && chain an assignment runs only if what precedes
		// it succeeded: a later statement may see the inherited value instead.
		// Within the chain it is certain.
		{`false && V=abc; x "$V"`, "", false},
		{`false && V=abc || :; x "$V"`, "", false},
		{`V=abc && false; x "$V"`, "abc", true},
		{`true && V=abc && x "$V"`, "abc", true},
		// zsh skips an assignment whose redirect fails.
		{`V=abc >/nonexistent/f; x "$V"`, "", false},
		// A heredoc body expands when its command runs, before what follows
		// that command on its line.
		{"cat <<EOF; V=abc\n$(x \"$V\")\nEOF\n", "", false},
		{"V=abc; cat <<EOF\n$(x \"$V\")\nEOF\n", "abc", true},
		// Variables the shell owns: bash ignores FUNCNAME=, and in zsh PS1,
		// PROMPT and prompt are one parameter.
		{`FUNCNAME=abc; x "$FUNCNAME"`, "", false},
		{`PROMPT=abc; x "$PROMPT"`, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			file, word := wordAfterX(t, tc.cmd)
			if text, ok := TakeCensus(file).WordText(word); text != tc.text || ok != tc.ok {
				t.Errorf("WordText = %q, %v; want %q, %v", text, ok, tc.text, tc.ok)
			}
		})
	}
}

// wordAfterX parses cmd and returns the word following its `x` command.
func wordAfterX(t *testing.T, cmd string) (*syntax.File, *syntax.Word) {
	t.Helper()
	file, ok := Parse(cmd).File()
	if !ok {
		t.Fatalf("Parse(%q) did not produce an AST", cmd)
	}
	word, hit := FirstCall(file, func(c *syntax.CallExpr) (*syntax.Word, bool) {
		if len(c.Args) != 2 || WordLit(c.Args[0]) != "x" {
			return nil, false
		}
		return c.Args[1], true
	})
	if !hit {
		t.Fatalf("no `x word` call in %q", cmd)
	}
	return file, word
}

func TestInvocation(t *testing.T) {
	cases := []struct {
		cmd  string
		name string
		rest []string
	}{
		{`git push`, "git", []string{"push"}},
		{`/usr/bin/git push`, "/usr/bin/git", []string{"push"}},
		{`\git push`, "git", []string{"push"}},
		{`"git" push`, "git", []string{"push"}},
		{`sudo git push`, "git", []string{"push"}},
		{`sudo -u deploy git push`, "git", []string{"push"}},
		{`sudo -n -u deploy -- git push`, "git", []string{"push"}},
		{`env FOO=1 BAR=2 git push`, "git", []string{"push"}},
		// env still reads assignments after `--`.
		{`env -- FOO=1 git push`, "git", []string{"push"}},
		{`env -i -- FOO=1 BAR=2 git push`, "git", []string{"push"}},
		{`env -u FOO git push`, "git", []string{"push"}},
		{`sudo env FOO=1 command git push`, "git", []string{"push"}},
		{`nohup git push`, "git", []string{"push"}},
		// timeout takes its duration before the command word.
		{`timeout 30 git push`, "git", []string{"push"}},
		{`timeout -k 5 30 git push`, "git", []string{"push"}},
		{`timeout --kill-after=5 -s KILL 30s git push`, "git", []string{"push"}},
		{`timeout --foreground 30 git push`, "git", []string{"push"}},
		{`gtimeout 30 git push`, "git", []string{"push"}},
		{`sudo timeout 30 env FOO=1 git push`, "git", []string{"push"}},
		{`timeout 30`, "", nil},
		{`timeout`, "", nil},
		// getopt_long takes a long flag cut short, value and all.
		{`timeout --sig KILL 5 git push`, "git", []string{"push"}},
		{`timeout --s KILL 5 git push`, "git", []string{"push"}},
		{`timeout --kill 5 30 git push`, "git", []string{"push"}},
		{`timeout --sig=KILL 5 git push`, "git", []string{"push"}},
		{`env --unset FOO git push`, "git", []string{"push"}},
		{`env --un FOO git push`, "git", []string{"push"}},
		{`sudo --us root git push`, "git", []string{"push"}},
		// zsh's precommand modifiers, and programs that only adjust how the
		// command runs.
		{`repeat 3 git push`, "git", []string{"push"}},
		// A flag the guard cannot read is not given the next word as a value.
		{`env "-C$X" git push`, "git", []string{"push"}},
		{`noglob git push`, "git", []string{"push"}},
		{`nocorrect noglob git push`, "git", []string{"push"}},
		{`- git push`, "git", []string{"push"}},
		{`nice -n 10 git push`, "git", []string{"push"}},
		{`nice -10 git push`, "git", []string{"push"}},
		{`stdbuf -oL -e 0 git push`, "git", []string{"push"}},
		{`caffeinate -i -t 60 git push`, "git", []string{"push"}},
		// A value flag ending a short cluster takes the next word.
		{`env -iu FOO git push`, "git", []string{"push"}},
		{`sudo -Eu root git push`, "git", []string{"push"}},
		{`env -uFOO git push`, "git", []string{"push"}},
		{`exec -ca name git push`, "git", []string{"push"}},
		// A lone dash is env's -i.
		{`env - git push`, "git", []string{"push"}},
		// A cluster ends at its first value flag, so a value ending in another
		// value letter is not read as a second flag.
		{`sudo -cu git push`, "git", []string{"push"}},
		{`doas -au git push`, "git", []string{"push"}},
		{`sudo --user root git push`, "git", []string{"push"}},
		// No command word to find.
		{`sudo`, "", nil},
		{`sudo -u deploy`, "", nil},
		{`$CMD push`, "", nil},
		{`sudo $CMD push`, "", nil},
		// A lookup runs nothing.
		{`command -v aws`, "", nil},
		{`command -pV aws`, "", nil},
		// Not a wrapper: the command's arguments come from stdin.
		{`xargs git push`, "xargs", []string{"git", "push"}},
	}

	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			name, rest := invocation(t, tc.cmd)
			if name != tc.name {
				t.Errorf("name = %q, want %q", name, tc.name)
			}
			if len(rest) != len(tc.rest) {
				t.Fatalf("rest = %q, want %q", rest, tc.rest)
			}
			for i := range rest {
				if rest[i] != tc.rest[i] {
					t.Errorf("rest = %q, want %q", rest, tc.rest)
					break
				}
			}
		})
	}
}

// TestInvocationRefusesWordsItCannotRead pins the fail-open edge: a wrapper
// argument that renders empty stops the search rather than being read as the
// command word, so `sudo $CMD` does not report "".
func TestInvocationRefusesWordsItCannotRead(t *testing.T) {
	for _, cmd := range []string{`$(which git) push`, `"" push`} {
		if name, _ := invocation(t, cmd); name != "" {
			t.Errorf("Invocation(%q) name = %q, want empty", cmd, name)
		}
	}
}

func TestWorkDirs(t *testing.T) {
	const cwd = "/home/me/app"
	cases := []struct {
		cmd   string
		cwd   string
		dirs  []string
		known bool
	}{
		{`ls`, cwd, []string{cwd}, true},
		{`ls`, "", nil, false},
		{`ls`, "rel", nil, false},
		{`cd /srv/x && ls`, cwd, []string{cwd, "/srv/x"}, true},
		{`(cd /srv/x/ && ls); cd -P /srv/y`, cwd, []string{cwd, "/srv/x", "/srv/y"}, true},
		{`cd /home/me/app && ls`, cwd, []string{cwd}, true},
		{`builtin cd /srv/x`, cwd, []string{cwd, "/srv/x"}, true},
		{`command cd /srv/x`, cwd, []string{cwd, "/srv/x"}, true},
		{`noglob cd /srv/x`, cwd, []string{cwd, "/srv/x"}, true},
		// Behind a wrapper that runs a program, cd is /usr/bin/cd in a child
		// process and the shell stays where it is -- unless a function took
		// the wrapper's name, so where the shell ends up is not known.
		{`env cd /srv/x`, cwd, nil, false},
		{`nohup cd /srv/x`, cwd, nil, false},
		{`timeout 5 cd /srv/x`, cwd, nil, false},
		{`sudo pushd /srv/x`, cwd, nil, false},
		{`env() { "$@"; }; env cd /srv/x; bash -c 'rm -rf Documents'`, cwd, nil, false},
		// A command word the guard cannot read may be cd, whether it comes
		// from a variable or from a function's arguments.
		{`X=cd; $X /srv/x`, cwd, nil, false},
		{`try() { "$@"; }; try cd /srv/x`, cwd, nil, false},
		{`"$BIN/tool" build`, cwd, []string{cwd}, true},
		{`pushd /srv/x && popd`, cwd, []string{cwd, "/srv/x"}, true},
		{`pushd +1`, cwd, []string{cwd}, true},
		{`pushd`, cwd, []string{cwd}, true},
		{`env -C /srv/x ls`, cwd, []string{cwd, "/srv/x"}, true},
		{`env --chdir=/srv/x ls`, cwd, []string{cwd, "/srv/x"}, true},
		{`env -iC /srv/x ls`, cwd, []string{cwd, "/srv/x"}, true},
		{`env -iC/srv/x ls`, cwd, []string{cwd, "/srv/x"}, true},
		{`env "-$X" rm -rf build`, cwd, nil, false},
		{`env "--$X" rm -rf build`, cwd, nil, false},
		{`env -i$X rm -rf build`, cwd, nil, false},
		{`sudo -D /srv/x ls`, cwd, []string{cwd, "/srv/x"}, true},
		{`cd src`, cwd, nil, false},
		{`cd ./sub && cd ..`, cwd, []string{cwd, cwd + "/sub", "/home/me"}, true},
		{`cd /srv/x && cd ../y`, cwd, []string{cwd, "/srv/x", "/home/me/y", "/srv/y"}, true},
		{`for d in a; do cd ..; done`, cwd, nil, false},
		{`f() { cd ..; }`, cwd, nil, false},
		{`eval cd /`, cwd, nil, false},
		{`. ./env.sh`, cwd, nil, false},
		{`cd`, cwd, nil, false},
		{`cd -`, cwd, nil, false},
		{`cd ~/dev`, cwd, nil, false},
		{`cd "$D"`, cwd, nil, false},
		{`cd /srv/$D`, cwd, nil, false},
		{`cd old new`, cwd, nil, false},
		{`env -C "$D" ls`, cwd, nil, false},
		{`echo $(cd /srv/x)`, cwd, []string{cwd, "/srv/x"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			file, ok := Parse(tc.cmd).File()
			if !ok {
				t.Fatalf("Parse(%q) failed", tc.cmd)
			}
			dirs, known := WorkDirs(file, tc.cwd)
			if known != tc.known || !slices.Equal(dirs, tc.dirs) {
				t.Errorf("WorkDirs(%q, %q) = %q, %v; want %q, %v", tc.cmd, tc.cwd, dirs, known, tc.dirs, tc.known)
			}
		})
	}
}

// TestFirstCallWalksTheWholeTree pins the traversal the rules that use it rely
// on: a call nested in a subshell, pipeline, or command substitution is found.
func TestFirstCallWalksTheWholeTree(t *testing.T) {
	for _, cmd := range []string{
		`(aws s3 ls)`,
		`echo x | aws s3 ls`,
		`true && aws s3 ls`,
		`echo $(aws s3 ls)`,
		`{ aws s3 ls; }`,
	} {
		file, ok := Parse(cmd).File()
		if !ok {
			t.Fatalf("Parse(%q) failed", cmd)
		}
		_, hit := FirstCall(file, func(c *syntax.CallExpr) (bool, bool) {
			if len(c.Args) == 0 {
				return false, false
			}
			return true, CommandName(WordLit(c.Args[0])) == "aws"
		})
		if !hit {
			t.Errorf("FirstCall did not find aws in %q", cmd)
		}
	}
}

// TestFirstCallStopsAtTheFirstMatch keeps the short-circuit honest: the rules
// report the first guarded call, not the last.
func TestFirstCallStopsAtTheFirstMatch(t *testing.T) {
	file, ok := Parse(`alpha; beta; gamma`).File()
	if !ok {
		t.Fatal("parse failed")
	}
	visited := 0
	got, hit := FirstCall(file, func(c *syntax.CallExpr) (string, bool) {
		visited++
		name := WordLit(c.Args[0])
		return name, name == "beta"
	})
	if !hit || got != "beta" {
		t.Fatalf("got (%q, %v), want (beta, true)", got, hit)
	}
	if visited != 2 {
		t.Errorf("visited %d calls, want 2 -- the walk should stop at the match", visited)
	}
}

// embedded parses cmd and returns the scripts it hands to a nested shell.
func embedded(t *testing.T, cmd string) []string {
	t.Helper()
	file, ok := Parse(cmd).File()
	if !ok {
		t.Fatalf("Parse(%q) did not produce an AST", cmd)
	}
	return EmbeddedScripts(file)
}

func TestEmbeddedScripts(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want []string
	}{
		{"bare -c", `bash -c 'rm -rf ~'`, []string{"rm -rf ~"}},
		{"sh", `sh -c "aws s3 ls"`, []string{"aws s3 ls"}},
		{"bundled short flags", `sh -ec 'git push --force'`, []string{"git push --force"}},
		{"login shell", `bash -lc 'cat .env'`, []string{"cat .env"}},
		{"path-prefixed shell", `/bin/bash -c 'ls'`, []string{"ls"}},
		{"behind a wrapper", `sudo -u deploy bash -c 'ls'`, []string{"ls"}},
		{"flag taking an operand", `bash -o pipefail -c 'ls'`, []string{"ls"}},
		{"long option first", `bash --norc -c 'ls'`, []string{"ls"}},
		{"nested in a pipeline", `echo x | bash -c 'ls'`, []string{"ls"}},
		{"two scripts", `bash -c 'ls'; sh -c 'pwd'`, []string{"ls", "pwd"}},
		{"nested shells", `bash -c 'sh -c "ls"'`, []string{`sh -c "ls"`, "ls"}},
		{"eval", `eval 'rm -rf ~'`, []string{"rm -rf ~"}},
		{"eval joins its words", `eval git push origin main`, []string{"git push origin main"}},
		{"eval behind builtin", `builtin eval 'ls'`, []string{"ls"}},
		{"eval after --", `eval -- 'ls'`, []string{"ls"}},
		{"eval holding a nested shell", `eval "bash -c 'ls'"`, []string{`bash -c 'ls'`, "ls"}},
		{"trap action", `trap 'rm -rf "$tmp"' EXIT`, []string{`rm -rf "$tmp"`}},
		{"trap action after --", `trap -- 'ls' INT TERM`, []string{"ls"}},
		{"trap action after an unknown word", `trap $OPTS 'ls' EXIT`, []string{"ls"}},
		{"trap action in a subshell", `(trap 'aws s3 ls' 0 SIGINT; true)`, []string{"aws s3 ls"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := embedded(t, tc.cmd)
			if len(got) != len(tc.want) {
				t.Fatalf("EmbeddedScripts(%q) = %q, want %q", tc.cmd, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("script %d = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestRelayedCommands covers a function that runs its arguments as a command:
// each call of it hands over the command those arguments spell, which is
// otherwise one function call no guard has a rule for.
func TestRelayedCommands(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want []string
	}{
		{"all arguments", `try() { "$@"; }; try git push --force origin main`, []string{"git push --force origin main"}},
		{
			"in a retry loop", `try() { local n=0; until "$@"; do n=$((n+1)); [ $n -ge 5 ] && return 1; done; }; try rm -rf /srv/x`,
			[]string{"rm -rf /srv/x"},
		},
		{"behind a wrapper in the body", `bg() { nohup "$@" & }; bg aws s3 rm s3://b/k`, []string{"aws s3 rm s3://b/k"}},
		{"first argument as the command", `r() { "$1" "${@:2}"; }; r gh repo delete o/r`, []string{"gh repo delete o/r"}},
		{
			"command taken from an argument", `r() { local c=$1; shift; $c "$@"; }; r git push origin main`,
			[]string{"git push origin main"},
		},
		{"quoting is kept", `try() { "$@"; }; try git commit -m "a; rm -rf /"`, []string{`git commit -m "a; rm -rf /"`}},
		{"expansions are kept", `try() { "$@"; }; try git -C "$M" push origin "$B"`, []string{`git -C "$M" push origin "$B"`}},
		{"called behind a wrapper", `try() { "$@"; }; noglob try git push origin main`, []string{"git push origin main"}},
		{"called with a quoted name", `try() { "$@"; }; "try" git push origin main`, []string{"git push origin main"}},
		{"a relay handed to itself", `try() { "$@"; }; try try git push origin main`, []string{"git push origin main"}},
		{
			"through a second function", `try() { "$@"; }; twice() { try "$@"; try "$@"; }; twice git push origin main`,
			[]string{`"$@"`, `"$@"`, "git push origin main"},
		},
		{
			"a nested shell handed over", `try() { "$@"; }; try bash -c 'git push origin main'`,
			[]string{`bash -c 'git push origin main'`, "git push origin main"},
		},
		// Unquoted, the argument is split into the command and its arguments.
		{
			"unquoted, so one argument is a whole command", `r() { $1; }; r "git push origin main"`,
			[]string{`"git push origin main"`, "git push origin main"},
		},
		{
			"unquoted through a second function", `r() { "$@"; }; s() { r $1; }; s "git push origin main"`,
			[]string{"$1", `"git push origin main"`, "git push origin main"},
		},

		// A function can drop arguments before it runs the rest, so the
		// command may start at any of them.
		{
			"a count in front", `retry() { local n=$1; shift; until "$@"; do sleep 1; done; }; retry 3 git push --force origin main`,
			[]string{"git push --force origin main"},
		},
		{"a directory in front", `in_dir() { cd "$1" && shift && "$@"; }; in_dir /srv rm -rf .`, []string{"rm -rf ."}},
		{"a slice of the arguments", `try() { "${@:2}"; }; try x gh repo delete o/r`, []string{"gh repo delete o/r"}},
		// A function can run its arguments as code and not as a command word.
		{"eval of the arguments", `try() { eval "$@"; }; try git push origin main`, []string{"git push origin main"}},
		{
			"eval joins what was quoted", `try() { eval "$*"; }; try git commit -m "a; rm -rf /"`,
			[]string{"git commit -m a; rm -rf /"},
		},
		{"a shell given an argument as its script", `try() { sh -c "$1"; }; try 'git push origin main'`, []string{"git push origin main"}},
		{
			"a shell in a variable given an argument as its script", `try() { "$SHELL" -c "$1"; }; try 'git push origin main'`,
			[]string{"git push origin main"},
		},
		{
			"a shell that runs its own arguments", `try() { bash -c '"$@"' _ "$@"; }; try git push origin main`,
			[]string{"git push origin main"},
		},
		// The definition and the call can sit in different scripts of the
		// one command.
		{"called from an eval", `try() { "$@"; }; eval 'try git push origin main'`, []string{"git push origin main"}},
		{"called from a trap", `try() { "$@"; }; trap 'try git push origin main' EXIT`, []string{"git push origin main"}},
		{
			"called from a child shell it was exported to", `try() { "$@"; }; export -f try; bash -c "try git push origin main"`,
			[]string{"git push origin main"},
		},
		{"defined in an eval", `eval 'try() { "$@"; }'; try git push origin main`, []string{"git push origin main"}},
		// However many times it is handed to itself: neither the nesting cap
		// nor the cap on where a command may start is spent on its own name.
		{
			"a relay handed to itself many times", `try() { "$@"; }; ` + strings.Repeat("try ", 300) + `git push origin main`,
			[]string{"git push origin main"},
		},
		// A shell's -c script is handed arguments too.
		{"a -c script that runs its arguments", `bash -c '"$@"' _ git push origin main`, []string{"git push origin main"}},
		{"a -c script that execs its arguments", `sh -c 'exec "$@"' sh gh repo delete o/r`, []string{"gh repo delete o/r"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := embedded(t, tc.cmd)
			for _, want := range tc.want {
				if !slices.Contains(got, want) {
					t.Errorf("EmbeddedScripts(%q) = %q, want it to hold %q", tc.cmd, got, want)
				}
			}
		})
	}

	// What a relay is not: nothing is judged for these but a -c script itself.
	plain := []struct {
		name string
		cmd  string
		want []string
	}{
		{"a function that only passes its arguments on", `say() { echo "$@"; }; say git push origin main`, nil},
		{"a program named by a path", `run() { "$BIN/tool" "$@"; }; run git push origin main`, nil},
		{"called with nothing", `try() { "$@"; }; try`, nil},
		{"no such function", `try git push origin main`, nil},
		{"a -c script that only prints its arguments", `bash -c 'echo "$1"' _ "git push origin main"`, []string{`echo "$1"`}},
	}
	for _, tc := range plain {
		t.Run(tc.name, func(t *testing.T) {
			if got := embedded(t, tc.cmd); !slices.Equal(got, tc.want) {
				t.Errorf("EmbeddedScripts(%q) = %q, want %q", tc.cmd, got, tc.want)
			}
		})
	}

	// A quoted argument is not split for a function that keeps it quoted, so
	// a commit message is not read as commands.
	t.Run("quoted arguments stay whole", func(t *testing.T) {
		const cmd = `try() { "$@"; }; try git commit -m "a; rm -rf /"`
		for _, s := range embedded(t, cmd) {
			if file, ok := Parse(s).File(); !ok || len(file.Stmts) != 1 {
				t.Errorf("EmbeddedScripts(%q) holds %q, which is more than one command", cmd, s)
			}
		}
	})
}

// TestWordSourceMatchesPrinter pins wordSource's shortcut for a lone literal
// to what the shell printer writes for the same word.
func TestWordSourceMatchesPrinter(t *testing.T) {
	cmd := "echo plain -exec a\\ b \\$x 'q' \"d $v\" *.go ~/x {a,b} k=v \\\n cont $'\\t' \"$(id)\" ${p#*:} a\"b\"c '{}' {} + ';'"
	file, ok := Parse(cmd).File()
	if !ok {
		t.Fatalf("Parse(%q) did not produce an AST", cmd)
	}
	call, isCall := file.Stmts[0].Cmd.(*syntax.CallExpr)
	if !isCall {
		t.Fatalf("Parse(%q) is not a single call", cmd)
	}
	for _, w := range call.Args {
		var sb strings.Builder
		if err := syntax.NewPrinter().Print(&sb, w); err != nil {
			t.Fatalf("printing %q: %v", WordLit(w), err)
		}
		if got := wordSource(w); got != sb.String() {
			t.Errorf("wordSource() = %q, want the printer's %q", got, sb.String())
		}
	}
}

// TestEmbeddedScriptsIgnoresNonScripts pins what must not be read as a shell
// script: a command that is not a shell, a shell running a file rather than a
// -c string, a -c argument that is pure expansion, and a -c with nothing after
// it. Reading any of them would report calls the command does not make.
func TestEmbeddedScriptsIgnoresNonScripts(t *testing.T) {
	for _, cmd := range []string{
		`ls -c`,
		`python -c 'import os'`,
		`bash deploy.sh`,
		`bash -- -c 'ls'`,
		`bash -c "$CMD"`,
		`bash -c`,
		`bash`,
		`eval`,
		`eval "$(direnv export zsh)"`,
		`trap`,
		`trap - EXIT`,
		`trap '' INT`,
		`trap -p EXIT`,
		`trap -l`,
		`trap EXIT SIGTERM 15 RTMIN+1`,
		`trap "$ACTION" EXIT`,
		`echo eval 'rm -rf ~'`,
	} {
		if got := embedded(t, cmd); len(got) != 0 {
			t.Errorf("EmbeddedScripts(%q) = %q, want none", cmd, got)
		}
	}
}

// TestEmbeddedScriptsStopsAtMaxDepth keeps a hostile payload from making the
// walk unbounded. The scripts up to the cap are still returned.
func TestEmbeddedScriptsStopsAtMaxDepth(t *testing.T) {
	cmd := "rm -rf ~"
	for range maxEmbedDepth + 3 {
		cmd = "bash -c " + strconv.Quote(cmd)
	}
	if got := len(embedded(t, cmd)); got != maxEmbedDepth {
		t.Errorf("EmbeddedScripts returned %d scripts, want %d", got, maxEmbedDepth)
	}
}

// TestEmbeddedScriptDropsExpansions documents the WordLit rendering: an
// interpolated script keeps its literal text and loses the expansion, so the rm
// is still seen and its target is not invented.
func TestEmbeddedScriptDropsExpansions(t *testing.T) {
	got := embedded(t, `bash -c "rm -rf $DIR"`)
	if len(got) != 1 || got[0] != "rm -rf " {
		t.Fatalf("EmbeddedScripts = %q, want [\"rm -rf \"]", got)
	}
}

// TestEmbeddedScriptResolvesQuoteEscapes pins the one place scriptText differs
// from WordLit: the script is handed to another parser, so the escapes the
// outer shell strips must be stripped here too or the inner quoting no longer
// balances.
func TestEmbeddedScriptResolvesQuoteEscapes(t *testing.T) {
	got := embedded(t, `bash -c "grep \"a b\" file"`)
	if len(got) != 1 || got[0] != `grep "a b" file` {
		t.Fatalf("EmbeddedScripts = %q, want [%q]", got, `grep "a b" file`)
	}
}
