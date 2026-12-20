package shellast

import (
	"maps"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// unreadWord is what a command word renders as when it holds an expansion.
const unreadWord = "\x00unread"

// UnreadCommand returns the command word of c when it holds an expansion and
// could therefore name any command, a builtin included: `$X /elsewhere`, or
// the `"$@"` of a function that runs its arguments. A word with a slash
// written in it is left out: whatever its expansions hold, the shell runs it
// as a program, which leaves the shell's own state alone.
func UnreadCommand(c *syntax.CallExpr) (*syntax.Word, bool) {
	var unread *syntax.Word
	name, _ := Invocation(c.Args, func(w *syntax.Word) string {
		if IsLiteral(w) {
			return WordLit(w)
		}
		unread = w
		return unreadWord
	})
	if name != unreadWord || strings.Contains(WordLit(unread), "/") {
		return nil, false
	}
	return unread, true
}

// relay says how a function, or a script given arguments, hands them to the
// command it runs.
type relay struct {
	// split means an argument can be read as more than one word: unquoted on
	// a command line, where the shell splits it (called with "git push origin
	// main", `r() { $1; }` runs git with three arguments), or as code, which
	// the shell parses (`r() { eval "$1"; }`).
	split bool
}

// codeScripts returns the scripts c hands a shell as text: the argument of a
// shell's -c, the words of an eval, the action of a trap.
func codeScripts(c *syntax.CallExpr) []Nested {
	var out []Nested
	if word, ok := ScriptWord(c); ok {
		out = append(out, Nested{Script: scriptText(word), Lossy: !IsLiteral(word)})
	}
	return append(out, deferredScripts(c)...)
}

// funcDecls returns the functions file defines, those defined in the scripts
// it runs as text included: `eval 'try() { "$@"; }'` defines try for the rest
// of the command. A nested shell's functions are not the command's own, but
// listing them only has more text judged (see relayFuncs).
func funcDecls(file *syntax.File, depth int) []*syntax.FuncDecl {
	if depth <= 0 {
		return nil
	}
	var decls []*syntax.FuncDecl
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			if x.Name != nil && x.Body != nil {
				decls = append(decls, x)
			}
		case *syntax.CallExpr:
			for _, s := range codeScripts(x) {
				if inner, ok := Parse(s.Script).File(); ok {
					decls = append(decls, funcDecls(inner, depth-1)...)
				}
			}
		}
		return true
	})
	return decls
}

// relayFuncs returns known and those of the functions decls that may run
// their arguments as a command (see callRelay).
//
// A function is listed on the shape of its body alone, so some that are listed
// run nothing of the kind (`$EDITOR "$@"`). That is the safe direction: the
// only use of the list is to have more text judged (see relayedScripts).
//
// A function that calls a relay is found on the pass after the one that finds
// the relay. settled is false when maxRelayPasses did not reach the end of
// such a chain, and the list may be short.
func relayFuncs(decls []*syntax.FuncDecl, known map[string]relay) (relays map[string]relay, settled bool) {
	if len(decls) == 0 {
		return known, true
	}
	relays = maps.Clone(known)
	if relays == nil {
		relays = map[string]relay{}
	}
	for range maxRelayPasses {
		grew := false
		for _, d := range decls {
			found, ok := relayBody(d.Body, relays, maxEmbedDepth)
			if !ok {
				continue
			}
			if old, listed := relays[d.Name.Value]; !listed || (found.split && !old.split) {
				relays[d.Name.Value] = found
				grew = true
			}
		}
		if !grew {
			return relays, true
		}
	}
	return relays, false
}

// maxRelayPasses caps the passes relayFuncs makes over a command's functions:
// each walks every body, so a chain as long as the command is quadratic.
const maxRelayPasses = 64

// holdsParam reports an expansion of a variable or an argument under node.
func holdsParam(node syntax.Node) bool {
	if node == nil {
		return false
	}
	found := false
	syntax.Walk(node, func(n syntax.Node) bool {
		if _, ok := n.(*syntax.ParamExp); ok {
			found = true
		}
		return !found
	})
	return found
}

// feedsRelay reports whether n feeds text that holds an expansion to a shell
// as its script: `sh <<< "$*"`, `echo "$@" | sh`. The shell parses it, so
// the arguments are split.
func feedsRelay(n syntax.Node) bool {
	switch x := n.(type) {
	case *syntax.Stmt:
		// The redirects are looked at first: every statement comes through
		// here, and a chain of them is searched whole for its shell.
		if len(x.Redirs) == 0 || !takesStdinScript(x.Cmd, nil, maxEmbedDepth) {
			return false
		}
		for _, r := range x.Redirs {
			if (r.Hdoc != nil && holdsParam(r.Hdoc)) || (r.Word != nil && holdsParam(r.Word)) {
				return true
			}
		}
	case *syntax.BinaryCmd:
		return (x.Op == syntax.Pipe || x.Op == syntax.PipeAll) && holdsParam(x.X) &&
			takesStdinScript(x.Y, nil, maxEmbedDepth)
	}
	return false
}

// relayBody reports whether body, a function's or a whole script's, may run
// the arguments it is handed as a command, given the relays known so far.
func relayBody(body syntax.Node, relays map[string]relay, depth int) (found relay, ok bool) {
	syntax.Walk(body, func(n syntax.Node) bool {
		if feedsRelay(n) {
			found.split, ok = true, true
		}
		c, isCall := n.(*syntax.CallExpr)
		if !isCall {
			return true
		}
		if r, is := callRelay(c, relays, depth); is {
			ok = true
			found.split = found.split || r.split
		}
		return true
	})
	return found, ok
}

// callRelay reports whether c may run, as a command, words that the function
// or script it sits in was handed:
//
//   - its command word cannot be read (see UnreadCommand): `"$@"`, `$1`;
//   - it passes an expansion to a known relay: `try "$@"`;
//   - it passes an expansion to eval, to a trap, or to a shell as its script:
//     `eval "$@"`, `sh -c "$1"`;
//   - it passes an expansion to a shell whose script runs its own arguments:
//     `bash -c '"$@"' _ "$@"`;
//   - it passes an expansion to a program that runs its operands (see
//     runners): `xargs "$@"`, `find . -exec "$@" \;`.
//
// Which expansion it is does not matter: a variable may hold an argument.
// (feedsRelay covers the arguments fed to a shell on its standard input.)
func callRelay(c *syntax.CallExpr, relays map[string]relay, depth int) (relay, bool) {
	if w, unread := UnreadCommand(c); unread {
		// The word may name a shell, which parses the script it is given:
		// `"$SHELL" -c "$1"`.
		return relay{split: !isQuoted(w) || hasScriptFlag(c)}, true
	}
	name, rest := Invocation(c.Args, WordLit)
	passes, unquoted := false, false
	for _, w := range rest {
		if !IsLiteral(w) {
			passes = true
			unquoted = unquoted || !isQuoted(w)
		}
	}
	if !passes {
		return relay{}, false
	}
	if callee, listed := relays[name]; listed {
		return relay{split: callee.split || unquoted}, true
	}
	base := CommandName(name)
	if base == "eval" || base == "trap" {
		return relay{split: true}, true
	}
	// A find runs only the words of an -exec; one without is a search.
	runsWords := base != "find" || slices.ContainsFunc(rest, func(w *syntax.Word) bool {
		_, runs := findRunners[WordLit(w)]
		return IsLiteral(w) && runs
	})
	if runners[base] && runsWords {
		// watch hands its operands to a shell, which parses them.
		return relay{split: unquoted || base == "watch"}, true
	}
	if word, isShell := ScriptWord(c); isShell {
		if inner, runs := scriptRelay(word, relays, depth); runs {
			return relay{split: inner.split || unquoted}, true
		}
	}
	return relay{}, false
}

// hasScriptFlag reports an argument of c that a shell would read as -c, alone
// or bundled with other short flags.
func hasScriptFlag(c *syntax.CallExpr) bool {
	for _, w := range c.Args[1:] {
		tok := WordLit(w)
		if IsLiteral(w) && len(tok) > 1 && (tok[0] == '-' || tok[0] == '+') &&
			!strings.HasPrefix(tok, "--") && strings.ContainsRune(tok[1:], 'c') {
			return true
		}
	}
	return false
}

// scriptRelay reports whether the script a shell is given as word may run the
// shell's own arguments as a command: `bash -c '"$@"' _ git push`. A script
// that cannot be read, or sits too deep to follow, is taken to.
func scriptRelay(word *syntax.Word, relays map[string]relay, depth int) (relay, bool) {
	if !IsLiteral(word) || depth <= 0 {
		return relay{split: true}, true
	}
	inner, ok := Parse(scriptText(word)).File()
	if !ok {
		return relay{split: true}, true
	}
	return relayBody(inner, relays, depth-1)
}

// isQuoted reports a word that is wholly inside double quotes, so that what
// it expands to is not split.
func isQuoted(w *syntax.Word) bool {
	for _, p := range w.Parts {
		if _, ok := p.(*syntax.DblQuoted); !ok {
			return false
		}
	}
	return len(w.Parts) > 0
}

// relayedScripts returns the commands c may hand on to be run, as scripts to
// judge: `try git push --force origin main` runs that push, which is one call
// of `try` to every rule that matches on the command name. Two kinds of call
// hand a command on: one of a relay function, and one of a shell whose -c
// script runs the arguments after it (see scriptRelay).
func relayedScripts(c *syntax.CallExpr, relays map[string]relay, vals values) []Nested {
	name, rest := Invocation(c.Args, WordLit)
	if r, ok := relays[name]; ok {
		// A relay handed to a relay runs what is left: `try try git push`.
		// Stepping over the name here spends neither cap on it.
		for {
			inner, innerRest := Invocation(rest, WordLit)
			next, listed := relays[inner]
			if !listed {
				break
			}
			r.split = r.split || next.split
			rest = innerRest
		}
		return handedScripts(rest, r.split, vals)
	}
	word, ok := ScriptWord(c)
	if !ok {
		return nil
	}
	r, ok := scriptRelay(word, relays, maxEmbedDepth)
	if !ok {
		return nil
	}
	for i, w := range rest {
		if w == word {
			return handedScripts(rest[i+1:], r.split, vals)
		}
	}
	return nil
}

// maxRelayStarts is how many of the leading words handedScripts reads to the
// end from. A command that starts later is read through a window of
// relayWindow words, which bounds the text one call can have judged: a
// guarded command shows what it is in its first few words.
const (
	maxRelayStarts = 16
	relayWindow    = 32
)

// handedScripts returns the scripts that words, handed to something that runs
// its arguments, may spell.
//
// The receiver can drop leading words first (`retry 3 git push`, `"${@:2}"`),
// so the command may start at any of them, and each start is a script. The
// words are returned as they are written, expansions and all, since the
// receiver gets them as arguments and no shell parses them again. When an
// argument can be split (see relay), each is returned a second time the way
// eval would join it, with the expansions dropped; that script is lossy. The
// joined words are returned once more with the values vals holds written in
// (see filledCode).
func handedScripts(words []*syntax.Word, split bool, vals values) []Nested {
	written := make([]string, len(words))
	joined := make([]string, len(words))
	for i, w := range words {
		written[i] = wordSource(w)
		joined[i] = scriptText(w)
	}
	var out []Nested
	for i := range words {
		end := len(words)
		if i >= maxRelayStarts {
			end = min(end, i+relayWindow)
		}
		asWritten := strings.Join(written[i:end], " ")
		out = append(out, Nested{Script: asWritten})
		if !split {
			continue
		}
		if asCode := strings.TrimSpace(strings.Join(joined[i:end], " ")); asCode != asWritten {
			out = append(out, Nested{Script: asCode, Lossy: !allLiteral(words[i:end])})
		}
	}
	if split && !allLiteral(words) {
		out = append(out, filledCode(words, vals)...)
	}
	return out
}

// filledCode returns words joined the way handedScripts joins them as code,
// with the values vals holds for their variables written in where that
// script drops the expansion: `F=-r; watch "rm $F /srv/x"` runs `rm -r
// /srv/x`. Readings that are not all there are a cut.
func filledCode(words []*syntax.Word, vals values) []Nested {
	var out []Nested
	room := maxHeldBytes
	for _, row := range vals.judgedEach(words) {
		if !row.filled {
			continue
		}
		for i := range min(len(words), maxRelayStarts) {
			script := strings.TrimSpace(strings.Join(row.texts[i:], " "))
			if room -= len(script); room < 0 {
				vals.spill()
				return out
			}
			out = append(out, Nested{Script: script, Lossy: row.lossy})
		}
	}
	return out
}

func allLiteral(words []*syntax.Word) bool {
	for _, w := range words {
		if !IsLiteral(w) {
			return false
		}
	}
	return true
}

// PureRelays are the bare `"$@"` calls of a command that are known to run
// only programs, so that nothing they run can move the shell or bind a
// variable in it.
//
// On its own such a call could run cd, eval or set: the word says nothing.
// What it runs is what its function is called with, and that can be read off
// the command when all of this is true:
//
//   - the function's body does nothing to its arguments before or between
//     relays: besides bare `"$@"` calls it runs only commands in relayInert
//     and declares only plain locals, and nothing in it assigns argv, a
//     numbered argument, or defines a function (see pureRelayBody);
//   - every use of the function can be seen, on the terms WrapperFuncs sets
//     for its functions: one top-level definition, every mention of the name
//     a call after it, every other command word in the command plain text,
//     nothing that runs code out of sight;
//   - each call hands it nothing, or a command in relayInert or one written
//     as a path, which the command does not also define as a function.
//
// One function that fails drops them all: its `"$@"` is then a command word
// that could call any of the others.
//
// Accepted gap, as everywhere a command name is trusted: a function or alias
// from the user's shell profile that takes one of the names in relayInert.
type PureRelays map[*syntax.CallExpr]bool

// relayInert are the commands that leave the shell they run in as it was:
// programs, which run as child processes, and the builtins that only test,
// print or return. Anything not listed is taken to be able to change the
// shell's directory, its variables or the function's own arguments, as cd,
// eval, read, set and shift can.
var relayInert = map[string]bool{
	// Builtins.
	"[": true, "test": true, "true": true, "false": true, ":": true, "echo": true,
	"return": true, "break": true, "continue": true, "exit": true,
	// Programs.
	"git": true, "gh": true, "curl": true, "wget": true, "ssh": true, "scp": true, "rsync": true,
	"docker": true, "kubectl": true, "make": true, "go": true, "node": true, "npm": true, "npx": true,
	"pnpm": true, "yarn": true, "bun": true, "bunx": true, "deno": true, "python": true, "python3": true,
	"pip": true, "pip3": true, "uv": true, "uvx": true, "cargo": true, "ruby": true, "perl": true,
	"jq": true, "yq": true, "rg": true, "grep": true, "sed": true, "awk": true, "cat": true, "head": true,
	"tail": true, "cut": true, "sort": true, "uniq": true, "wc": true, "tr": true, "tee": true, "ls": true,
	"find": true, "xargs": true, "sleep": true, "date": true, "mkdir": true, "touch": true, "cp": true,
	"mv": true, "rm": true, "ln": true, "chmod": true, "diff": true, "tar": true, "unzip": true,
	"nc": true, "lsof": true, "ps": true, "pgrep": true, "pkill": true, "open": true, "tmux": true,
	"aws": true, "supabase": true, "psql": true, "sqlite3": true, "terraform": true, "brew": true,
	"env": true, "timeout": true, "gtimeout": true, "nice": true, "nohup": true, "sudo": true,
	"caffeinate": true, "bash": true, "sh": true, "zsh": true,
}

// isInert reports a command word that names a command in relayInert or is
// written as a path, and that the command does not define as a function
// (decls counts its definitions).
func isInert(w *syntax.Word, decls map[string]int) bool {
	if !isPlainCommandWord(w) {
		return false
	}
	name := WordLit(w)
	return decls[name] == 0 && (relayInert[name] || strings.Contains(name, "/"))
}

// argNames are the names zsh gives a function's arguments as an array.
var argNames = map[string]bool{"argv": true, "ARGV": true}

// bindsNoArgument reports a variable name that binding cannot change a
// function's arguments through: an ordinary name, so not a number, and not
// one of argNames.
func bindsNoArgument(name string) bool {
	return validName(name) && !argNames[name]
}

// pureRelayBody returns the bare `"$@"` calls in decl's body when the body
// can do nothing to the function's arguments (see PureRelays). Whether the
// commands it runs are inert is left to the caller, which knows the command's
// functions; they are returned in others.
func pureRelayBody(decl *syntax.FuncDecl) (relays, others []*syntax.CallExpr, ok bool) {
	ok = true
	syntax.Walk(decl.Body, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl, *syntax.CoprocClause, *syntax.TestDecl:
			ok = false
		case *syntax.DeclClause:
			// Only plain locals: a flag could make one a nameref.
			ok = ok && x.Variant != nil && x.Variant.Value == "local"
			for _, a := range x.Args {
				ok = ok && a.Name != nil
			}
		case *syntax.Assign:
			ok = ok && (x.Name == nil || bindsNoArgument(x.Name.Value))
		case *syntax.WordIter:
			// zsh takes a number here and binds that argument: `for 1 in cd`.
			ok = ok && x.Name != nil && bindsNoArgument(x.Name.Value)
		case *syntax.ParamExp:
			// `${1:=cd}` assigns the argument it reads, and zsh's `${1::=cd}`
			// reads here as a slice. Only a bare $NAME is let through.
			if _, plain := PlainParamName(x); !plain {
				ok = false
			}
		case *syntax.CallExpr:
			switch {
			case len(x.Args) == 0:
			case len(x.Args) == 1 && len(x.Assigns) == 0 && isAllArgs(x.Args[0]):
				relays = append(relays, x)
			default:
				others = append(others, x)
			}
		}
		return ok
	})
	return relays, others, ok && len(relays) > 0
}

// FindPureRelays returns the pure relays of file, whose source is src.
func FindPureRelays(file *syntax.File, src string, c Census) PureRelays {
	if c.Opaque {
		return nil
	}
	found := PureRelays{}
	ends := map[string]syntax.Pos{}
	var others []*syntax.CallExpr
	// Only a statement of its own defines one: behind `&&` the definition may
	// not run, and the name would then mean whatever it meant before.
	for _, st := range file.Stmts {
		decl, ok := st.Cmd.(*syntax.FuncDecl)
		if !ok || st.Negated || st.Background || st.Coprocess || len(st.Redirs) > 0 || decl.Name == nil {
			continue
		}
		name := decl.Name.Value
		relays, rest, ok := pureRelayBody(decl)
		if !ok || !validName(name) || isShellCalled(name) {
			continue
		}
		ends[name] = decl.Body.End()
		others = append(others, rest...)
		for _, r := range relays {
			found[r] = true
		}
	}
	if len(found) == 0 || len(ends) > maxFollowedFuncs {
		return nil
	}
	// A relay left out above is not exempt here, so its "$@" makes the
	// command unseen and drops every relay.
	uses := countFuncUses(file, ends, func(c *syntax.CallExpr) bool { return found[c] })
	if uses.unseen {
		return nil
	}
	for _, c := range others {
		if !isInert(c.Args[0], uses.decls) {
			return nil
		}
	}
	for name := range ends {
		if !uses.allSeen(name, src) {
			return nil
		}
		for _, call := range uses.calls[name] {
			if len(call.Args) > 1 && !isInert(call.Args[1], uses.decls) {
				return nil
			}
		}
	}
	return found
}

// wordSource returns w as it is written in the command.
//
// A lone literal is its own source, and most words are one, so they skip the
// printer: it allocates a buffer per call, which dominated reading a command
// written out many times over (every -exec of a long find).
func wordSource(w *syntax.Word) string {
	if len(w.Parts) == 1 {
		if lit, ok := w.Parts[0].(*syntax.Lit); ok && !strings.Contains(lit.Value, "\t") {
			return lit.Value
		}
	}
	var sb strings.Builder
	if err := syntax.NewPrinter().Print(&sb, w); err != nil {
		return WordLit(w)
	}
	return sb.String()
}
