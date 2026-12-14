package dangerousrm

import (
	"math"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"agent-hooks/internal/shellast"
)

// The resolver turns a word into the strings the shell will expand it to, by
// substituting `$VAR` / `${VAR}` from bindings the same command makes. It is a
// small abstract interpreter over source positions rather than an evaluator:
// collect records, for each binding, the span of the command in which it is
// known to hold, and lookupParam picks the latest binding in force at the
// position being resolved.
//
// Everything is built to fail closed. A binding the shell may or may not have
// made -- on the right of && or ||, in an if/case branch, a loop body, a
// function, a zsh last pipeline stage -- leaves a poison behind it: past the
// point where it may or may not have happened, the variable is unknown. So does
// anything that rebinds a variable out of sight: read, unset, eval, source, a
// declare whose flags transform the value, an arithmetic assignment (`((x=1))`,
// let) and, once any nameref is declared, every assignment. A lookup that lands
// on a poison, or on no binding at all, fails, and the target reads as
// non-scratch.
//
// Not modelled, so not trusted either way: a variable command word that happens
// to be one of the rebinding builtins. It does not show up in the commands this
// guards against.

// binding is what the resolver knows about one variable in the span (pos, end):
// the values words expands to, resolved as of at. A nil words is a poison: the
// variable may hold anything there. all makes the binding cover every variable,
// for eval and source.
type binding struct {
	name  string
	all   bool
	words []*syntax.Word
	// split marks words that the shell word-splits, as a for loop's items are;
	// an assignment's value is not split.
	split bool
	// orPrior keeps the values in force before the binding possible too, for
	// a cd that may have failed.
	orPrior bool
	at, pos uint
	end     uint
}

// cwdVar is the binding name for the working directory: a cd binds it, and a
// directory change it cannot follow poisons it. It is no shell identifier, so
// no expansion can name it, while eval and source still poison it with the rest.
const cwdVar = "\x00cwd"

// lastingPoison makes a set of variables unknown from pos to the end of the
// command, whatever is bound after it: what a function may bind each time it
// is called, or what an assigning expansion (`${R:=v}`) binds wherever it sits.
type lastingPoison struct {
	rebinds
	pos uint
}

// span is a half-open range of source offsets.
type span struct{ from, to uint }

func (s span) contains(at uint) bool { return s.from <= at && at < s.to }

// unbounded is the end of a binding that holds for the rest of the command.
const unbounded = math.MaxUint

// maxValues caps how many strings one word may resolve to. Loops over loops
// multiply; past this the word is not worth reasoning about, and fails.
const maxValues = 256

// maxValueLen caps how long one of those strings may be. Values built from
// each other double in a few bytes of command (`V="$V$V"`), and nothing
// longer than this names a path.
const maxValueLen = 8 << 10

func off(p syntax.Pos) uint { return p.Offset() }

// collect records the bindings stmts make, each bounded by end: the point past
// which the shell that made it may no longer hold it.
func (s *scope) collect(stmts []*syntax.Stmt, end uint) {
	for _, st := range stmts {
		s.collectStmt(st, end)
	}
}

func (s *scope) collectStmt(st *syntax.Stmt, end uint) {
	if st == nil {
		return
	}
	if st.Background || st.Coprocess {
		// A child process: what it binds holds inside it and nowhere else.
		s.collectCmd(st.Cmd, off(st.End()))
		return
	}
	s.collectCmd(st.Cmd, end)
}

func (s *scope) collectCmd(cmd syntax.Command, end uint) {
	switch x := cmd.(type) {
	case *syntax.CallExpr:
		// A bare `NAME=value` binds in this shell; the same assignment in front
		// of a command word (`NAME=value cmd`) is that command's environment
		// only and is gone afterwards.
		if len(x.Args) == 0 {
			for _, a := range x.Assigns {
				s.bindAssign(a, end)
			}
			return
		}
		if move, target := shellast.DirChange(x); move == shellast.MovesTo {
			// A cd that fails leaves the shell where it was, so past it either
			// directory is possible; collectAndChain narrows that to the
			// target alone for the rest of a chain the cd heads.
			pos := off(x.Pos())
			s.binds = append(s.binds, binding{
				name: cwdVar, words: []*syntax.Word{target}, split: true, orPrior: true,
				at: pos, pos: pos, end: end,
			})
			return
		}
		s.poison(s.rebindsOf(x), off(x.Pos()), end)
	case *syntax.DeclClause:
		s.bindDecl(x, end)
	case *syntax.BinaryCmd:
		switch x.Op {
		case syntax.AndStmt:
			s.collectAndChain(x, end)
		case syntax.OrStmt:
			s.collectStmt(x.X, end)
			s.branch([]*syntax.Stmt{x.Y}, end)
		default:
			// A pipeline. Every stage but the last is a subshell under every
			// shell; the last runs in this shell under zsh and in a subshell
			// under bash, so it is treated as a branch.
			s.collectStmt(x.X, off(x.X.End()))
			s.branch([]*syntax.Stmt{x.Y}, end)
		}
	case *syntax.Subshell:
		s.collect(x.Stmts, off(x.End()))
	case *syntax.Block:
		s.collect(x.Stmts, end)
	case *syntax.IfClause:
		s.collectIf(x, end, true)
	case *syntax.WhileClause:
		// What the body binds on one pass is what the next pass starts with.
		s.poison(assignedIn(x), off(x.Pos()), end)
		s.branch(x.Cond, end)
		s.branch(x.Do, end)
	case *syntax.ForClause:
		s.collectFor(x, end)
	case *syntax.CaseClause:
		for _, item := range x.Items {
			s.branch(item.Stmts, end)
		}
	case *syntax.FuncDecl:
		// The body runs whenever the function is called, so nothing inside it
		// can know the caller's bindings, and every variable it binds is
		// unknown from the definition on, whatever is bound after it.
		s.funcs = append(s.funcs, span{off(x.Body.Pos()), off(x.Body.End())})
		s.lasting = append(s.lasting, lastingPoison{assignedIn(x.Body), off(x.Pos())})
	case *syntax.TimeClause:
		s.collectStmt(x.Stmt, end)
	}
}

// collectAndChain records `a && b && c`, which the parser nests to the left.
// The first command always runs; each later one runs only if everything before
// it succeeded, so what it binds holds for the rest of the chain and is unknown
// past the chain's end.
func (s *scope) collectAndChain(x *syntax.BinaryCmd, end uint) {
	parts := andParts(x)
	chainEnd := off(x.End())
	if s.assume == assumeChainsRun {
		chainEnd = end
	}
	s.collectStmt(parts[0], end)
	for _, st := range parts[1:] {
		s.collectStmt(st, chainEnd)
		if s.assume != assumeChainsRun {
			s.poison(assignedIn(st), chainEnd, end)
		}
	}
	// Everything after a cd in the chain runs only if the cd succeeded.
	for _, st := range parts[:len(parts)-1] {
		c, ok := st.Cmd.(*syntax.CallExpr)
		if !ok || !plainStmt(st) {
			continue
		}
		if move, target := shellast.DirChange(c); move == shellast.MovesTo {
			at := off(c.Pos())
			s.binds = append(s.binds, binding{
				name: cwdVar, words: []*syntax.Word{target}, split: true,
				at: at, pos: off(st.End()), end: chainEnd,
			})
		}
	}
}

func andParts(x *syntax.BinaryCmd) []*syntax.Stmt {
	left := []*syntax.Stmt{x.X}
	if inner, ok := x.X.Cmd.(*syntax.BinaryCmd); ok && inner.Op == syntax.AndStmt && plainStmt(x.X) {
		left = andParts(inner)
	}
	return append(left, x.Y)
}

// plainStmt reports a statement that only groups its command: flattening an
// && chain through a negated or backgrounded statement would change what the
// chain means.
func plainStmt(st *syntax.Stmt) bool {
	return !st.Negated && !st.Background && !st.Coprocess && len(st.Redirs) == 0
}

// collectIf records an if/elif/else chain. The first condition always runs;
// every branch after it may not.
func (s *scope) collectIf(x *syntax.IfClause, end uint, first bool) {
	if first {
		s.collect(x.Cond, end)
	} else {
		s.branch(x.Cond, end)
	}
	s.branch(x.Then, end)
	if x.Else != nil {
		s.collectIf(x.Else, end, false)
	}
}

// collectFor records a for loop. Over a literal item list (`for d in a b`) the
// loop variable is bound to every item for the body; any other form leaves it
// unknown.
func (s *scope) collectFor(x *syntax.ForClause, end uint) {
	s.poison(assignedIn(x), off(x.Pos()), end)
	if it, ok := x.Loop.(*syntax.WordIter); ok && !x.Select && it.InPos.IsValid() {
		s.binds = append(s.binds, binding{
			name:  it.Name.Value,
			words: it.Items,
			split: true,
			at:    off(x.Pos()),
			pos:   off(x.DoPos),
			end:   off(x.End()),
		})
	}
	s.branch(x.Do, end)
}

// branch records a list that may or may not run. What it binds holds within
// it; past its end, every variable it could have bound is unknown.
func (s *scope) branch(list []*syntax.Stmt, end uint) {
	if len(list) == 0 {
		return
	}
	to := off(list[len(list)-1].End())
	s.collect(list, to)
	for _, st := range list {
		s.poison(assignedIn(st), to, end)
	}
}

func (s *scope) bindAssign(a *syntax.Assign, end uint) {
	if a.Name == nil {
		return
	}
	pos := off(a.Pos())
	// Append (`+=`), indexed, array and empty assignments are not simple
	// bindings: the variable changes, to something not modelled here.
	if a.Append || a.Index != nil || a.Array != nil || a.Value == nil {
		s.binds = append(s.binds, binding{name: a.Name.Value, pos: pos, end: end})
		return
	}
	s.binds = append(s.binds, binding{
		name:  a.Name.Value,
		words: []*syntax.Word{a.Value},
		at:    pos,
		pos:   pos,
		end:   end,
	})
}

// valueKeepingDeclFlags are the declare/export/local flags that leave a
// variable's value as written. Any other (-n nameref, -i integer, -l/-u case
// folding, -a/-A arrays) makes the value something else.
const valueKeepingDeclFlags = "xrg"

// bindDecl records export / declare / typeset / readonly / local. A naked name
// (`export R`) keeps its value.
func (s *scope) bindDecl(x *syntax.DeclClause, end uint) {
	transforms := false
	for _, a := range x.Args {
		if a.Naked && a.Name == nil && a.Value != nil {
			flag := shellast.WordLit(a.Value)
			if !shellast.IsLiteral(a.Value) || strings.Trim(strings.TrimLeft(flag, "-+"), valueKeepingDeclFlags) != "" {
				transforms = true
			}
		}
	}
	for _, a := range x.Args {
		switch {
		case a.Naked:
		case transforms && a.Name != nil:
			s.binds = append(s.binds, binding{name: a.Name.Value, pos: off(a.Pos()), end: end})
		default:
			s.bindAssign(a, end)
		}
	}
}

// rebinds is a set of variables something may have changed. all stands for
// every variable.
type rebinds struct {
	names map[string]bool
	all   bool
}

func (r *rebinds) add(name string) {
	if r.names == nil {
		r.names = map[string]bool{}
	}
	r.names[name] = true
}

func (r *rebinds) merge(o rebinds) {
	r.all = r.all || o.all
	for n := range o.names {
		r.add(n)
	}
}

// poison records that every variable in r is unknown in the span (pos, end).
func (s *scope) poison(r rebinds, pos, end uint) {
	if r.all {
		s.binds = append(s.binds, binding{all: true, pos: pos, end: end})
	}
	for n := range r.names {
		s.binds = append(s.binds, binding{name: n, pos: pos, end: end})
	}
}

// assignedIn returns every variable n may bind, wherever in it and whether or
// not that shell outlives it. Over-reporting only adds poison.
func assignedIn(n syntax.Node) rebinds {
	var r rebinds
	syntax.Walk(n, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Assign:
			if x.Name != nil {
				r.add(x.Name.Value)
			}
		case *syntax.WordIter:
			r.add(x.Name.Value)
		case *syntax.CallExpr:
			r.merge(callRebinds(x))
		}
		return true
	})
	return r
}

// operandRebinders are the builtins that bind the variables named among their
// operands. Flag values are swept up with the names, which only adds poison.
// The declaration builtins are here for when they are reached through a
// wrapper (`builtin export R=x`), which parses as a plain call rather than a
// DeclClause.
var operandRebinders = map[string]bool{
	"read": true, "mapfile": true, "readarray": true, "getopts": true, "unset": true,
	"export": true, "declare": true, "typeset": true, "readonly": true, "local": true,
	"vared": true,
}

// flagRebinders bind the operands of a call only when given a flag: bash's
// `printf -v`, zsh's `print -v` and `strftime -s`.
var flagRebinders = map[string]string{"printf": "-v", "print": "-v", "strftime": "-s"}

// callRebinds returns the variables a call to a builtin may bind out of sight.
func callRebinds(c *syntax.CallExpr) rebinds {
	var r rebinds
	if move, _ := shellast.DirChange(c); move != shellast.Stays {
		r.add(cwdVar)
	}
	name, rest := shellast.Invocation(c.Args, shellast.WordLit)
	cmd := shellast.CommandName(name)
	flag, flagged := flagRebinders[cmd]
	switch {
	case cmd == "eval" || cmd == "source" || cmd == "." || cmd == "zparseopts":
		r.all = true
	case operandRebinders[cmd] || (flagged && hasFlag(rest, flag)):
		for _, w := range rest {
			tok, _, _ := strings.Cut(shellast.WordLit(w), "=")
			if tok != "" && !strings.HasPrefix(tok, "-") {
				r.add(tok)
			}
		}
	}
	return r
}

// rebindsOf is callRebinds as s.assume sees it: under assumeSourcedLater a
// script a call loads binds every variable the command reads, but leaves the
// directory alone.
func (s *scope) rebindsOf(c *syntax.CallExpr) rebinds {
	if s.assume == assumeSourcedLater && loadsScript(c) {
		return s.sourceRebinds
	}
	return callRebinds(c)
}

// loadsScript reports a call to source or `.`, directly or behind a wrapper.
func loadsScript(c *syntax.CallExpr) bool {
	name, _ := shellast.Invocation(c.Args, shellast.WordLit)
	cmd := shellast.CommandName(name)
	return cmd == "source" || cmd == "."
}

// loadsScriptInLoop reports a source or `.` inside a loop, which runs again
// before the next pass's rm: no reordering puts the rm ahead of it.
func loadsScriptInLoop(file *syntax.File) bool {
	var loops, loads []span
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.ForClause, *syntax.WhileClause:
			loops = append(loops, span{off(x.Pos()), off(x.End())})
		case *syntax.CallExpr:
			if loadsScript(x) {
				loads = append(loads, span{off(x.Pos()), off(x.End())})
			}
		}
		return true
	})
	return slices.ContainsFunc(loads, func(l span) bool {
		return slices.ContainsFunc(loops, func(loop span) bool { return loop.contains(l.from) })
	})
}

// readNames returns every variable file expands anywhere: what a script it
// loads may bind to steer the rm.
func readNames(file *syntax.File) rebinds {
	var r rebinds
	syntax.Walk(file, func(n syntax.Node) bool {
		if pe, ok := n.(*syntax.ParamExp); ok && pe.Param != nil {
			r.add(pe.Param.Value)
		}
		return true
	})
	return r
}

// mayRunBuiltin reports a call whose command word holds an expansion and
// could name a builtin: `X=cd; $X /elsewhere`, or eval, or export. Such a
// call can rebind anything and change directory. A word that comes to a path
// cannot: the shell runs `$BIN/tool`, or `$b` with b=.build/tool, as a
// program, which leaves the shell's own state alone. Neither can the `"$@"`
// of a function that is only ever handed programs (see shellast.PureRelays).
func (s *scope) mayRunBuiltin(c *syntax.CallExpr) bool {
	unread, ok := shellast.UnreadCommand(c)
	if !ok || s.relays[c] {
		return false
	}
	vals, ok := s.resolveWord(unread, off(c.Pos()), true)
	return !ok || slices.ContainsFunc(vals, func(v string) bool { return !strings.Contains(v, "/") })
}

// unreadCommands returns a lasting poison for everything in file that may run
// code in the shell that the resolver cannot read: a call that may run a
// builtin it cannot name (see mayRunBuiltin), and a `*(...)` glob. The parser
// reads that as a bash pattern list, but zsh reads the parentheses as glob
// qualifiers, and two of those run code: `*(e:'cd /elsewhere':)`, `*(+fn)`.
func (s *scope) unreadCommands(file *syntax.File) []lastingPoison {
	var out []lastingPoison
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CallExpr:
			if s.mayRunBuiltin(x) {
				out = append(out, lastingPoison{rebinds{all: true}, off(x.Pos())})
			}
		case *syntax.ExtGlob:
			out = append(out, lastingPoison{rebinds{all: true}, off(x.Pos())})
		}
		return true
	})
	return out
}

// assigningExpansions returns a lasting poison for every `${NAME=v}` and
// `${NAME:=v}` in file, which bind NAME as a side effect of expanding.
func assigningExpansions(file *syntax.File) []lastingPoison {
	var out []lastingPoison
	syntax.Walk(file, func(n syntax.Node) bool {
		pe, ok := n.(*syntax.ParamExp)
		if ok && pe.Param != nil && pe.Exp != nil &&
			(pe.Exp.Op == syntax.AssignUnset || pe.Exp.Op == syntax.AssignUnsetOrNull) {
			var r rebinds
			r.add(pe.Param.Value)
			out = append(out, lastingPoison{r, off(pe.Pos())})
		}
		return true
	})
	return out
}

func hasFlag(words []*syntax.Word, flag string) bool {
	for _, w := range words {
		if strings.HasPrefix(shellast.WordLit(w), flag) {
			return true
		}
	}
	return false
}

// resolveWord renders w to every string it can expand to at position at,
// substituting variables from the bindings in force there. It reports false
// when any part cannot be reduced to literals (command substitution,
// arithmetic, an unknown or poisoned variable, a modifier), when an unquoted
// expansion would word-split, or when the values outgrow maxValues.
//
// split says whether w sits where the shell word-splits it: a command argument
// or a loop item, but not an assignment's value. Splitting is modelled only for
// the default IFS; a command that may change IFS splits on who knows what.
//
// Brace and glob characters are passed through as literal text; callers that
// care reject them.
//
// A leading unquoted, unescaped `~` alone or before `/` expands to HOME as of
// at (see homeAt); its result is not split. Any other tilde stays literal.
func (s *scope) resolveWord(w *syntax.Word, at uint, split bool) ([]string, bool) {
	if w == nil {
		return nil, false
	}
	if len(w.Parts) > 0 {
		// bash leaves `~"/x"` and `~$X` unexpanded, so a bare `~` counts only
		// as the whole word.
		lit, ok := w.Parts[0].(*syntax.Lit)
		if ok && ((lit.Value == "~" && len(w.Parts) == 1) || strings.HasPrefix(lit.Value, "~/")) {
			home, ok := s.homeAt(at)
			if !ok {
				return nil, false
			}
			parts := append([]syntax.WordPart{&syntax.Lit{Value: lit.Value[1:]}}, w.Parts[1:]...)
			rest, ok := s.resolveParts(parts, at, split)
			if !ok {
				return nil, false
			}
			for i, r := range rest {
				rest[i] = home + r
			}
			return rest, true
		}
	}
	return s.resolveParts(w.Parts, at, split)
}

// homeUntouched reports whether the command text provably leaves HOME as the hook found it,
// apart from the bindings the resolver models, so an unbound HOME may fall
// back to the hook's own home directory. The resolver's poison list was built
// for variables the command sets itself, where a missed rebind only leaves a
// value unknown; for HOME it would trade a prompt for the wrong directory. So
// it gives up on any mention of HOME other than a plain `$HOME` or `${HOME}`
// read (a quoted declare, a trap action, `print -vHOME`, zstyle, `{HOME}>`),
// and on anything that could name it without spelling it: a variable command
// word, a binding builtin or declaration with a non-literal argument, a trap,
// or an indirect assigning expansion.
func homeUntouched(file *syntax.File, text string) bool {
	for i := strings.Index(text, "HOME"); i >= 0; {
		after := i + len("HOME")
		plain := strings.HasSuffix(text[:i], "$") && (after == len(text) || !isNameChar(text[after]))
		braced := strings.HasSuffix(text[:i], "${") && after < len(text) && text[after] == '}'
		if !plain && !braced {
			return false
		}
		next := strings.Index(text[after:], "HOME")
		if next < 0 {
			break
		}
		i = after + next
	}
	untouched := true
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CallExpr:
			if len(x.Args) > 0 && !shellast.IsLiteral(x.Args[0]) {
				untouched = false
			}
			name, rest := shellast.Invocation(x.Args, shellast.WordLit)
			cmd := shellast.CommandName(name)
			_, flagged := flagRebinders[cmd]
			if cmd == "trap" {
				untouched = false
			}
			if operandRebinders[cmd] || flagged || zshNameWriters[cmd] {
				for _, w := range rest {
					if !shellast.IsLiteral(w) {
						untouched = false
					}
				}
			}
		case *syntax.DeclClause:
			for _, a := range x.Args {
				if a.Name == nil && a.Value != nil && !shellast.IsLiteral(a.Value) {
					untouched = false
				}
			}
		case *syntax.ParamExp:
			if x.Exp != nil && (x.Excl || x.Flags != nil || x.NestedParam != nil) {
				untouched = false
			}
		}
		return untouched
	})
	return untouched
}

// zshNameWriters are zsh builtins that write a variable named by an operand,
// beyond operandRebinders and flagRebinders.
var zshNameWriters = map[string]bool{
	"zstyle": true, "zformat": true, "sysread": true, "zparseopts": true, "zstat": true, "getln": true,
}

func isNameChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// homeAt returns HOME's one value at at: its binding when the command makes
// one, and the hook's own home directory when it makes none. A poison, or a
// binding to anything but one value, fails.
func (s *scope) homeAt(at uint) (string, bool) {
	b := s.bindingAt("HOME", at)
	if b == nil {
		return s.home, s.home != ""
	}
	if b.words == nil {
		return "", false
	}
	vals, ok := s.values(b)
	if !ok || len(vals) != 1 {
		return "", false
	}
	return vals[0], true
}

func (s *scope) resolveParts(parts []syntax.WordPart, at uint, split bool) ([]string, bool) {
	out := []string{""}
	for i, p := range parts {
		// zsh reads `$R[1,4]` and `$R:h` as a slice and the parent of R's
		// value, where this parser sees the value followed by text.
		if shellast.ZshSuffix(parts, i) {
			return nil, false
		}
		var vals []string
		switch x := p.(type) {
		case *syntax.Lit:
			vals = []string{shellast.LitText(x)}
		case *syntax.SglQuoted:
			if x.Dollar {
				// $'...' is decoded by the shell: `$'\x2e\x2e'` is `..`.
				return nil, false
			}
			vals = []string{x.Value}
		case *syntax.DblQuoted:
			v, ok := s.resolveParts(x.Parts, at, false)
			if !ok {
				return nil, false
			}
			vals = v
		case *syntax.ParamExp:
			v, ok := s.lookupParam(x, at)
			if !ok {
				return nil, false
			}
			for _, val := range v {
				quotedTemp := s.assume == assumeTempQuoted && val == freshTempDir
				if split && !quotedTemp &&
					(s.ifsChanged || strings.ContainsAny(val, " \t\n") || strings.Contains(val, freshTempDir)) {
					return nil, false
				}
			}
			vals = v
		case *syntax.CmdSubst:
			if split || s.shadows.has("mktemp") || !isMktempDir(x) {
				return nil, false
			}
			vals = []string{freshTempDir}
		default:
			// ArithmExp, ProcSubst, ExtGlob: not statically known.
			return nil, false
		}
		if len(out)*len(vals) > maxValues {
			return nil, false
		}
		next := make([]string, 0, len(out)*len(vals))
		for _, prefix := range out {
			for _, v := range vals {
				if len(prefix)+len(v) > maxValueLen {
					return nil, false
				}
				next = append(next, prefix+v)
			}
		}
		out = next
	}
	return out, true
}

// freshTempDir stands in for the output of a bare `$(mktemp -d)`: a directory
// that did not exist before the command made it, wherever $TMPDIR puts it. Its
// real path is unknown, so the value matches no path check; only a target that
// is exactly this value is exempt (see allDisposable). A suffix is not, since a
// failed mktemp prints nothing and `"$d/x"` becomes `/x`. Where the shell would
// word-split it, a $TMPDIR with spaces or glob characters would name other
// paths, so there it does not resolve at all.
const freshTempDir = "\x00mktemp -d"

// isMktempDir reports a substitution that is exactly `mktemp -d`. Any other
// flag or operand (a template, -p, -u) or a redirect is refused rather than
// modelled.
func isMktempDir(cs *syntax.CmdSubst) bool {
	if len(cs.Stmts) != 1 || !plainStmt(cs.Stmts[0]) {
		return false
	}
	c, ok := cs.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(c.Assigns) != 0 || len(c.Args) != 2 {
		return false
	}
	for i, want := range []string{"mktemp", "-d"} {
		if !shellast.IsLiteral(c.Args[i]) || shellast.WordLit(c.Args[i]) != want {
			return false
		}
	}
	return true
}

// resolveOne renders w when it expands to exactly one string, and to "" when
// it does not. It is the render Invocation needs for a command word.
func (s *scope) resolveOne(w *syntax.Word, at uint) string {
	vals, ok := s.resolveWord(w, at, true)
	if !ok || len(vals) != 1 {
		return ""
	}
	return vals[0]
}

// lookupParam resolves a plain `$NAME` / `${NAME}` against the latest binding
// in force at at. Any modifier (default, length, slice, replacement, index)
// makes the expansion non-trivial and is refused, as is every lookup made
// inside a function body.
//
// The one modifier read through is error-if-unset, `${NAME:?}` and `${NAME?}`
// with or without a message: it expands to NAME's value or stops the command
// before the rm runs, so wherever the rm runs the binding's value is what it
// got.
func (s *scope) lookupParam(pe *syntax.ParamExp, at uint) ([]string, bool) {
	if pe.Excl || pe.Length || pe.Width {
		return nil, false
	}
	if pe.Index != nil || pe.Slice != nil || pe.Repl != nil || pe.Names != 0 {
		return nil, false
	}
	if pe.Exp != nil && pe.Exp.Op != syntax.ErrorUnset && pe.Exp.Op != syntax.ErrorUnsetOrNull {
		return nil, false
	}
	if pe.Param == nil {
		return nil, false
	}
	if pe.Param.Value == "HOME" {
		home, ok := s.homeAt(at)
		return []string{home}, ok
	}
	b := s.bindingAt(pe.Param.Value, at)
	if b == nil || b.words == nil {
		return nil, false
	}
	return s.values(b)
}

// bindingAt returns the latest binding of name in force at at, or nil when
// there is none. A poison is returned as a binding with nil words.
func (s *scope) bindingAt(name string, at uint) *binding {
	poisoned := &binding{name: name}
	for _, f := range s.funcs {
		if f.contains(at) {
			return poisoned
		}
	}
	for _, l := range s.lasting {
		if l.pos < at && (l.all || l.names[name]) {
			return poisoned
		}
	}
	var best *binding
	for i := range s.binds {
		c := &s.binds[i]
		if c.pos >= at || at >= c.end || (!c.all && c.name != name) {
			continue
		}
		// On a tie the poison wins.
		if best == nil || c.pos > best.pos || (c.pos == best.pos && c.words == nil) {
			best = c
		}
	}
	return best
}

// resolved is a binding's values, worked out once.
type resolved struct {
	vals []string
	ok   bool
}

// values resolves every word of a non-poison binding as of its own position.
// The result is memoised: a chain of variables each built from the one before
// twice over would otherwise cost a lookup per path through the chain, which
// doubles with every link.
func (s *scope) values(b *binding) ([]string, bool) {
	if r, done := s.memo[b]; done {
		return r.vals, r.ok
	}
	var vals []string
	ok := true
	for _, w := range b.words {
		v, wordOK := s.resolveWord(w, b.at, b.split)
		if !wordOK || len(vals)+len(v) > maxValues {
			vals, ok = nil, false
			break
		}
		vals = append(vals, v...)
	}
	if s.memo == nil {
		s.memo = map[*binding]resolved{}
	}
	s.memo[b] = resolved{vals, ok}
	return vals, ok
}

// workDirs is every directory the shell may be in at some point, cleaned.
// climbed marks that getting to one of them took a `..` -- in the payload's
// cwd or a cd target -- which a symlink can send somewhere the cleaned text
// does not say (see underTmpFrom).
type workDirs struct {
	dirs    []string
	climbed bool
}

// dirsAt returns every directory the shell may be in at at: the payload's cwd
// until a cd binds another, and past a cd that may have failed, both. A
// relative cd target counts only when it starts with `.` or `..`, which CDPATH
// never redirects; one with a brace or glob may name several directories, and
// cd refuses those. ok is false when the directory is unknown, and so it is
// past any cd when the command may have redefined cd.
func (s *scope) dirsAt(at uint) (workDirs, bool) {
	if s.repeats {
		return workDirs{}, false
	}
	b := s.bindingAt(cwdVar, at)
	if b == nil {
		if !filepath.IsAbs(s.cwd) {
			return workDirs{}, false
		}
		return workDirs{dirs: []string{filepath.Clean(s.cwd)}, climbed: hasDotDot(s.cwd)}, true
	}
	if b.words == nil || s.shadows.hasBefore(at, dirChangers...) {
		return workDirs{}, false
	}
	targets, ok := s.values(b)
	if !ok {
		return workDirs{}, false
	}
	var out workDirs
	add := func(wd workDirs) {
		out.dirs = append(out.dirs, wd.dirs...)
		out.climbed = out.climbed || wd.climbed
	}
	if b.orPrior {
		prior, ok := s.dirsAt(b.at)
		if !ok {
			return workDirs{}, false
		}
		add(prior)
	}
	for _, t := range targets {
		switch first, _, _ := strings.Cut(t, "/"); {
		case strings.ContainsAny(t, "{*?["):
			return workDirs{}, false
		case filepath.IsAbs(t):
			add(workDirs{dirs: []string{filepath.Clean(t)}, climbed: hasDotDot(t)})
		case first == "." || first == "..":
			base, ok := s.dirsAt(b.at)
			if !ok {
				return workDirs{}, false
			}
			moved := workDirs{climbed: base.climbed || hasDotDot(t)}
			for _, d := range base.dirs {
				moved.dirs = append(moved.dirs, filepath.Join(d, t))
			}
			add(moved)
		default:
			return workDirs{}, false
		}
	}
	if len(out.dirs) > maxValues {
		return workDirs{}, false
	}
	return out, true
}

// runsRepeat reports a call to zsh's repeat anywhere in file, directly or
// behind a wrapper. zsh repeats the whole && list after it, or a `{ }` block
// the bash-mode parser reads as plain words, so a cd in it, or one redefined
// later in it, runs again on the next pass: the resolver cannot say where
// the shell is past one.
func runsRepeat(file *syntax.File) bool {
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		c, ok := n.(*syntax.CallExpr)
		if !ok || found {
			return !found
		}
		name, rest := shellast.Invocation(c.Args, shellast.WordLit)
		lead := c.Args
		if name != "" {
			lead = c.Args[:len(c.Args)-len(rest)]
		}
		found = slices.ContainsFunc(lead, func(w *syntax.Word) bool {
			return shellast.CommandName(shellast.WordLit(w)) == "repeat"
		})
		return !found
	})
	return found
}

// dirChangers are the builtins the cd binding models; redefining any of them
// leaves the directory unknown past a cd.
var dirChangers = []string{"cd", "chdir", "pushd", "popd"}

// shadows is the set of command names the command may have redefined, so that
// a call by that name may not run the command it names, with where the first
// redefinition of each sits.
type shadows struct {
	// names maps a redefined name to the offset of its first redefinition,
	// and allFrom is the offset of the first that may redefine every name
	// (unbounded when none does).
	names   map[string]uint
	allFrom uint
	// reruns are the spans of the loops in the command: what sits later in a
	// loop also runs before what sits earlier in it, on the next pass.
	reruns []span
}

// has reports whether the command may redefine any of names anywhere.
func (sh shadows) has(names ...string) bool {
	return sh.before(unbounded, names...)
}

// hasBefore reports whether any of names may have been redefined by the time
// the shell reaches at: by a redefinition earlier in the command, or later in
// a loop that at sits in. One that only runs after at cannot change what a
// call before at ran.
func (sh shadows) hasBefore(at uint, names ...string) bool {
	for _, loop := range sh.reruns {
		if loop.contains(at) {
			at = max(at, loop.to)
		}
	}
	return sh.before(at, names...)
}

func (sh shadows) before(at uint, names ...string) bool {
	if sh.allFrom < at {
		return true
	}
	for _, n := range names {
		if pos, ok := sh.names[n]; ok && pos < at {
			return true
		}
	}
	return false
}

// redefinesAll records that everything may be redefined from pos on.
func (sh *shadows) redefinesAll(pos uint) {
	sh.allFrom = min(sh.allFrom, pos)
}

// redefines records that name may be redefined from pos on.
func (sh *shadows) redefines(name string, pos uint) {
	if first, ok := sh.names[name]; !ok || pos < first {
		sh.names[name] = pos
	}
}

// shadowingVars change which command a name runs: the search path, and zsh's
// tables of functions, aliases and hashed commands.
var shadowingVars = []string{"PATH", "path", "functions", "aliases", "commands"}

// shadowingCmds can redefine any command name. zsh's disable and unhash
// switch off a builtin, so that cd runs whatever /usr/bin/cd is (macOS ships
// one, which changes nothing and succeeds).
var shadowingCmds = map[string]bool{
	"alias": true, "hash": true, "enable": true, "disable": true, "unhash": true, "autoload": true,
	"functions": true,
}

// namerefDecls are the declaration builtins whose -n flag makes a name write
// through to another variable, which may be one of shadowingVars.
var namerefDecls = map[string]bool{"declare": true, "typeset": true, "local": true}

// findShadows returns the command names file may redefine, and where: every
// function it declares, and every name at all once it runs eval or source,
// binds one of shadowingVars (the bindings assignedIn finds), calls one of
// shadowingCmds, or declares a nameref anywhere.
//
// A function, alias or PATH entry from the user's shell profile is not visible
// here; that gap is accepted, as for cd.
//
// With sourcedLater, a source or `.` redefines nothing (assumeSourcedLater).
func findShadows(file *syntax.File, sourcedLater bool) shadows {
	sh := shadows{names: map[string]uint{}, allFrom: unbounded}
	bindsLookup := func(r rebinds) bool {
		return r.all || slices.ContainsFunc(shadowingVars, func(v string) bool { return r.names[v] })
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			if x.Name != nil {
				sh.redefines(x.Name.Value, off(x.Pos()))
			}
			for _, name := range x.Names {
				sh.redefines(name.Value, off(x.Pos()))
			}
		case *syntax.ForClause, *syntax.WhileClause:
			sh.reruns = append(sh.reruns, span{off(x.Pos()), off(x.End())})
		case *syntax.Assign, *syntax.WordIter:
			// assignedIn reads one binding when handed one of these.
			if bindsLookup(assignedIn(x)) {
				sh.redefinesAll(off(x.Pos()))
			}
		case *syntax.CallExpr:
			if sourcedLater && loadsScript(x) {
				break
			}
			name, _ := shellast.Invocation(x.Args, shellast.WordLit)
			if shadowingCmds[shellast.CommandName(name)] || bindsLookup(callRebinds(x)) {
				sh.redefinesAll(off(x.Pos()))
			}
		}
		return true
	})
	if declaresNameref(file) {
		sh.redefinesAll(0)
	}
	return sh
}

// declaresNameref reports a declare / typeset / local -n anywhere in file,
// including one reached through a wrapper. A nameref writes through to the
// variable it names, so once one exists any assignment may bind any variable.
func declaresNameref(file *syntax.File) bool {
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CallExpr:
			name, rest := shellast.Invocation(x.Args, shellast.WordLit)
			found = found || (namerefDecls[shellast.CommandName(name)] && hasNamerefFlag(rest))
		case *syntax.DeclClause:
			for _, a := range x.Args {
				found = found || (a.Naked && a.Name == nil && a.Value != nil && hasNamerefFlag([]*syntax.Word{a.Value}))
			}
		}
		return !found
	})
	return found
}

// arithAssignOps are the arithmetic operators that bind their left operand.
var arithAssignOps = map[syntax.BinAritOperator]bool{
	syntax.Assgn: true, syntax.AddAssgn: true, syntax.SubAssgn: true, syntax.MulAssgn: true,
	syntax.QuoAssgn: true, syntax.RemAssgn: true, syntax.AndAssgn: true, syntax.OrAssgn: true,
	syntax.XorAssgn: true, syntax.ShlAssgn: true, syntax.ShrAssgn: true, syntax.AndBoolAssgn: true,
	syntax.OrBoolAssgn: true, syntax.XorBoolAssgn: true, syntax.PowAssgn: true,
}

// arithmeticAssignments returns a lasting poison for every variable an
// arithmetic expression binds (`let d=0`, `((d++))`, `for ((i=0; ...))`),
// wherever it sits. A target that is not a plain name poisons every variable.
func arithmeticAssignments(file *syntax.File) []lastingPoison {
	var out []lastingPoison
	poison := func(x syntax.ArithmExpr) {
		var r rebinds
		if w, ok := x.(*syntax.Word); ok && shellast.IsLiteral(w) {
			r.add(shellast.WordLit(w))
		} else {
			r.all = true
		}
		out = append(out, lastingPoison{r, off(x.Pos())})
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.BinaryArithm:
			if arithAssignOps[x.Op] {
				poison(x.X)
			}
		case *syntax.UnaryArithm:
			if x.Op == syntax.Inc || x.Op == syntax.Dec {
				poison(x.X)
			}
		}
		return true
	})
	return out
}

// hasNamerefFlag reports a -n among words, or a flag it cannot read.
func hasNamerefFlag(words []*syntax.Word) bool {
	for _, w := range words {
		if !shellast.IsLiteral(w) {
			return true
		}
		if flag := shellast.WordLit(w); strings.HasPrefix(flag, "-") && strings.ContainsRune(flag, 'n') {
			return true
		}
	}
	return false
}
