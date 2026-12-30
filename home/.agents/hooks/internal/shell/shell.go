// Package shell reads a shell command into the calls it plainly makes: the
// program and arguments of each simple command, with the wrappers in front of
// it (env, sudo, timeout, xargs) removed and the scripts it hands to a nested
// shell (`bash -c '...'`, eval) read the same way.
//
// It is a reader for tripwires, not a prover. A guard built on it fires when a
// guarded operation is written out, and says nothing about a command that
// reaches the same operation some other way: no shell reader can follow an
// interpreter, a script file or a Makefile, so pretending to follow every shell
// construct buys prompts and no safety. Whatever cannot be read here -- a word
// with a substitution in it, a variable set by a loop -- comes back as an Arg
// that is not Literal, and a rule skips it.
//
// What it does follow is what an agent writes without thinking about it:
// `NAME=value` assignments earlier in the command, `cd dir &&`, `~` and
// `$HOME`. Where the command may or may not have run something -- the right
// side of `&&`, a branch, a loop body, a background job -- the directory and
// variables it changes are unknown afterwards, so a rule that exempts a call
// for where it runs or what is exported never does so on a guess. Commands are
// parsed as bash, then as zsh, and a command neither parser accepts is split
// into words by hand (see roughCalls).
package shell

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Arg is one word of a call.
type Arg struct {
	// Text is the word's value when Literal. Otherwise it is the word as
	// written, for a message, or empty.
	Text string
	// Literal reports that Text is what the program receives: the word held
	// nothing the reader could not work out.
	Literal bool
	// Whole reports that a word which is not Literal still reaches the program
	// as exactly one word, since every expansion in it is quoted: `"$X"`, but
	// not `$X` or `"$@"`.
	Whole bool
}

// Lit is a literal Arg.
func Lit(text string) Arg { return Arg{Text: text, Literal: true} }

// Call is one simple command.
type Call struct {
	// Args are the program and its arguments, wrappers removed. Empty for a
	// compound command that only carries redirects.
	Args []Arg
	// Env are the variables set for this call alone: `NAME=value` in front of
	// it, or through `env`.
	Env map[string]Arg
	// VarsUnknown reports that the shell's variables and directory at this
	// call may not be what the reader tracked: the command ran something that
	// can change any of them (source, eval of text that is not literal, a
	// function that assigns or moves), it was read by splitting words, or the
	// call sits behind a wrapper that swaps the environment (sudo, `env -i`).
	VarsUnknown bool
	// Reads and Writes are the targets of the call's file redirects.
	Reads, Writes []Arg
	// Dir is the directory the call runs in, or empty when a `cd` the reader
	// could not follow, or one that may not have run, came before it.
	Dir string
	// Shadowed reports that the command declared a function by the name this
	// call is written with, so what runs may be that function (see Body).
	Shadowed bool

	// vars are the shell variables the command assigned before this call.
	vars map[string]variable
	// body reads the function this call runs (see Body).
	body func() []Call
}

// Body returns the calls made by the function this call runs, when the
// command declared one by the program's name: after `aws() { sealed aws "$@";
// }`, `aws s3 ls` runs sealed and not the CLI. They are read with the
// directory and variables the shell holds at the call. ok is false when no
// function is sure to stand in for the program: none was declared, its
// declaration may have been skipped, it is too long to read again at every
// call, or the call goes past it (`command aws`, `/usr/bin/aws`, `env aws`).
// Where VarsUnknown is set the function may since have been replaced.
func (c *Call) Body() (calls []Call, ok bool) {
	if c.body == nil {
		return nil, false
	}
	return c.body(), true
}

// variable is a shell variable the command assigned.
type variable struct {
	Arg
	// exported reports that programs the shell starts receive it.
	exported bool
}

// Name returns the program the call runs, without its directory: "git" for
// `/usr/bin/git`. It is empty when the program word is not literal.
func (c *Call) Name() string {
	if len(c.Args) == 0 || !c.Args[0].Literal || c.Args[0].Text == "" {
		return ""
	}
	return path.Base(c.Args[0].Text)
}

// Var returns the value the program receives for the environment variable
// name: from the call's own Env, then from what the shell exported. known is
// false when the value is set but unreadable, was assigned without being
// exported, or may have been changed by something the reader cannot see; set
// is false when nothing in the command sets it.
func (c *Call) Var(name string) (value string, set, known bool) {
	if a, ok := c.Env[name]; ok {
		if !a.Literal {
			return "", true, false
		}
		return a.Text, true, true
	}
	v, ok := c.vars[name]
	switch {
	case c.VarsUnknown:
		return "", ok, false
	case !ok:
		return "", false, true
	case !v.Literal || !v.exported:
		return "", true, false
	}
	return v.Text, true, true
}

// SetsPrefix reports whether the command sets, for this call or in the shell
// before it, a variable whose name starts with prefix.
func (c *Call) SetsPrefix(prefix string) bool {
	for name := range c.Env {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	for name := range c.vars {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// Script is a parsed command.
type Script struct {
	Calls []Call
	// Exact is false when a parser accepted neither the command nor a script
	// nested in it, and calls were read by splitting the text into words.
	Exact bool
}

const (
	// maxDepth bounds how deep nested scripts (`bash -c "bash -c ..."`) are read.
	maxDepth = 4
	// maxWord bounds the value of one word. A longer one is unreadable, which
	// stops `a=$a$a` repeated from growing without limit.
	maxWord = 64 << 10
	// maxNesting bounds how deep parentheses and braces may nest before the
	// command is left unread; the parser recurses once per level.
	maxNesting = 1000
	// maxLoopDepth bounds how many loops deep a body is read twice (see loop).
	maxLoopDepth = 3
	// maxBody bounds the source of a function Call.Body reads, since it is
	// read once per call.
	maxBody = 1 << 10
	// maxFuncs bounds how many functions the shell's state tracks, since each
	// declaration copies the list.
	maxFuncs = 64
	// maxCallees bounds how many functions are followed from one call.
	maxCallees = 256
)

// lookupEnv reads the hook's own environment, which the command's shell
// inherits.
var lookupEnv = os.LookupEnv

// Parse reads command, which runs in cwd, for a user whose home is home.
// Either directory may be empty when unknown.
func Parse(command, cwd, home string) Script {
	if tooNested(command) {
		return Script{}
	}
	r := &reader{home: home, declared: declarations{}}
	r.script(command, &state{dir: cwd, vars: map[string]variable{}}, 0)
	return Script{Calls: r.calls, Exact: !r.rough}
}

func tooNested(src string) bool {
	depth := 0
	for i := range len(src) {
		switch src[i] {
		case '(', '{':
			depth++
			if depth > maxNesting {
				return true
			}
		case ')', '}':
			if depth > 0 {
				depth--
			}
		}
	}
	return false
}

type reader struct {
	home  string
	calls []Call
	// rough is set once any script, nested ones included, had to be split into
	// words by hand.
	rough bool
	// declared are the functions the command has declared so far.
	declared declarations
	// loops counts the loop bodies being read.
	loops int
}

// declarations are the functions a command declared, by name, whether or not
// each declaration is sure to have run.
type declarations map[string]*declaration

type declaration struct {
	// changes reports that a body changes the shell: it assigns, moves, or
	// declares or removes a function.
	changes bool
	// calls are the programs and functions the bodies call.
	calls map[string]bool
}

func (d declarations) add(name string, changes bool, calls []Call) {
	known := d[name]
	if known == nil {
		known = &declaration{calls: map[string]bool{}}
		d[name] = known
	}
	known.changes = known.changes || changes
	for i := range calls {
		if callee := calls[i].Name(); callee != "" {
			known.calls[callee] = true
		}
	}
}

// changesShell reports whether calling name can change the shell, itself or
// through a function it calls, which may have been declared after it.
func (d declarations) changesShell(name string) bool {
	if d[name] == nil {
		return false
	}
	seen := map[string]bool{name: true}
	for next := []string{name}; len(next) > 0; {
		known := d[next[0]]
		next = next[1:]
		if known.changes || len(seen) > maxCallees {
			return true
		}
		for callee := range known.calls {
			if d[callee] != nil && !seen[callee] {
				seen[callee] = true
				next = append(next, callee)
			}
		}
	}
	return false
}

// state is what the shell holds at one point of the command.
type state struct {
	dir  string
	vars map[string]variable
	// funcs are the functions sure to be declared. The map is never written
	// in place, so states can hold the same one.
	funcs map[string]*function
	// shared reports that vars is also held by a Call or another state, so it
	// is copied before it is written.
	shared bool
	// unsure reports that something may have changed the shell behind the
	// reader's back.
	unsure bool
	// touched reports that this state was changed since it was forked.
	touched bool
}

// fork copies st for a part of the command whose changes do not reach the
// rest as they are: a subshell, a pipeline stage, a substitution, a branch.
func (st *state) fork() *state {
	st.shared = true
	f := *st
	f.touched = false
	return &f
}

func (st *state) set(name string, v variable) {
	if st.shared {
		st.vars = maps.Clone(st.vars)
		st.shared = false
	}
	st.vars[name] = v
	st.touched = true
}

// assign gives name a value the way `NAME=value` does: it stays exported if
// it already was, in the command or in the environment the shell inherited.
func (st *state) assign(name string, value Arg) {
	exported := st.vars[name].exported
	if !exported {
		_, exported = lookupEnv(name)
	}
	st.set(name, variable{Arg: value, exported: exported})
}

// export gives name a value and exports it; a nil value keeps the one it has.
func (st *state) export(name string, value *Arg) {
	v := st.vars[name]
	if value != nil {
		v.Arg = *value
	} else if _, assigned := st.vars[name]; !assigned {
		// Exporting a name the command never assigned changes nothing here.
		return
	}
	v.exported = true
	st.set(name, v)
}

// forget makes name's value unreadable.
func (st *state) forget(name string) {
	st.set(name, variable{exported: st.vars[name].exported})
}

// declare puts fn in place under name; a nil fn is one the reader does not
// follow.
func (st *state) declare(name string, fn *function) {
	st.touched = true
	_, replaces := st.funcs[name]
	if fn == nil || (!replaces && len(st.funcs) >= maxFuncs) {
		st.undeclare([]Arg{Lit(name)})
		return
	}
	funcs := maps.Clone(st.funcs)
	if funcs == nil {
		funcs = map[string]*function{}
	}
	funcs[name] = fn
	st.funcs = funcs
}

// undeclare forgets the functions `unset` or `unfunction` was given, or every
// one when a word cannot be read or is an option (`-m` takes patterns) other
// than the -f and -v that say what kind of name follows.
func (st *state) undeclare(words []Arg) {
	funcs := maps.Clone(st.funcs)
	for _, name := range words {
		if !name.Literal || (strings.HasPrefix(name.Text, "-") && name.Text != "-f" && name.Text != "-v") {
			funcs = nil
			break
		}
		delete(funcs, name.Text)
	}
	st.funcs = funcs
	st.touched = true
}

func (st *state) undeclareAll() {
	st.funcs = nil
	st.touched = true
}

func (st *state) move(dir string) {
	st.dir = dir
	st.touched = true
}

func (st *state) distrust() {
	st.unsure = true
	st.touched = true
}

// join leaves in st only what holds in other as well: the shell is in one of
// the two states and the reader cannot tell which.
func (st *state) join(other *state) {
	if st.dir != other.dir {
		st.dir = ""
	}
	st.unsure = st.unsure || other.unsure
	st.touched = st.touched || other.touched
	if len(st.funcs) > 0 {
		funcs := maps.Clone(st.funcs)
		maps.DeleteFunc(funcs, func(name string, fn *function) bool { return other.funcs[name] != fn })
		st.funcs = funcs
	}
	if reflect.ValueOf(st.vars).Pointer() == reflect.ValueOf(other.vars).Pointer() {
		return
	}
	for name, v := range st.vars {
		if o, ok := other.vars[name]; !ok || o != v {
			st.set(name, variable{exported: v.exported || o.exported})
		}
	}
	for name, o := range other.vars {
		if _, ok := st.vars[name]; !ok {
			st.set(name, variable{exported: o.exported})
		}
	}
}

// script parses src and reads its calls into r.
func (r *reader) script(src string, st *state, depth int) {
	w := &walker{reader: r, src: src, depth: depth}
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		file, err := syntax.NewParser(syntax.Variant(lang)).Parse(strings.NewReader(src), "")
		if err == nil {
			w.stmts(file.Stmts, st)
			return
		}
	}
	// Words split by hand lose the command's assignments and structure, so
	// nothing read this way may lean on the shell's state.
	r.rough = true
	st.distrust()
	for _, words := range roughCalls(src) {
		w.emit(words, nil, nil, nil, nil, st)
	}
}

type walker struct {
	*reader
	src   string
	depth int
}

// function is a shell function the command declared.
type function struct {
	body *syntax.Stmt
	// w read the declaration, and holds the source its words are quoted from.
	w *walker
}

// calls reads the function's body as run from a shell in the state at.
func (f *function) calls(at *state) []Call {
	r := &reader{home: f.w.home, declared: f.w.declared}
	w := &walker{reader: r, src: f.w.src, depth: f.w.depth}
	w.stmt(f.body, at.fork())
	return r.calls
}

func (w *walker) stmts(list []*syntax.Stmt, st *state) {
	for _, s := range list {
		w.stmt(s, st)
	}
}

func (w *walker) stmt(s *syntax.Stmt, st *state) {
	if s == nil {
		return
	}
	if !s.Background && !s.Disown {
		w.command(s, st)
		return
	}
	// A background job is its own process. bash and zsh disagree on how much
	// of `cd x && y &` that is, so what the job changes is unknown afterwards.
	job := st.fork()
	w.command(s, job)
	st.join(job)
}

func (w *walker) command(s *syntax.Stmt, st *state) {
	// Redirects are opened before the command runs, from where the shell is
	// now.
	opened := st.dir
	reads, writes := w.redirects(s.Redirs, st)
	switch c := s.Cmd.(type) {
	case nil:
	case *syntax.CallExpr:
		w.call(c, reads, writes, w.stdinText(s.Redirs, st), st)
		return
	case *syntax.BinaryCmd:
		if c.Op == syntax.Pipe || c.Op == syntax.PipeAll {
			w.stmt(c.X, st.fork())
			// zsh runs the last stage in the shell itself and bash does not, so
			// what it changes is unknown afterwards.
			last := st.fork()
			w.stmt(c.Y, last)
			st.join(last)
		} else {
			w.andOr(c, st)
		}
	case *syntax.Subshell:
		w.stmts(c.Stmts, st.fork())
	case *syntax.Block:
		w.stmts(c.Stmts, st)
	case *syntax.IfClause:
		w.branches(c, st)
	case *syntax.WhileClause:
		w.loop(st, func(pass *state) {
			w.stmts(c.Cond, pass)
			w.stmts(c.Do, pass)
		})
	case *syntax.ForClause:
		variable := ""
		if it, ok := c.Loop.(*syntax.WordIter); ok {
			variable = it.Name.Value
			for _, word := range it.Items {
				w.substitutions(word, st)
			}
		} else {
			w.substitutions(c.Loop, st)
		}
		w.loop(st, func(pass *state) {
			if variable != "" {
				// The loop variable holds a different value each time round.
				pass.forget(variable)
			}
			w.stmts(c.Do, pass)
		})
	case *syntax.CaseClause:
		w.substitutions(c.Word, st)
		// No pattern may match, so the state before the arms is one outcome.
		arms := make([]*state, 0, len(c.Items))
		for _, item := range c.Items {
			for _, pattern := range item.Patterns {
				w.substitutions(pattern, st)
			}
			arm := st.fork()
			w.stmts(item.Stmts, arm)
			arms = append(arms, arm)
		}
		for _, arm := range arms {
			st.join(arm)
		}
	case *syntax.FuncDecl:
		w.function(c, st)
	case *syntax.TimeClause:
		w.stmt(c.Stmt, st)
	case *syntax.CoprocClause:
		w.stmt(c.Stmt, st.fork())
	case *syntax.DeclClause:
		w.declare(c, st)
	default:
		w.substitutions(c, st)
	}
	if len(reads) > 0 || len(writes) > 0 {
		st.shared = true
		w.calls = append(w.calls, Call{Reads: reads, Writes: writes, Dir: opened, vars: st.vars, VarsUnknown: st.unsure})
	}
}

// andOr reads `a && b || c`. Only a is sure to run: each later command sees
// what the ones before it did, but may itself be skipped, so afterwards only
// what holds with and without it is known.
func (w *walker) andOr(c *syntax.BinaryCmd, st *state) {
	later := []*syntax.Stmt{c.Y}
	first := c.X
	for {
		b, ok := first.Cmd.(*syntax.BinaryCmd)
		if !ok || (b.Op != syntax.AndStmt && b.Op != syntax.OrStmt) ||
			first.Negated || first.Background || first.Disown || len(first.Redirs) > 0 {
			break
		}
		later = append(later, b.Y)
		first = b.X
	}
	w.stmt(first, st)
	skipped := make([]*state, 0, len(later))
	for _, s := range slices.Backward(later) {
		skipped = append(skipped, st.fork())
		w.stmt(s, st)
	}
	for _, before := range skipped {
		st.join(before)
	}
}

// branches reads an if clause: every condition up to the branch taken runs,
// then exactly one branch, or none when there is no else.
func (w *walker) branches(c *syntax.IfClause, st *state) {
	var ends []*state
	hasElse := false
	for ; c != nil; c = c.Else {
		hasElse = len(c.Cond) == 0
		w.stmts(c.Cond, st)
		branch := st.fork()
		w.stmts(c.Then, branch)
		ends = append(ends, branch)
	}
	if hasElse {
		touched := st.touched
		*st = *ends[0]
		st.shared = true
		st.touched = st.touched || touched
		ends = ends[1:]
	}
	for _, end := range ends {
		st.join(end)
	}
}

// loop reads a loop body, which runs any number of times, each pass starting
// where the last one left the shell. The body is read once to learn what it
// changes and again, with those changes unknown, for its calls.
func (w *walker) loop(st *state, body func(*state)) {
	if w.loops >= maxLoopDepth {
		// Reading twice doubles the work at every level; this deep, nothing
		// about the shell is assumed.
		st.move("")
		st.distrust()
		body(st)
		st.move("")
		return
	}
	w.loops++
	defer func() { w.loops-- }()

	mark := len(w.calls)
	trial := st.fork()
	body(trial)
	w.calls = w.calls[:mark]
	st.join(trial)

	pass := st.fork()
	body(pass)
	st.join(pass)
}

// function reads a function's body. It runs when the function is called, from
// wherever the shell is by then, so its calls get no credit for the state at
// the declaration. zsh's anonymous function (`() { ... }`) runs on the spot.
func (w *walker) function(c *syntax.FuncDecl, st *state) {
	names := c.Names
	if c.Name != nil {
		names = append(slices.Clone(names), c.Name)
	}
	if len(names) == 0 {
		w.stmt(c.Body, st)
		return
	}
	body := st.fork()
	body.dir = ""
	body.unsure = true
	mark := len(w.calls)
	w.stmt(c.Body, body)
	var fn *function
	if c.Body.End().Offset()-c.Body.Pos().Offset() <= maxBody {
		fn = &function{body: c.Body, w: w}
	}
	for _, name := range names {
		w.declared.add(name.Value, body.touched, w.calls[mark:])
		st.declare(name.Value, fn)
	}
}

// declare reads export, declare, local, typeset and readonly.
func (w *walker) declare(c *syntax.DeclClause, st *state) {
	if c.Variant != nil && c.Variant.Value == "local" {
		// A local is gone when its function returns, so it is no change to
		// the shell the function was called from.
		defer func(touched bool) { st.touched = touched }(st.touched)
	}
	exports := c.Variant != nil && c.Variant.Value == "export"
	for _, a := range c.Args {
		switch {
		case a.Name != nil && a.Naked:
			if exports {
				st.export(a.Name.Value, nil)
			}
		case a.Name != nil:
			value := w.assigned(a, st)
			if exports {
				st.export(a.Name.Value, &value)
			} else {
				st.assign(a.Name.Value, value)
			}
		case a.Value != nil:
			// A word rather than an assignment: an option, a quoted
			// `"NAME=value"`, or a substitution that expands to assignments.
			word := w.word(a.Value, st, true)
			name, value, assigns := strings.Cut(word.Text, "=")
			switch {
			case !word.Literal:
				st.distrust()
			case strings.HasPrefix(word.Text, "-"):
				exports = exports || strings.Contains(word.Text, "x")
			case !isName(name):
			case assigns && exports:
				lit := Lit(value)
				st.export(name, &lit)
			case assigns:
				st.assign(name, Lit(value))
			case exports:
				st.export(name, nil)
			}
		}
	}
}

// substitutions reads the commands run by every command and process
// substitution under n, each in its own fork of st.
func (w *walker) substitutions(n syntax.Node, st *state) {
	if n == nil {
		return
	}
	syntax.Walk(n, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst:
			w.stmts(x.Stmts, st.fork())
			return false
		case *syntax.ProcSubst:
			w.stmts(x.Stmts, st.fork())
			return false
		}
		return true
	})
}

func (w *walker) redirects(redirs []*syntax.Redirect, st *state) (reads, writes []Arg) {
	for _, r := range redirs {
		if r.Hdoc != nil {
			// An unquoted here-document expands its body.
			w.substitutions(r.Hdoc, st)
		}
		if r.Word == nil {
			continue
		}
		switch r.Op {
		case syntax.RdrIn, syntax.RdrInOut:
			reads = append(reads, w.word(r.Word, st, true))
		case syntax.RdrOut, syntax.AppOut, syntax.RdrAll, syntax.AppAll, syntax.RdrClob:
			writes = append(writes, w.word(r.Word, st, true))
		default:
			w.substitutions(r.Word, st)
		}
	}
	return reads, writes
}

// stdinText returns the text redirs feed the command on its standard input,
// when it is plain: a here-document whose delimiter was quoted or whose body
// expands nothing, or a literal here-string.
func (w *walker) stdinText(redirs []*syntax.Redirect, st *state) *string {
	for _, r := range redirs {
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			if r.Hdoc == nil {
				continue
			}
			var b strings.Builder
			for _, part := range r.Hdoc.Parts {
				lit, ok := part.(*syntax.Lit)
				if !ok {
					return nil
				}
				b.WriteString(lit.Value)
			}
			text := b.String()
			return &text
		case syntax.WordHdoc:
			if r.Word == nil {
				continue
			}
			if text := w.text(r.Word, st, false); text.Literal {
				return &text.Text
			}
			return nil
		}
	}
	return nil
}

func (w *walker) call(c *syntax.CallExpr, reads, writes []Arg, stdin *string, st *state) {
	args := make([]Arg, 0, len(c.Args))
	for _, word := range c.Args {
		arg := w.word(word, st, true)
		if arg.Literal && arg.Text == "" && vanishes(word) {
			continue
		}
		if !arg.Literal {
			args = append(args, w.braces(word, arg, st)...)
			continue
		}
		args = append(args, arg)
	}
	env := make(map[string]Arg, len(c.Assigns))
	for _, a := range c.Assigns {
		if a.Name == nil {
			continue
		}
		value := w.assigned(a, st)
		if a.Name.Value == "functions" {
			// zsh keeps its functions in this array.
			st.undeclareAll()
		}
		if len(args) == 0 {
			st.assign(a.Name.Value, value)
		} else {
			env[a.Name.Value] = value
		}
	}
	if len(args) > 0 || len(reads) > 0 || len(writes) > 0 {
		w.emit(args, env, reads, writes, stdin, st)
	}
}

// The most brace lists, and items across them, that braces expands in one
// word. Each list multiplies the words, so this bounds them at a few dozen.
const (
	maxBraceLists = 2
	maxBraceItems = 16
)

// braces returns the words a brace list makes of word (`dist/{a,b}`), or
// whole, the word as the reader has it, when it holds no list or one too
// large to expand. A sequence (`{1..9}`) is left alone: its size is not
// bounded by the length of the command.
func (w *walker) braces(word *syntax.Word, whole Arg, st *state) []Arg {
	src := whole.Text
	if !braceList.MatchString(src) || braceSequence.MatchString(src) ||
		strings.Count(src, "{") > maxBraceLists || strings.Count(src, ",") > maxBraceItems {
		return []Arg{whole}
	}
	// SplitBraces rewrites the word it is given into nodes syntax.Walk panics
	// on, and a loop body or a function is read more than once, so it gets a
	// copy. It also takes any `..` in a list for a sequence, as in
	// `{a,../b}`; there is none here, so the dots are hidden from it.
	split := &syntax.Word{Parts: replaceLits(word.Parts, "..", hiddenDots)}
	if !syntax.SplitBraces(split) {
		return []Arg{whole}
	}
	expanded := expandBraces(split.Parts)
	args := make([]Arg, 0, len(expanded))
	for _, parts := range expanded {
		arg := w.text(&syntax.Word{Parts: replaceLits(parts, hiddenDots, "..")}, st, true)
		if !arg.Literal {
			// The expanded word has no place in the source to quote.
			arg = whole
		}
		args = append(args, arg)
	}
	return args
}

// hiddenDots stands for `..` while a word is split. No command holds a NUL.
const hiddenDots = "\x00"

// replaceLits returns parts with from replaced by to in the unquoted text,
// leaving the parts it was given as they were.
func replaceLits(parts []syntax.WordPart, from, to string) []syntax.WordPart {
	out := slices.Clone(parts)
	for i, part := range out {
		if lit, ok := part.(*syntax.Lit); ok && strings.Contains(lit.Value, from) {
			replaced := *lit
			replaced.Value = strings.ReplaceAll(lit.Value, from, to)
			out[i] = &replaced
		}
	}
	return out
}

// expandBraces returns the words the brace lists in parts stand for. The
// library's expand.Braces builds them in one shared slice, so that with enough
// parts in front of a list every word comes out as the last.
func expandBraces(parts []syntax.WordPart) [][]syntax.WordPart {
	for i, part := range parts {
		list, ok := part.(*syntax.BraceExp)
		if !ok {
			continue
		}
		var out [][]syntax.WordPart
		for _, item := range list.Elems {
			out = append(out, expandBraces(slices.Concat(parts[:i], item.Parts, parts[i+1:]))...)
		}
		return out
	}
	return [][]syntax.WordPart{parts}
}

// vanishes reports a word made only of unquoted expansions, which the shell
// drops when they expand to nothing: `$SUDO git push` with SUDO empty.
func vanishes(word *syntax.Word) bool {
	for _, part := range word.Parts {
		if _, ok := part.(*syntax.ParamExp); !ok {
			return false
		}
	}
	return len(word.Parts) > 0
}

// assigned returns the value an assignment gives its variable, which is
// unreadable for an array, an append or an indexed element.
func (w *walker) assigned(a *syntax.Assign, st *state) Arg {
	if a.Append || a.Index != nil || a.Array != nil {
		w.substitutions(a, st)
		return Arg{}
	}
	if a.Value == nil {
		return Lit("")
	}
	return w.word(a.Value, st, false)
}

// word works out the value of one word, reading any substitution in it for
// the calls it makes. splits says the word is one the shell splits after
// expanding it (an argument, not an assigned value).
func (w *walker) word(word *syntax.Word, st *state, splits bool) Arg {
	w.substitutions(word, st)
	return w.text(word, st, splits)
}

// text is word without reading substitutions.
func (w *walker) text(word *syntax.Word, st *state, splits bool) Arg {
	var b strings.Builder
	for i, part := range word.Parts {
		text, ok := w.part(part, st, i == 0, false, splits)
		if !ok || b.Len()+len(text) > maxWord {
			return Arg{Text: w.source(word), Whole: w.staysWhole(word)}
		}
		b.WriteString(text)
	}
	return Lit(b.String())
}

// staysWhole reports a word the shell passes on as one word whatever its
// expansions hold (see Arg.Whole). It knows the few forms that do and refuses
// the rest: `"$@"`, `"${a[@]}"` and `"${x:-$@}"` are a word per element, as is
// `"$a[@]"` in zsh, which bash reads as `$a` and then text.
func (w *walker) staysWhole(word *syntax.Word) bool {
	for _, part := range word.Parts {
		switch x := part.(type) {
		case *syntax.Lit:
			if !plainText.MatchString(x.Value) {
				return false
			}
		case *syntax.SglQuoted:
		case *syntax.DblQuoted:
			if w.expandsInZsh(x) {
				return false
			}
			expanded := false
			for _, inner := range x.Parts {
				switch p := inner.(type) {
				case *syntax.Lit:
					if expanded && strings.HasPrefix(p.Value, "[") {
						return false
					}
				case *syntax.ParamExp:
					if !plainParam.MatchString(w.source(p)) {
						return false
					}
				case *syntax.CmdSubst, *syntax.ArithmExp:
				default:
					return false
				}
				_, expanded = inner.(*syntax.ParamExp)
			}
		default:
			return false
		}
	}
	return true
}

var (
	// plainText matches unquoted text that no shell expands.
	plainText = regexp.MustCompile(`^[\w=@%+:,./-]*$`)
	// plainParam matches the value of one variable: `$x`, `${x}`, `$1`.
	plainParam   = regexp.MustCompile(`^\$(\w+|\{\w+\})$`)
	zshExpansion = regexp.MustCompile(`\$[=^~]+\w`)
)

// expandsInZsh reports quoted text holding an expansion only zsh knows, which
// the bash parser takes for text: `"$=x"` splits x at its spaces.
func (w *walker) expandsInZsh(quoted *syntax.DblQuoted) bool {
	return zshExpansion.MatchString(strings.ReplaceAll(w.source(quoted), `\$`, ""))
}

func (w *walker) source(n syntax.Node) string {
	start, end := int(n.Pos().Offset()), int(n.End().Offset())
	if start < 0 || end > len(w.src) || start > end {
		return ""
	}
	return w.src[start:end]
}

func (w *walker) part(part syntax.WordPart, st *state, first, quoted, splits bool) (string, bool) {
	switch x := part.(type) {
	case *syntax.Lit:
		if quoted {
			return unescape(x.Value, "$`\"\\\n"), true
		}
		return w.bare(x.Value, first, st)
	case *syntax.SglQuoted:
		if x.Dollar && strings.Contains(x.Value, `\`) {
			return "", false
		}
		return x.Value, true
	case *syntax.DblQuoted:
		if x.Dollar || w.expandsInZsh(x) {
			return "", false
		}
		var b strings.Builder
		for _, p := range x.Parts {
			text, ok := w.part(p, st, false, true, splits)
			if !ok {
				return "", false
			}
			b.WriteString(text)
		}
		return b.String(), true
	case *syntax.ParamExp:
		text, ok := w.param(x, st)
		// bash splits an unquoted value at its spaces and expands its globs,
		// so it is not one word; zsh keeps it whole, and the reader cannot
		// tell which shell runs a nested script.
		if ok && splits && !quoted && strings.ContainsAny(text, " \t\n*?[") {
			return "", false
		}
		return text, ok
	}
	return "", false
}

// bare returns the value of unquoted text. A `$` left in it is an expansion
// the bash parser did not recognise (zsh's `$=x`), and a brace list becomes
// several words; neither has one value.
func (w *walker) bare(text string, first bool, st *state) (string, bool) {
	if strings.Contains(strings.ReplaceAll(text, `\$`, ""), "$") || braceList.MatchString(text) {
		return "", false
	}
	if first && strings.HasPrefix(text, "~") {
		rest := text[1:]
		home, ok := w.homeIn(st)
		if !ok || (rest != "" && !strings.HasPrefix(rest, "/")) {
			return "", false
		}
		text = home + rest
	}
	return unescape(text, ""), true
}

// homeIn returns what `~` expands to: the value the command gave HOME, else
// the user's home.
func (w *walker) homeIn(st *state) (string, bool) {
	if v, ok := st.vars["HOME"]; ok {
		return v.Text, v.Literal
	}
	return w.home, w.home != ""
}

// braceSequence matches a brace expansion that counts: `{1..3}`, `{a..z..2}`.
var braceSequence = regexp.MustCompile(`\{[^{},]*\.\.[^{},]*\}`)

// braceList matches a brace expansion: `{a,b}` or `{1..3}`.
var braceList = regexp.MustCompile(`\{[^{}]*(,|\.\.)[^{}]*\}`)

// unescape removes the backslashes that quote the next character. Inside
// double quotes only the characters in only are quoted that way; outside,
// every character is.
func unescape(text, only string) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && (only == "" || strings.IndexByte(only, text[i+1]) >= 0) {
			i++
			if text[i] == '\n' {
				continue
			}
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// param returns the value of `$name` or `${name}` when the command set it to
// literal text, or when it is HOME or PWD and the command did not assign
// them. Where something unseen may have changed the shell (state.unsure) these
// are the reader's best reading; Call.VarsUnknown tells a rule not to build an
// exemption on them.
func (w *walker) param(x *syntax.ParamExp, st *state) (string, bool) {
	if x.Param == nil || x.Flags != nil || x.NestedParam != nil || x.Excl || x.Length || x.Width || x.IsSet ||
		x.Index != nil || len(x.Modifiers) > 0 || x.Slice != nil || x.Repl != nil || x.Names != 0 {
		return "", false
	}
	// `${HOME:?}` and `${DIR:-fallback}` are the variable's own value when it
	// has one, which is the only case read here.
	guarded := x.Exp != nil
	if guarded {
		switch x.Exp.Op {
		case syntax.ErrorUnset, syntax.ErrorUnsetOrNull, syntax.DefaultUnset, syntax.DefaultUnsetOrNull:
		default:
			return "", false
		}
	}
	var (
		text string
		ok   bool
	)
	switch name := x.Param.Value; name {
	case "HOME":
		text, ok = w.homeIn(st)
	case "PWD":
		text, ok = st.dir, st.dir != ""
	default:
		v := st.vars[name]
		text, ok = v.Text, v.Literal
	}
	if guarded && text == "" {
		return "", false
	}
	return text, ok
}

// emit records the call args make once its wrappers are removed, applies what
// it does to the shell (cd, read, source), and reads any script it hands on.
// stdin is the plain text the call is fed on standard input, if any.
func (w *walker) emit(args []Arg, env map[string]Arg, reads, writes []Arg, stdin *string, st *state) {
	u := unwrap(args, env)
	call := Call{
		Args: u.args, Env: u.env, Reads: reads, Writes: writes,
		Dir: st.dir, vars: st.vars, VarsUnknown: st.unsure || u.envUnknown,
	}
	st.shared = true
	if u.moved {
		call.Dir = ""
	}
	// Only the name as the shell reads it finds a function: a path, or a
	// wrapper in front, goes past it.
	if len(args) > 0 && args[0].Literal {
		call.Shadowed = w.declared[args[0].Text] != nil
		if fn, sure := st.funcs[args[0].Text]; sure {
			at := st.fork()
			for k, v := range env {
				at.set(k, variable{Arg: v, exported: true})
			}
			call.body = func() []Call { return fn.calls(at) }
		}
	}
	w.calls = append(w.calls, call)

	name := call.Name()
	rest := u.args
	if len(rest) > 0 {
		rest = rest[1:]
	}
	// inner is the state a script the call hands on starts in: this one, with
	// the call's own environment exported and, being another shell's, without
	// its functions.
	inner := func() *state {
		in := st.fork()
		in.funcs = nil
		in.dir, in.unsure = call.Dir, call.VarsUnknown
		for k, v := range u.env {
			in.set(k, variable{Arg: v, exported: true})
		}
		return in
	}
	switch {
	case name == "git":
		// git runs a rebase's exec scripts at the top of the worktree.
		for _, text := range rebaseExecs(rest) {
			top := inner()
			top.dir = ""
			w.nested(text, top)
		}
	case name == "find":
		for _, sub := range findExecs(rest) {
			w.emit(sub, nil, nil, nil, nil, inner())
		}
	case isShell(name):
		if text, ok := shellScript(rest, stdin); ok {
			w.nested(text, inner())
		}
	}
	// A builtin behind a program (`env cd /x`, `sudo export A=b`) runs in that
	// program's process, if at all, and leaves this shell as it was.
	if u.external {
		return
	}
	w.builtin(name, rest, u.env, st)
	if w.declared.changesShell(name) {
		st.distrust()
	}
}

// builtin applies what a shell builtin, run with env set in front of it, does
// to the shell's state, and reads the script eval and trap are given.
func (w *walker) builtin(name string, rest []Arg, env map[string]Arg, st *state) {
	switch name {
	case "cd", "chdir":
		st.move(w.chdir(rest, st.dir))
	case "pushd":
		if !hasWord(rest, "-n") {
			st.move(w.chdir(rest, st.dir))
		}
	case "popd":
		st.move("")
	case "unfunction":
		st.undeclare(rest)
	case "unhash", "disable", "enable", "functions", "autoload", "alias":
		// zsh's other ways to remove, replace or shadow a function.
		st.undeclareAll()
	case "read", "mapfile", "readarray", "unset", "getopts":
		if name == "unset" {
			st.undeclare(rest)
		}
		for _, a := range rest {
			if a.Literal && !strings.HasPrefix(a.Text, "-") {
				st.forget(a.Text)
			}
		}
	case "printf":
		for i, a := range rest {
			if a.Literal && a.Text == "-v" && i+1 < len(rest) && rest[i+1].Literal {
				st.forget(rest[i+1].Text)
			}
		}
	case "export", "declare", "local", "typeset", "readonly":
		// Reached through a wrapper or the rough reading; the parser reads the
		// plain form as a declaration (see declare).
		exports := name == "export"
		for _, a := range rest {
			name, value, assigns := strings.Cut(a.Text, "=")
			switch {
			case !a.Literal:
				st.distrust()
			case strings.HasPrefix(a.Text, "-"):
				exports = exports || strings.Contains(a.Text, "x")
			case !isName(name):
			case assigns && exports:
				lit := Lit(value)
				st.export(name, &lit)
			case assigns:
				st.assign(name, Lit(value))
			case exports:
				st.export(name, nil)
			}
		}
	case "source", ".":
		st.distrust()
	case "eval":
		text, ok := joined(afterTerminator(rest))
		switch {
		case !ok:
			st.distrust()
		case len(env) == 0:
			w.nested(text, st)
		default:
			// The script sees the variables set in front of eval; whether they
			// outlast it depends on the shell and its options.
			in := st.fork()
			for k, v := range env {
				in.set(k, variable{Arg: v, exported: true})
			}
			w.nested(text, in)
			st.join(in)
		}
	case "trap":
		// `trap -p` and `trap - EXIT` set no handler. One that is set runs
		// later, wherever the shell is by then, with the functions it has then.
		rest = afterTerminator(rest)
		if len(rest) > 1 && rest[0].Literal && !strings.HasPrefix(rest[0].Text, "-") {
			handler := st.fork()
			handler.dir = ""
			handler.funcs = nil
			w.nested(rest[0].Text, handler)
			// On anything but the shell's exit (DEBUG, ERR, a signal) it can run
			// between any two of the commands that follow.
			beforeExit := slices.ContainsFunc(rest[1:], func(signal Arg) bool {
				return !signal.Literal || (signal.Text != "EXIT" && signal.Text != "0")
			})
			if handler.touched && beforeExit {
				st.distrust()
			}
		}
	}
}

// afterTerminator drops a leading `--`.
func afterTerminator(args []Arg) []Arg {
	if len(args) > 0 && args[0].Literal && args[0].Text == "--" {
		return args[1:]
	}
	return args
}

func hasWord(args []Arg, word string) bool {
	for _, a := range args {
		if a.Literal && a.Text == word {
			return true
		}
	}
	return false
}

// nested reads a script the command hands on, run in the shell st describes.
func (w *walker) nested(text string, st *state) {
	if w.depth+1 >= maxDepth {
		st.distrust()
		return
	}
	w.script(text, st, w.depth+1)
}

// chdir returns where `cd args` leaves a shell that was in dir, or "" when
// that cannot be read.
func (w *walker) chdir(args []Arg, dir string) string {
	for len(args) > 0 && args[0].Literal && strings.HasPrefix(args[0].Text, "-") && args[0].Text != "-" {
		args = args[1:]
	}
	switch len(args) {
	case 0:
		return w.home
	case 1:
	default:
		// Two operands are an error in bash and a substitution in zsh.
		return ""
	}
	target := args[0]
	switch {
	case !target.Literal || target.Text == "-" || target.Text == "":
		return ""
	case filepath.IsAbs(target.Text):
		return filepath.Clean(target.Text)
	case dir == "":
		return ""
	}
	return filepath.Join(dir, target.Text)
}

// joined returns args as one string when every one is literal.
func joined(args []Arg) (string, bool) {
	parts := make([]string, len(args))
	for i, a := range args {
		if !a.Literal {
			return "", false
		}
		parts[i] = a.Text
	}
	return strings.Join(parts, " "), len(parts) > 0
}

// isShell reports a program that runs shell text.
func isShell(name string) bool {
	switch name {
	case "bash", "sh", "zsh", "dash", "ksh":
		return true
	}
	return false
}

// shellScript returns the text a shell call runs, when the command holds it:
// the word after its options under -c (`bash -c 'git push'`, `sh -ec "..."`,
// `bash -euo pipefail -c "..."`), or stdin when the call names no script file
// (`bash <<'EOF'`, `bash -s -- arg <<'EOF'`).
func shellScript(args []Arg, stdin *string) (string, bool) {
	inline, readsStdin := false, false
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			return "", false
		}
		if a.Text == "--" || a.Text == "-" {
			i++
			break
		}
		if len(a.Text) < 2 || (a.Text[0] != '-' && a.Text[0] != '+') {
			break
		}
		if strings.HasPrefix(a.Text, "--") {
			if a.Text == "--rcfile" || a.Text == "--init-file" {
				i++
			}
			continue
		}
		if a.Text[0] == '-' {
			inline = inline || strings.Contains(a.Text, "c")
			readsStdin = readsStdin || strings.Contains(a.Text, "s")
		}
		// A cluster ending in o takes an option name: `-euo pipefail`.
		if strings.HasSuffix(a.Text, "o") || strings.HasSuffix(a.Text, "O") {
			i++
		}
	}
	switch {
	case inline:
		if i < len(args) && args[i].Literal {
			return args[i].Text, true
		}
	case stdin != nil && (readsStdin || i >= len(args)):
		return *stdin, true
	}
	return "", false
}

// rebaseExecs returns the scripts a `git rebase` runs after each commit
// through -x or --exec, when they are literal.
func rebaseExecs(args []Arg) []string {
	var out []string
	rebase := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			continue
		}
		switch {
		case !rebase:
			rebase = a.Text == "rebase"
		case strings.HasPrefix(a.Text, "--exec="):
			out = append(out, strings.TrimPrefix(a.Text, "--exec="))
		case a.Text == "--exec" || (isShortCluster(a.Text) && strings.HasSuffix(a.Text, "x")):
			if i+1 < len(args) && args[i+1].Literal {
				out = append(out, args[i+1].Text)
			}
			i++
		case isShortCluster(a.Text) && strings.HasPrefix(a.Text, "-x"):
			// The script is attached: `-x'make test'`.
			out = append(out, a.Text[2:])
		}
	}
	return out
}

// isShortCluster reports a word of single-letter options: `-i`, `-ix`.
func isShortCluster(word string) bool {
	return len(word) > 1 && word[0] == '-' && word[1] != '-'
}

// findExecs returns the commands a find call runs on what it matches: the
// words between each -exec (or -execdir, -ok, -okdir) and its `;` or `+`. The
// `{}` placeholder stands for a path and is not literal.
func findExecs(args []Arg) [][]Arg {
	var out [][]Arg
	for i := 0; i < len(args); i++ {
		if !args[i].Literal {
			continue
		}
		switch args[i].Text {
		case "-exec", "-execdir", "-ok", "-okdir":
		default:
			continue
		}
		var sub []Arg
		for i++; i < len(args); i++ {
			a := args[i]
			if a.Literal && (a.Text == ";" || a.Text == "+") {
				break
			}
			if a.Literal && strings.Contains(a.Text, "{}") {
				a = Arg{Text: a.Text}
			}
			sub = append(sub, a)
		}
		if len(sub) > 0 {
			out = append(out, sub)
		}
	}
	return out
}

func isName(s string) bool { return nameOnly.MatchString(s) }

var nameOnly = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
