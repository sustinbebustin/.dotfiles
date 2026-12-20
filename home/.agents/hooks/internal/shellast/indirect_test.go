package shellast

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

// TestIndirectCommands covers a command that is not written where it runs:
// held in a variable, handed to a program that runs its operands, or fed to
// a shell on its standard input.
func TestIndirectCommands(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want []string
	}{
		// A command word that is a variable runs what the variable holds.
		{"a command name in a variable", `G=gh; $G api -X DELETE /repos/o/r`, []string{"gh api -X DELETE /repos/o/r"}},
		{
			"a command and its flags in a variable", `GIT="git -C /srv/x"; $GIT push --force origin main`,
			[]string{"git -C /srv/x push --force origin main"},
		},
		{"a quoted variable", `G=git; "$G" push origin main`, []string{"git push origin main"}},
		{"a braced variable", `G=git; ${G} push origin main`, []string{"git push origin main"}},
		{"a whole command in a variable", `cmd="git push --force origin main"; $cmd`, []string{"git push --force origin main"}},
		{"a value that holds an expansion", `GIT="git -C $M"; $GIT reset --hard`, []string{"git -C $M reset --hard"}},
		{"an array", `c=(git push --force origin main); "${c[@]}"`, []string{"git push --force origin main"}},
		{"a loop variable", `for t in ls git; do $t push origin main; done`, []string{"git push origin main"}},
		{"a local", `f() { local g=git; $g push origin main; }; f`, []string{"git push origin main"}},
		{"through a second variable", `A=git; B=$A; $B push origin main`, []string{"git push origin main"}},
		{
			"a value built from a second variable", `M=/srv/x; G="git -C $M"; $G push origin main`,
			[]string{"git -C /srv/x push origin main"},
		},
		{"behind a wrapper", `G=git; sudo $G push origin main`, []string{"git push origin main"}},
		{"a function's argument as the command", `r() { $1 push --force origin main; }; r git`, []string{"git push --force origin main"}},
		// A trimmed value is the text the shell leaves.
		{
			"a command trimmed out of a loop item", `for p in "echo:hi" "rm:-rf"; do ${p%%:*} ${p#*:} /srv/x; done`,
			[]string{"rm -rf /srv/x"},
		},
		{"the shortest and longest suffix", `p=git:push:main; ${p%:*} ${p%%:*}`, []string{"git:push git"}},
		{"the shortest and longest prefix", `p=a/b/rm; ${p##*/} ${p#*/}`, []string{"rm b/rm"}},
		{"a ? pattern", `p=xrm; ${p#?}`, []string{"rm"}},
		{"a pattern that does not match", `p=rm; ${p%.sh}`, []string{"rm"}},
		// So does code built from one.
		{"eval of a variable", `cmd="git push --force origin main"; eval "$cmd"`, []string{"git push --force origin main"}},
		{"a shell given a variable as its script", `cmd="rm -rf /srv/x"; bash -c "$cmd"`, []string{"rm -rf /srv/x"}},
		{"a variable inside a script", `B=main; bash -c "git push origin $B"`, []string{"git push origin main"}},
		{"a trap of a variable", `cmd="rm -rf /srv/x"; trap "$cmd" EXIT`, []string{"rm -rf /srv/x"}},

		// Programs that run their operands as a command.
		{"xargs", `echo origin main | xargs git push --force`, []string{"git push --force"}},
		{"xargs with flags", `ls | xargs -n1 -P4 rm -rf`, []string{"rm -rf"}},
		{"xargs behind a wrapper", `ls | sudo xargs rm -rf`, []string{"rm -rf"}},
		// With -I each operand is one word in a place the text shows.
		{"xargs -I", `ls | xargs -n1 -I{} rm -rf {}`, []string{`rm -rf "${xargs_item}"`}},
		{"xargs -I inside a word", `ls | xargs -I{} gh api repos/o/r/tags/{} --jq .sha`, []string{`gh api repos/o/r/tags/"${xargs_item}" --jq .sha`}},
		{"xargs -I inside quotes", `ls | xargs -I % rm -rf '/srv/x/%'`, []string{`rm -rf /srv/x/"${xargs_item}"`}},
		{"xargs --replace", `ls | xargs --replace git push origin {}`, []string{`git push origin "${xargs_item}"`}},
		{"xargs -I after other options", `ls | xargs -0 -n 1 -I{} rm -rf {}`, []string{`rm -rf "${xargs_item}"`}},
		// xargs never writes an operand over the name of the command.
		{"xargs -I naming the command", `echo x | xargs -I rm rm -rf /srv/x`, []string{"rm -rf /srv/x"}},
		{"xargs -I naming a shell", `echo x | xargs -I sh sh -c 'rm -rf /srv/x'`, []string{"rm -rf /srv/x"}},
		// An option's operand is not an option: -E takes "-I" as its string.
		{"xargs -I as another option's operand", `echo x | xargs -E -I git push --force origin`, []string{"git push --force origin"}},
		{"xargs -J", `echo x | xargs -J m rm -rf /srv/x`, []string{"rm -rf /srv/x"}},
		{"xargs after --", `ls | xargs -- git push --force`, []string{"git push --force"}},
		// The words of `set --` are the arguments "$@" then runs.
		{"the arguments set and run", `set -- git push --force origin main; "$@"`, []string{"git push --force origin main"}},
		// The words after the command are filled in as well.
		{"a command spread over its arguments", `set -- rm -rf /srv/x; $1 $2 $3`, []string{"rm -rf /srv/x"}},
		{"a quoted value stays one word", `G=git; M="a b"; $G commit -m "$M"`, []string{`git commit -m 'a b'`}},
		{
			"a value that reads a longer name", `P="git push --force origin $PR_BRANCH"; $P`,
			[]string{"git push --force origin $PR_BRANCH"},
		},
		// A command word built around a variable.
		{"a variable beside empty quotes", `G=git; $G'' push origin main`, []string{"git push origin main"}},
		{"a variable that is part of the name", `G=gi; ${G}t push origin main`, []string{"git push origin main"}},
		{"an array element", `a[0]=git; ${a[0]} push origin main`, []string{"git push origin main"}},
		{"an array element, as zsh writes it", `a=(git x); $a[1] push origin main`, []string{"git push origin main"}},
		{"a default value", `${G:-git} push origin main`, []string{"git push origin main"}},
		// Other ways a variable is given a value.
		{"a value appended to", `G=g; G+=it; $G push origin main`, []string{"git push origin main"}},
		{"a value assigned in an expansion", `: ${G:=git}; $G push origin main`, []string{"git push origin main"}},
		{"a value printed into a variable", `printf -v G git; $G push origin main`, []string{"git push origin main"}},
		{"a value assigned in an eval", `eval 'G=git'; $G push origin main`, []string{"git push origin main"}},
		{"a value split on IFS", `IFS=,; G=git,push,--force,origin,main; $G`, []string{"git push --force origin main"}},
		{"a value with escapes", `G=$'g\x69t'; $G push origin main`, []string{"git push origin main"}},
		{"a script with escapes", `eval $'g\x69t push --force origin main'`, []string{"git push --force origin main"}},
		{"a shell's script with escapes", `bash -c $'g\x69t push origin main'`, []string{"git push origin main"}},
		// Other ways a shell is fed a script.
		{"a shell told to read standard input", `echo 'gh repo delete o/r --yes' | bash -`, []string{"gh repo delete o/r --yes"}},
		{"a shell with an option that takes a file", `echo 'git push origin main' | bash --rcfile /dev/null`, []string{"git push origin main"}},
		{"a shell given standard input as its file", `bash /dev/stdin <<< 'git push origin main'`, []string{"git push origin main"}},
		{"a shell given another descriptor as its file", `bash /dev/fd/3 3<<< 'git push origin main'`, []string{"git push origin main"}},
		{"source of standard input after --", `source -- /dev/stdin <<< 'git push origin main'`, []string{"git push origin main"}},
		{"a shell reading a process substitution", `bash < <(echo 'git push origin main')`, []string{"git push origin main"}},
		{"a block piped to a shell", `{ echo 'git push origin main'; } | sh`, []string{"git push origin main"}},
		{"a subshell piped to a shell", `(echo 'git push origin main') | sh`, []string{"git push origin main"}},
		{"text piped to a shell in a subshell", `echo 'git push origin main' | (sh)`, []string{"git push origin main"}},
		{"text piped through tee", `echo 'git push origin main' | tee log | sh`, []string{"git push origin main"}},
		{"a variable piped to a shell", `cmd='gh repo delete o/r --yes'; echo "$cmd" | bash`, []string{"gh repo delete o/r --yes"}},
		{"a variable as a here-string", `cmd='git push origin main'; bash <<< "$cmd"`, []string{"git push origin main"}},
		{"a variable in a heredoc", "cmd='git push origin main'; bash <<EOF\n$cmd\nEOF", []string{"git push origin main\n"}},
		// A heredoc keeps a backslash before a double quote.
		{"a heredoc with escaped quotes", "bash <<EOF\necho \\\" ; rm -rf /srv/x ; echo \\\"\nEOF", []string{"echo \\\" ; rm -rf /srv/x ; echo \\\"\n"}},
		{"printf with a format", `printf '%s%s\n' 'r' 'm -rf /srv/x' | sh`, []string{"rm -rf /srv/x"}},
		{"printf with escapes", `printf 'g\151t push --force origin main\n' | sh`, []string{"git push --force origin main"}},
		{"echo with escapes", `echo 'g\x69t push origin main' | sh`, []string{"git push origin main"}},
		// A function that feeds its arguments to something that runs them.
		{"a function that pipes its arguments to a shell", `try() { echo "$*" | sh; }; try git push --force origin main`, []string{"git push --force origin main"}},
		{"a function that feeds its arguments to a shell", `try() { sh <<< "$*"; }; try git push --force origin main`, []string{"git push --force origin main"}},
		{"a function that hands its arguments to find", `try() { find . -maxdepth 0 -exec "$@" \; ; }; try git push --force origin main`, []string{"git push --force origin main"}},
		{"env -S bundled with another flag", `env -vS 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"env -S after an option with an operand", `env -u X -S 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"find -exec", `find . -name '*.md' -exec git push --force origin main \;`, []string{"git push --force origin main"}},
		{"find -exec on what it finds", `find /srv/x -name '*.orig' -exec chmod -R 777 {} +`, []string{"chmod -R 777 /srv/x"}},
		{"find -exec with no start", `find -name node_modules -exec chmod -R 777 {} +`, []string{"chmod -R 777 ."}},
		{"find -exec with two starts", `find /srv/a "$D" -type d -exec chown -R me {} \;`, []string{"chown -R me /srv/a", `chown -R me "$D"`}},
		{"find -exec below what it finds", `find /srv/x -type d -exec rm -rf '{}/cache' \;`, []string{"rm -rf /srv/x/cache"}},
		{"find -exec rm of more than it finds", `find /srv/x -exec rm -rf {} /srv/y \;`, []string{"rm -rf /srv/x /srv/y"}},
		{"find from a variable set once", `D=/srv/x; find "$D" -exec rm -rf {}/cache \;`, []string{"rm -rf /srv/x/cache"}},
		{"find from a variable set twice", `D=/tmp/x; D=/srv/x; find "$D" -exec rm -rf {}/cache \;`, []string{`rm -rf "$D"/cache`}},
		{"find from a variable read in", `D=/tmp/x; read D; find "$D" -exec rm -rf {}/cache \;`, []string{`rm -rf "$D"/cache`}},
		{"script", `script -q /dev/null git push --force origin main`, []string{"git push --force origin main"}},
		{"source of a process substitution", `source <(echo 'git push --force origin main')`, []string{"git push --force origin main"}},
		{"a shell given a process substitution", `bash <(printf 'rm -rf /srv/x')`, []string{"rm -rf /srv/x"}},
		{"source of standard input", `. /dev/stdin <<< 'git push --force origin main'`, []string{"git push --force origin main"}},
		// Past the places that are written out, one stands for the rest.
		{
			"find -exec with more starts than are written out",
			`find /a1 /a2 /a3 /a4 /a5 /a6 /a7 /a8 /a9 -exec rm -rf {}/cache \;`,
			[]string{"rm -rf /a1/cache", `rm -rf "${find_root}"/cache`},
		},
		{"find -execdir", `find /srv/x -execdir chmod -R 777 {} \;`, []string{"chmod -R 777 /srv/x"}},
		{"find -exec twice", `find . -exec echo {} \; -exec gh repo delete o/r \;`, []string{"echo .", "gh repo delete o/r"}},
		{"find with its own flags first", `find -L /srv/x -exec chmod -R 777 {} +`, []string{"chmod -R 777 /srv/x"}},
		{"env -S", `env -S 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"watch", `watch -n1 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"parallel", `parallel git push --force origin ::: main`, []string{"git push --force origin ::: main"}},

		// A shell reads its script from standard input.
		{"a quoted heredoc", "bash <<'EOF'\ngit push --force origin main\nEOF", []string{"git push --force origin main\n"}},
		{"a heredoc with -s", "bash -s <<EOF\nrm -rf /srv/x\nEOF", []string{"rm -rf /srv/x\n"}},
		{"a heredoc with an expansion", "sh <<EOF\nrm -rf $D/x\nEOF", []string{"rm -rf /x\n"}},
		{"a here-string", `sh <<< 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"echo piped to a shell", `echo 'git push --force origin main' | sh`, []string{"git push --force origin main"}},
		{"echo -e piped to a shell", `echo -e 'git push origin main' | sh`, []string{"git push origin main"}},
		{"printf piped to a shell", `printf '%s\n' 'rm -rf /srv/x' | bash`, []string{"rm -rf /srv/x"}},
		{"a heredoc piped to a shell", "cat <<'EOF' | bash\ngh repo delete o/r --yes\nEOF", []string{"gh repo delete o/r --yes\n"}},
		{"a longer pipeline into a shell", `true | echo 'git push origin main' | zsh -s`, []string{"git push origin main"}},
		{"a shell behind a wrapper", `echo 'git push origin main' | sudo bash`, []string{"git push origin main"}},

		// BSD find ends an -exec at any word that starts with `;`.
		{
			"find -exec ended by a longer word", `find /srv/x -exec true ';x' -exec git push --force origin main ';'`,
			[]string{"git push --force origin main"},
		},
		// An -exec that is some primary's operand hides nothing after it.
		{
			"find -exec as an operand", `find . -name -exec -o -exec git push --force origin main ';'`,
			[]string{"git push --force origin main"},
		},
		{"find -exec out of braces", `find . {-exec,git} push --force origin main ';'`, []string{"git push --force origin main"}},
		// A script judged on its own has the command's values written in.
		{"a flag in a variable, through xargs", `F=-r; echo z | xargs rm $F /srv/x`, []string{"rm -r /srv/x"}},
		{"a flag in a variable, through xargs -I", `F=-r; echo z | xargs -I @ rm $F /srv/x`, []string{"rm -r /srv/x"}},
		{"a flag in a variable, through find", `F=-rf; find /srv/x -exec rm $F {} /srv/y \;`, []string{"rm -rf /srv/x /srv/y"}},
		{"a flag in a variable, through watch", `F=-r; watch rm $F /srv/x`, []string{"rm -r /srv/x"}},
		{"a flag in a variable, through env -S", `F=-r; env -S "rm $F /srv/x"`, []string{"rm -r /srv/x"}},
		{"a find primary in a variable", `D=-delete; find /srv/x $D`, []string{"find /srv/x -delete"}},
		// Values built on themselves, in the order they are written.
		{"a value built on itself", `C=git; C="$C push"; $C origin main`, []string{"git push origin main"}},
		{"an array added to", `C=(git log); C+=(--oneline); "${C[@]}"`, []string{"git log --oneline"}},
		{"printf -v before --", `printf -v C -- '%s' 'git push --force'; $C origin main`, []string{"git push --force origin main"}},
		{"printf -v with the name attached", `printf -vC '%s' 'git push --force'; $C origin main`, []string{"git push --force origin main"}},
		// A shell's options, bundled, with the operands some of them take.
		{"a script after bundled options", `bash -euo pipefail -c 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"a script after -c and its neighbours' operands", `bash -ceo pipefail 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"a script after -c and another option", `bash -c -e 'git push --force origin main'`, []string{"git push --force origin main"}},
		{"standard input after bundled options", `echo 'rm -rf /srv/x' | bash -eo pipefail`, []string{"rm -rf /srv/x"}},
		{"text piped through a block that passes it on", `echo 'rm -rf /srv/x' | { cat; } | bash`, []string{"rm -rf /srv/x"}},
		{"text piped through a subshell that passes it on", `echo 'rm -rf /srv/x' | (cat) | sh`, []string{"rm -rf /srv/x"}},
		{"text piped through cat of standard input", `echo 'rm -rf /srv/x' | cat /dev/stdin | sh`, []string{"rm -rf /srv/x"}},
		{"text piped through cat -", `echo 'rm -rf /srv/x' | cat - | sh`, []string{"rm -rf /srv/x"}},
		// Whatever is first to read the input a command is given may be a
		// shell: one started by a shell's own script, inside a compound
		// command, or in a function the command defines.
		{"a shell started by a shell's script", `sh -c 'sh' <<< 'rm -rf /srv/x'`, []string{"rm -rf /srv/x"}},
		{"a shell inside an if", `if true; then sh; fi <<< 'rm -rf /srv/x'`, []string{"rm -rf /srv/x"}},
		{"a shell inside a loop", `for i in 1; do bash; done <<< 'rm -rf /srv/x'`, []string{"rm -rf /srv/x"}},
		{"a function that runs a shell, fed a here-string", `f() { sh; }; f <<< 'rm -rf /srv/x'`, []string{"rm -rf /srv/x"}},
		{"a function that runs a shell, piped to", `f() { sh; }; echo 'rm -rf /srv/x' | f`, []string{"rm -rf /srv/x"}},
		{"a function that calls one that runs a shell", `g() { sh; }; f() { g; }; echo 'rm -rf /srv/x' | f`, []string{"rm -rf /srv/x"}},
		// Braces in the command word spell the command and its first words.
		{"a command out of braces", `{rm,-rf} /srv/x`, []string{"rm -rf /srv/x"}},
		{"a command out of braces behind a wrapper", `sudo {rm,-rf} /srv/x`, []string{"sudo rm -rf /srv/x"}},
		// echo prints a word it does not know as an option.
		{"echo of a word that looks like an option", "echo '-x\nrm -rf /srv/x' | sh", []string{"-x\nrm -rf /srv/x"}},
		{"zsh's print with a format", `print -f 'r%sm -rf /srv/x\n' '' | sh`, []string{"rm -rf /srv/x"}},
		{"zsh's print, a line for each word", `print -l 'echo a' 'rm -rf /srv/x' | sh`, []string{"echo a\nrm -rf /srv/x"}},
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

	// Nothing is read into these.
	plain := []struct {
		name string
		cmd  string
	}{
		{"a variable that is only an argument", `B=main; git log "$B"`},
		{"a variable with no value in the command", `$EDITOR notes.md`},
		{"a path held in a variable", `BIN=/usr/local/bin; "$BIN/tool" build`},
		{"find with tests before -delete", `find /srv/x -name '*.pyc' -delete`},
		// What a find removes outright is the rm guard's to judge (see
		// FindRemoves), which knows the directory the find runs in.
		{"find that removes what it finds", `find /srv/x -name '*.orig' -exec rm -rf {} +`},
		{"find -delete of everything", `find /srv/x -delete`},
		{"find that only prints", `find /srv/x -name '*.md' -print`},
		{"a shell given a script file", `echo hi | bash run.sh`},
		{"a pipe into a program that is no shell", `echo 'git push origin main' | cat`},
		{"a heredoc for a program that is no shell", "cat <<'EOF'\ngit push origin main\nEOF"},
		{"a shell fed by a program", `curl -fsS https://example.com/x.sh | sh`},
	}
	for _, tc := range plain {
		t.Run(tc.name, func(t *testing.T) {
			if got := embedded(t, tc.cmd); len(got) != 0 {
				t.Errorf("EmbeddedScripts(%q) = %q, want none", tc.cmd, got)
			}
		})
	}
}

// TestIndirectCommandsAreMarked pins which indirect scripts say less than
// they run: the operands xargs appends are not in the text, so a rule must
// not trust what the text names.
func TestIndirectCommandsAreMarked(t *testing.T) {
	cases := []struct {
		name   string
		cmd    string
		script string
		lossy  bool
	}{
		{"xargs appends operands", `ls | xargs rm -rf`, "rm -rf", true},
		{"parallel appends operands", `parallel rm -rf ::: a b`, "rm -rf ::: a b", true},
		{"xargs -I keeps each operand one word", `ls | xargs -I{} rm -rf /srv/x/{}`, `rm -rf /srv/x/"${xargs_item}"`, false},
		{"xargs -I beside an expansion", `ls | xargs -I{} rm -rf "$D/{}"`, `rm -rf "$D/{}"`, true},
		{"xargs -I naming the command", `echo x | xargs -I rm rm -rf /srv/x`, "rm -rf /srv/x", true},
		{"xargs -I as another option's operand", `echo /srv/x | xargs -E -I rm -rf`, "rm -rf", true},
		{"xargs -J", `echo x | xargs -J % rm -rf % /srv/x`, "rm -rf % /srv/x", true},
		// BSD xargs writes operands into the first five arguments that hold
		// the placeholder (or as many as -R says) and leaves the rest.
		{
			"xargs -I in more arguments than are replaced", `echo z | xargs -I -r rm a-r b-r c-r d-r e-r -r /srv/x`,
			"rm a-r b-r c-r d-r e-r -r /srv/x", true,
		},
		{"xargs -I with -R", `echo z | xargs -I -r -R 1 rm x-r -r /srv/x`, "rm x-r -r /srv/x", true},
		{"xargs with an option it does not know", `ls | xargs --frobnicate -I{} rm -rf /srv/x/{}`, "rm -rf /srv/x/{}", true},
		{"find names where it looks", `find /srv/x -exec chmod -R 777 {} +`, "chmod -R 777 /srv/x", false},
		{"find beside an expansion", `find /srv/x -exec rm -rf "$D/{}" \;`, `rm -rf "$D/{}"`, true},
		{"a variable's value is as written", `G=git; $G push origin main`, "git push origin main", false},
		{"a heredoc with an expansion", "sh <<EOF\nrm -rf $D/x\nEOF", "rm -rf /x\n", true},
		{"a quoted heredoc", "sh <<'EOF'\nrm -rf $D/x\nEOF", "rm -rf $D/x\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, ok := Parse(tc.cmd).File()
			if !ok {
				t.Fatalf("Parse(%q) did not produce an AST", tc.cmd)
			}
			nested := NestedScripts(file)
			i := slices.IndexFunc(nested, func(n Nested) bool { return n.Script == tc.script })
			if i < 0 {
				t.Fatalf("NestedScripts(%q) = %+v, want it to hold %q", tc.cmd, nested, tc.script)
			}
			if nested[i].Lossy != tc.lossy {
				t.Errorf("NestedScripts(%q): %q lossy = %v, want %v", tc.cmd, tc.script, nested[i].Lossy, tc.lossy)
			}
		})
	}
}

// TestFindRemoves covers the finds that remove everything they come across,
// which the rm guard judges as a recursive rm of the places searched.
func TestFindRemoves(t *testing.T) {
	cases := []struct {
		name  string
		cmd   string
		roots []string
		ok    bool
	}{
		// find reads its options the way getopt does: bundled, ended by --.
		{"options ended by --", `find -- /srv/x -delete`, []string{"/srv/x"}, true},
		{"bundled options", `find -Ex /srv/x -delete`, []string{"/srv/x"}, true},
		{"an option and --", `find -E -- /srv/x -delete`, []string{"/srv/x"}, true},
		{"a place given by -f", `find -f /srv/x -- -delete`, []string{"/srv/x"}, true},
		{"a place given by -f in a bundle", `find -Lf /srv/x . -exec rm -rf {} +`, []string{"/srv/x", "."}, true},
		{"bundled options before an exec", `find -Ls /srv/x -exec rm -rf {} +`, []string{"/srv/x"}, true},
		{"GNU's debug and optimiser options", `find -D tree -O3 /srv/x -delete`, []string{"/srv/x"}, true},
		{"delete beside primaries that keep everything", `find /srv/x -true -print0 -delete`, []string{"/srv/x"}, true},
		{"exec rm -rf", `find /srv/x -name '*.orig' -exec rm -rf {} +`, []string{"/srv/x"}, true},
		{"exec rm -r one at a time", `find /srv/a /srv/b -type d -exec rm -r -- {} \;`, []string{"/srv/a", "/srv/b"}, true},
		{"exec rm by path", `find /srv/x -exec /bin/rm -fR {} +`, []string{"/srv/x"}, true},
		{"execdir rm", `find /srv/x -execdir rm -rf {} \;`, []string{"/srv/x"}, true},
		{"ok rm", `find /srv/x -ok rm -rf {} \;`, []string{"/srv/x"}, true},
		{"no place given", `find -name node_modules -exec rm -rf {} +`, nil, true},
		{"its own flags first", `find -L /srv/x -exec rm -rf {} +`, []string{"/srv/x"}, true},
		{"a place in a variable", `find "$D" -exec rm -rf {} +`, []string{""}, true},
		{"one exec of several", `find /srv/x -exec echo {} \; -exec rm -rf {} \;`, []string{"/srv/x"}, true},
		{"delete of everything", `find /srv/x -delete`, []string{"/srv/x"}, true},
		{"delete below a depth", `find /srv/x -mindepth 1 -depth -delete`, []string{"/srv/x"}, true},

		// A test only chooses among what find comes across, all the way down.
		{"delete behind a test", `find /srv/x -name '*.pyc' -delete`, []string{"/srv/x"}, true},
		{"delete of empty directories", `find /srv/x -type d -empty -delete`, []string{"/srv/x"}, true},
		{"rm that is not recursive", `find /srv/x -name '*.log' -exec rm -f {} +`, []string{"/srv/x"}, true},
		{"rm with no flags", `find /srv/x -type l -exec rm {} \;`, []string{"/srv/x"}, true},
		// Where an -exec ends differs between finds, and a -delete past
		// either end still deletes.
		{"delete after an exec ended by a longer word", `find /srv/x -exec true ';x' -delete`, []string{"/srv/x"}, true},
		{"delete after an exec that is an operand", `find /srv/x -path -exec -o -delete -o -name ';'`, []string{"/srv/x"}, true},
		{"exec rm after an exec that is an operand", `find /srv/x -name -exec -o -exec rm -rf {} +`, []string{"/srv/x"}, true},
		{"delete out of braces", `find /srv/x -{delete,print}`, []string{"/srv/x"}, true},
		{"GNU's debug option with its operand attached", `find -Dtree /srv/x -delete`, []string{"/srv/x"}, true},
		{"a place named -", `find - /srv/x -delete`, []string{"-", "/srv/x"}, true},
		{"rm of more than it finds", `find /srv/x -exec rm -rf {} /srv/y \;`, nil, false},
		{"rm below what it finds", `find /srv/x -exec rm -rf {}/cache \;`, nil, false},
		{"exec of something else", `find /srv/x -exec chmod -R 777 {} +`, nil, false},
		{"only a search", `find /srv/x -name '*.md'`, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, ok := Parse(tc.cmd).File()
			if !ok {
				t.Fatalf("Parse(%q) did not produce an AST", tc.cmd)
			}
			call, isCall := file.Stmts[0].Cmd.(*syntax.CallExpr)
			if !isCall {
				t.Fatalf("%q is not one call", tc.cmd)
			}
			removal, ok := FindRemoves(call.Args[1:])
			got := make([]string, len(removal.Roots))
			for i, r := range removal.Roots {
				got[i] = WordLit(r)
			}
			if ok != tc.ok || (ok && !slices.Equal(got, tc.roots) && (len(got) != 0 || len(tc.roots) != 0)) {
				t.Errorf("FindRemoves(%q) = %q, %v; want %q, %v", tc.cmd, got, ok, tc.roots, tc.ok)
			}
			if removal.Unlisted {
				t.Errorf("FindRemoves(%q) reports places the command does not list", tc.cmd)
			}
		})
	}

	// GNU find can take its places from a file, which the command does not show.
	t.Run("places read from a file", func(t *testing.T) {
		const cmd = `find -files0-from list -exec rm -rf {} +`
		file, _ := Parse(cmd).File()
		call, _ := file.Stmts[0].Cmd.(*syntax.CallExpr)
		if removal, ok := FindRemoves(call.Args[1:]); !ok || !removal.Unlisted {
			t.Errorf("FindRemoves(%q) = %+v, %v; want a removal with unlisted places", cmd, removal, ok)
		}
	})
}

// TestFindExecdirRunsElsewhere pins that the command of an -execdir is not
// placed against the directory the find runs in: find runs it in the
// directory of each thing it comes across.
func TestFindExecdirRunsElsewhere(t *testing.T) {
	for cmd, ownDir := range map[string]bool{
		`find /srv/x -execdir rm -rf sub ';'`: true,
		`find /srv/x -okdir rm -rf sub ';'`:   true,
		`find /srv/x -exec rm -rf sub ';'`:    false,
	} {
		file, _ := Parse(cmd).File()
		nested := NestedScripts(file)
		i := slices.IndexFunc(nested, func(n Nested) bool { return n.Script == "rm -rf sub" })
		if i < 0 {
			t.Fatalf("NestedScripts(%q) = %+v, want it to hold the rm", cmd, nested)
		}
		if nested[i].OwnDir != ownDir {
			t.Errorf("NestedScripts(%q): OwnDir = %v, want %v", cmd, nested[i].OwnDir, ownDir)
		}
	}
}

// TestReadNestedStaysCheap times the shapes that once took a multiple of the
// command's length squared. A hook that runs out of time lets its command
// through, so each has to come back well inside the hook's limit.
func TestReadNestedStaysCheap(t *testing.T) {
	big := strings.Repeat("a", maxValueLen-8)
	many := func(n int, format string) string {
		var sb strings.Builder
		for i := range n {
			sb.WriteString(strings.ReplaceAll(format, "#", strconv.Itoa(i)))
		}
		return sb.String()
	}
	cases := map[string]string{
		"a long chain":                     strings.Repeat("true && ", 20000) + "true",
		"many words of two values":         "Y=a; Y=b; f() { :; }; f " + strings.Repeat("$Y ", 20000),
		"many words of two values in eval": "Y=a; Y=b; eval echo " + strings.Repeat("$Y ", 20000),
		"every reading of a command and its words": "IFS=,; " + many(maxValues, "C=v#,; ") + many(maxValues, "Z=z#; ") +
			"Y=" + big + "; $C $Z " + strings.Repeat("$Y ", 31),
		"appending to many long values": "A=" + big + "; " + many(maxValues, "Y=y#; ") + `X="$A$Y"; ` +
			strings.Repeat("X+=$Y; ", 10000) + "echo done",
		"many execs in one find": "find . " + strings.Repeat("-exec ", 10000) + "';'",
	}
	for name, cmd := range cases {
		t.Run(name, func(t *testing.T) {
			file, ok := Parse(cmd).File()
			if !ok {
				t.Fatalf("Parse(%.60q) did not produce an AST", cmd)
			}
			start := time.Now()
			ReadNested(file)
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("ReadNested(%.60q) took %v", cmd, took)
			}
		})
	}
}

// TestReadNestedSaysWhatItLeftUnread covers the limits on reading: a command
// past one is reported incomplete, never answered on the part that was read.
func TestReadNestedSaysWhatItLeftUnread(t *testing.T) {
	const push = "git push --force origin main"
	items := func(n int) string {
		var sb strings.Builder
		for i := range n {
			sb.WriteString("tool" + strconv.Itoa(i) + " ")
		}
		return sb.String()
	}
	doubling := func(n int) string {
		var sb strings.Builder
		sb.WriteString("X0=a; ")
		for i := 1; i <= n; i++ {
			sb.WriteString("X" + strconv.Itoa(i) + `="$X` + strconv.Itoa(i-1) + ` $X` + strconv.Itoa(i-1) + `"; `)
		}
		return sb.String()
	}
	chain := func(n int) string {
		var sb strings.Builder
		for i := n; i > 0; i-- {
			sb.WriteString("f" + strconv.Itoa(i) + "() { f" + strconv.Itoa(i-1) + ` "$@"; }; `)
		}
		sb.WriteString(`f0() { "$@"; }; f` + strconv.Itoa(n) + " echo hi")
		return sb.String()
	}
	cases := []struct {
		name     string
		cmd      string
		complete bool
	}{
		{"a script nested as deep as is read", evalNested(push, maxEmbedDepth), true},
		{"a script nested deeper than is read", evalNested(push, maxEmbedDepth+1), false},
		{"values that double, never run", doubling(40) + "echo done", true},
		{"values that double, then run", doubling(40) + "$X40 push", false},
		{"as many values as are kept, then run", `for t in ` + items(maxValues-1) + `git; do $t push; done`, true},
		{"more values than are kept, then run", `for t in ` + items(maxValues) + `git; do $t push; done`, false},
		{"a command name changed as it is read", `G=GIT; ${G,,} push --force origin main`, false},
		{"a command name read through another name", `x=G; G=git; ${!x} push --force origin main`, false},
		{"a changed value that is not run", `f=a.txt; mv "$f" "${f%.txt}.md"`, true},
		{"a changed value inside a script", `f=a.txt; bash -c "wc -l ${f%.txt}.md"`, true},
		// A trimmed value is worked out when its pattern is plain text and the
		// shell's two glob characters.
		{
			"trimmed loop items handed to a command in a variable",
			`S=/srv/shot.sh; for p in "a:/today" "b:/history"; do $S ${p%%:*} ${p#*:}; done`, true,
		},
		{"a trim whose pattern is quoted", `S=/srv/x; for p in "a:b"; do $S ${p#"*"}; done`, false},
		{"a trim whose pattern is a zsh glob", `S=/srv/x; for p in "a:b"; do $S ${p#(#i)A}; done`, false},
		{"a trim whose pattern is a bracket", `S=/srv/x; for p in "a:b"; do $S ${p#[a]}; done`, false},
		// The shell trims each element of an array, not the joined text.
		{"a trim of every element", `a=(xgit xpush); ${a[@]#x} --force origin main`, false},
		{"a trim of every element, quoted", `a=(xgit xpush); "${a[@]#x}" --force origin main`, false},
		{"a trim of every element, joined", `a=(gitX pushX); ${a[*]%%X*} --force origin main`, false},
		{"a trim of a bare array in zsh", `a=(xgit xpush); ${a#x} --force origin main`, false},
		// A value kept as it is written is not the text the shell trims.
		{"a trim of a substitution", `p="$(echo rm)"; ${p#??????????} -rf /srv/x`, false},
		{"a trim of an unknown variable", `p=$Q; ${p#?} -rf /srv/x`, false},
		{"a trim of a glob loop item", `for p in /usr/bin/r?; do ${p##*/} -rf /srv/x; done`, false},
		{"a trim of a bracket loop item", `for p in /usr/bin/r[m]; do ${p##*/} -rf /srv/x; done`, false},
		{"a trim of a brace loop item", `for p in X{a,rm}; do ${p#X} -rf /srv/x; done`, false},
		// A value built on itself where it can run again, or out of the
		// order it is written in, is not worked out.
		{"a value built on itself in a function", `f() { CMD="$CMD -rf /srv/x"; }; CMD=rm; f; $CMD`, false},
		{"a value appended to in a function", `f() { C+=" push --force origin main"; }; C=git; f; $C`, false},
		{"an array added to in a function", `f() { A+=(-rf /srv/x); }; A=(rm); f; "${A[@]}"`, false},
		{"a value built on itself in a loop", `C=git; for a in push --force; do C="$C $a"; done; $C origin feat`, false},
		{"a value built on itself, never run", `for a in 1 2; do N="$N $a"; done; echo "$N"`, true},
		{"a name that reads another name", `declare -n ref=C; C="git push --force"; $ref origin main`, false},
		{"zsh's print into a variable", `print -v C 'git push --force'; $C origin main`, false},
		{"zsh's print with prompt escapes", `print -P '%{rm%} -rf /srv/x' | sh`, false},
		{
			"more values than are kept, in a script judged on its own",
			`for F in ` + items(maxValues) + `-r; do :; done; echo z | xargs rm $F /srv/x`, false,
		},
		// A word filled from two variables reads as many ways as they
		// combine: a loop over a list of names is ordinary.
		{
			"a list of names beside a second value, in a script judged on its own",
			`zsh -c 'for c in ` + items(20) + `; do p=$(whence -p $c); echo "$c ${p:-none}"; done'`, true,
		},
		{"a few functions that hand on to each other", chain(8), true},
		{"more functions handing on than are followed", chain(4000), false},
		{
			"more text handed on than is read",
			`try() { "$@"; }; try ` + strings.Repeat("x try ", 4000) + "echo hi", false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, ok := Parse(tc.cmd).File()
			if !ok {
				t.Fatalf("Parse(%.80q) did not produce an AST", tc.cmd)
			}
			if _, complete := ReadNested(file); complete != tc.complete {
				t.Errorf("ReadNested(%.80q) complete = %v, want %v", tc.cmd, complete, tc.complete)
			}
		})
	}

	// A script met again where there is depth left to read it is read there.
	t.Run("a script met again nearer the top", func(t *testing.T) {
		inner := `bash -c 'git push --force origin main'`
		cmd := evalNested(inner, maxEmbedDepth-1) + "; eval " + shellQuote(inner)
		if got := embedded(t, cmd); !slices.Contains(got, "git push --force origin main") {
			t.Errorf("EmbeddedScripts(%q) = %q, holds no script for the push", cmd, got)
		}
	})
	// A script met again where a variable it reads has a value is read there.
	t.Run("a script met again beside a value", func(t *testing.T) {
		cmd := `eval '$G push -f origin main'; bash -c 'G=git; eval "\$G push -f origin main"'`
		if got := embedded(t, cmd); !slices.Contains(got, "git push -f origin main") {
			t.Errorf("EmbeddedScripts(%q) = %q, holds no script for the push", cmd, got)
		}
	})
}

// TestManyFunctionsAreNotFollowed pins the cap on the functions a command's
// calls are read through. Checking that every use of one can be seen scans
// the whole command, so thousands of them would stall the hook; past the cap
// none is read through, and each body is judged as it is written.
func TestManyFunctionsAreNotFollowed(t *testing.T) {
	define := func(n int, body string) string {
		var sb strings.Builder
		for i := range n {
			sb.WriteString("f" + strconv.Itoa(i) + "() { " + body + "; }; ")
		}
		for i := range n {
			sb.WriteString("f" + strconv.Itoa(i) + " true; ")
		}
		return sb.String()
	}
	for _, n := range []int{maxFollowedFuncs, maxFollowedFuncs + 1} {
		followed := n <= maxFollowedFuncs

		src := define(n, `git "$@"`)
		file, _ := Parse(src).File()
		if got := len(FindWrapperFuncs(file, src, TakeCensus(file))) > 0; got != followed {
			t.Errorf("FindWrapperFuncs with %d functions found some = %v, want %v", n, got, followed)
		}

		src = define(n, `"$@"`)
		file, _ = Parse(src).File()
		if got := len(FindPureRelays(file, src, TakeCensus(file))) > 0; got != followed {
			t.Errorf("FindPureRelays with %d functions found some = %v, want %v", n, got, followed)
		}
	}
}

// evalNested wraps script in depth evals.
func evalNested(script string, depth int) string {
	for range depth {
		script = "eval " + shellQuote(script)
	}
	return script
}

// TestHandedScriptsPastTheCap pins that a command is still found however many
// words a helper drops before it: past maxRelayStarts each start is read
// through a window of words and no longer to the end.
func TestHandedScriptsPastTheCap(t *testing.T) {
	cmd := `try() { shift 300; "$@"; }; try ` + strings.Repeat("x ", 300) + `git push --force origin main`
	if got := embedded(t, cmd); !slices.Contains(got, "git push --force origin main") {
		t.Errorf("EmbeddedScripts of a command behind 300 dropped words holds no script for it")
	}
}
