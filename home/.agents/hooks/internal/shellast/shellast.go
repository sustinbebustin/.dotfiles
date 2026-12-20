// Package shellast holds the shell-parsing helpers the rules share: parsing a
// command into an AST, rendering words back to the literal text the rules match
// command names against, and pulling out the scripts a command hands to a
// nested shell so those can be parsed in turn. Nothing here decides anything.
//
// Census (census.go) records where a command binds each variable, for a rule
// that needs to know a variable has exactly one literal value. It substitutes
// nothing by itself: a rule asks it, and says what it does with the answer.
//
// Deliberately absent: the variable resolver in rules/dangerousrm. It is
// strictly more capable than WordLit (it substitutes `$VAR` from earlier
// assignments), and sharing it would silently widen what the other rules catch.
// Widening a guard is a behaviour change, so it stays where it is.
package shellast

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Status is the outcome of parsing a tool payload's command as shell.
type Status int

const (
	// Absent means there was no command to parse: either the tool carries no
	// command field, or the field was empty.
	Absent Status = iota
	// Unparseable means a command was present but the shell parser rejected
	// it. Rules differ on what to do here -- most allow, credfiles fails
	// closed -- so the case is kept distinct rather than folded into Absent.
	Unparseable
	// Parsed means the command parsed and the AST is available.
	Parsed
)

// Shell is a parsed command. Go has no sum types, so the invariant is stated
// here and held by Parse: file is non-nil exactly when status is Parsed. Use
// File to read it; the field is unexported so the two cannot drift apart.
type Shell struct {
	status Status
	file   *syntax.File
}

// Status reports which of the three cases this Shell is.
func (s Shell) Status() Status { return s.status }

// File returns the parsed AST, and false when the command was absent or did
// not parse. Callers that need the AST must go through this.
func (s Shell) File() (*syntax.File, bool) {
	return s.file, s.status == Parsed
}

// Parse parses cmd as shell. An empty cmd is Absent rather than an error: no
// command is not the same as a bad one.
func Parse(cmd string) Shell {
	if cmd == "" {
		return Shell{status: Absent}
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(cmd), "")
	if err != nil {
		return Shell{status: Unparseable}
	}
	return Shell{status: Parsed, file: file}
}

// LitText is the text of an unquoted literal with its backslash escapes
// removed. The parser keeps a word's source text, so `\cd` arrives as `\cd`
// while the shell runs `cd`; a rule matching on the raw value would miss it.
//
// Only unquoted literals are unescaped. Inside double quotes a backslash
// escapes just $ ` " \ and newline and is otherwise part of the text, so
// callers pass those through as they are.
func LitText(lit *syntax.Lit) string {
	if lit == nil {
		return ""
	}
	if !strings.Contains(lit.Value, `\`) {
		return lit.Value
	}
	var sb strings.Builder
	escaped := false
	for _, r := range lit.Value {
		switch {
		case escaped:
			sb.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		default:
			sb.WriteRune(r)
		}
	}
	// A trailing backslash is a line continuation the parser already consumed;
	// anything left is not an escape and is dropped with nothing to escape.
	return sb.String()
}

// WordLit renders the literal parts of a word, ignoring expansions (variables,
// command and arithmetic substitution). A word that is entirely an expansion
// renders as "".
func WordLit(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			sb.WriteString(LitText(x))
		case *syntax.SglQuoted:
			sb.WriteString(SglText(x))
		case *syntax.DblQuoted:
			for _, dp := range x.Parts {
				if lit, ok := dp.(*syntax.Lit); ok {
					sb.WriteString(lit.Value)
				}
			}
		}
	}
	return sb.String()
}

// SglText is the text a single-quoted part passes to the command. Plain '...'
// is taken as written; ANSI-C $'...' has its backslash escapes decoded, as
// zsh does, so `$'\x2eenv'` is `.env`. The text ends at a decoded NUL.
func SglText(x *syntax.SglQuoted) string {
	s, _ := sglDecode(x)
	return s
}

// sglDecode is SglText, with cut reporting a decoded NUL that ended the text.
func sglDecode(x *syntax.SglQuoted) (text string, cut bool) {
	if !x.Dollar {
		return x.Value, false
	}
	s, _, err := expand.Format(nil, zshEscapes(x.Value), nil)
	if err != nil {
		return x.Value, false
	}
	s, _, cut = strings.Cut(s, "\x00")
	return s, cut
}

// HoldsNUL reports a word with a `$'...'` part that decodes to a NUL. A
// command receives the text up to it, which is what WordLit renders; a zsh
// variable keeps the whole value, and an unquoted expansion of it splits at
// the NUL, so the text after it comes back as words of its own.
func HoldsNUL(w *syntax.Word) bool {
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if x, ok := n.(*syntax.SglQuoted); ok {
			_, cut := sglDecode(x)
			found = found || cut
		}
		return !found
	})
	return found
}

// exitSignals are the trap conditions that fire only as the shell ends.
var exitSignals = map[string]bool{"EXIT": true, "0": true}

// StoresCode reports whether file stores code to run at a point the guards
// cannot place: a trap on anything but the shell's exit (DEBUG runs before
// every command), or an assignment into zsh's function and alias tables,
// plain (`functions[f]='...'`) or through an expansion
// (`${functions[f]:=...}`). Such code can rebind any variable and change
// directory between two commands that look adjacent. Where the assignment
// sits says nothing about when it runs: a here-document's body follows its
// command in the text but is expanded before the command runs.
func StoresCode(file *syntax.File) bool {
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CallExpr:
			name, rest := Invocation(x.Args, WordLit)
			found = found || (CommandName(name) == "trap" && trapFires(rest))
		case *syntax.Assign:
			found = found || (x.Name != nil && codeTables[x.Name.Value])
		case *syntax.ParamExp:
			found = found || (x.Param != nil && codeTables[x.Param.Value] && x.Exp != nil &&
				(x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull))
		}
		return !found
	})
	return found
}

// codeTables are zsh's special associative arrays whose values are code.
var codeTables = map[string]bool{
	"functions": true, "dis_functions": true, "aliases": true, "dis_aliases": true,
	"galiases": true, "dis_galiases": true, "saliases": true, "dis_saliases": true,
}

// trapFires reports whether args, the words after `trap`, set an action that
// can run before the shell exits. Listing traps and resetting or ignoring a
// signal do not.
func trapFires(args []*syntax.Word) bool {
	if len(args) > 0 && WordLit(args[0]) == "--" && IsLiteral(args[0]) {
		args = args[1:]
	}
	if len(args) == 0 {
		return false
	}
	if !IsLiteral(args[0]) {
		return true
	}
	switch WordLit(args[0]) {
	case "", "-", "-l", "-p":
		return false
	}
	for _, sig := range args[1:] {
		if !IsLiteral(sig) || !exitSignals[strings.ToUpper(WordLit(sig))] {
			return true
		}
	}
	return len(args) == 1
}

// sharedEscapes are the characters that, after a backslash in $'...', mean the
// same to zsh and to expand.Format. `C` and `M` open zsh's control and meta
// forms, which make no printable character, so they are left as written too.
const sharedEscapes = `abeEfnrtvxuU\'"?CM`

// zshEscapes rewrites the $'...' escapes that zsh reads differently from
// expand.Format, which follows bash, into text Format reads zsh's way. zsh
// drops the backslash of an escape it does not know (`\i` is `i`, where bash
// keeps both characters), and keeps only the low byte of an octal escape
// (`\541` is `a`). Read bash's way, `$'mutat\ion'` and `$'.\545nv'` would hide
// the words the rules match on.
func zshEscapes(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			sb.WriteByte(s[i])
			continue
		}
		i++
		switch next := s[i]; {
		case isOctal(next):
			value, digits := 0, 0
			for ; digits < 3 && i+digits < len(s) && isOctal(s[i+digits]); digits++ {
				value = value*8 + int(s[i+digits]-'0')
			}
			i += digits - 1
			sb.WriteString(`\x`)
			sb.WriteString(strconv.FormatInt(int64(value&0xff|0x100), 16)[1:])
		case strings.IndexByte(sharedEscapes, next) >= 0:
			sb.WriteByte('\\')
			sb.WriteByte(next)
		default:
			sb.WriteByte(next)
		}
	}
	return sb.String()
}

func isOctal(b byte) bool { return b >= '0' && b <= '7' }

// IsLiteral reports whether w is plain text, so WordLit renders exactly what
// the shell will pass: no variable, command, or arithmetic expansion anywhere
// in it. Brace and glob expansion are not detected; callers that care reject
// those characters themselves.
func IsLiteral(w *syntax.Word) bool {
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit, *syntax.SglQuoted:
		case *syntax.DblQuoted:
			for _, dp := range x.Parts {
				if _, ok := dp.(*syntax.Lit); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// maxBraceWords is the most words one word's brace expansion may come to before
// ExpandBraces gives up on it. A hook must answer in milliseconds, and
// `{1..1000000}` or a long run of `{a,b}` pairs would otherwise be built out
// in full.
const maxBraceWords = 64

// ExpandBraces returns words with every unquoted brace list and sequence
// written out, as bash and zsh do before any other expansion: `{pr,close}` is
// the two words `pr` and `close`, and `-{X,}` the words `-X` and `-`. A rule
// that reads a command's arguments by position needs them this way. Braces
// that list nothing (`{owner}`) stay text.
//
// ok is false when some word expands to more than maxBraceWords; the words are
// then returned as given, and the caller knows only that it cannot say what the
// command's arguments are.
func ExpandBraces(words []*syntax.Word) (expanded []*syntax.Word, ok bool) {
	for _, w := range words {
		// SplitBraces rewrites the word it is given, and the tree is shared.
		split := *w
		if !syntax.SplitBraces(&split) {
			expanded = append(expanded, w)
			continue
		}
		if braceWords(&split) > maxBraceWords {
			return words, false
		}
		expanded = append(expanded, expand.Braces(&split)...)
	}
	return expanded, true
}

// braceWords counts the words w's brace expansion produces, giving up with a
// number over maxBraceWords once it is clear the answer is larger.
func braceWords(w *syntax.Word) int {
	total := 1
	for _, p := range w.Parts {
		br, isBrace := p.(*syntax.BraceExp)
		if !isBrace {
			continue
		}
		alternatives := 0
		if br.Sequence {
			alternatives = sequenceLen(br)
		} else {
			for _, elem := range br.Elems {
				alternatives += braceWords(elem)
			}
		}
		total *= min(alternatives, maxBraceWords+1)
		if total > maxBraceWords {
			return total
		}
	}
	return total
}

// sequenceLen is an upper bound on the length of the sequence `{from..to}`,
// ignoring any step. The ends are numbers, or else single characters, which is
// how expand.Braces reads them.
func sequenceLen(br *syntax.BraceExp) int {
	from, to := br.Elems[0].Lit(), br.Elems[1].Lit()
	a, errFrom := strconv.Atoi(from)
	b, errTo := strconv.Atoi(to)
	if errFrom != nil || errTo != nil {
		if from == "" || to == "" {
			return maxBraceWords + 1
		}
		a, b = int(from[0]), int(to[0])
	}
	if span := max(a, b) - min(a, b); span >= 0 && span < maxBraceWords {
		return span + 1
	}
	return maxBraceWords + 1
}

// IsOneArgument reports whether w reaches its command as exactly one argument
// whose text the shell does not rewrite: nothing in it is left to split, glob
// or brace-expand. Unquoted text must hold no glob, brace or expansion
// character (zsh's extendedglob `^` and `#` and its `$=name` forms included),
// and an expansion must sit in double quotes and stay one word there, which an
// array or "$@" does not. ANSI-C $'...' text is rewritten, so it does not
// qualify.
func IsOneArgument(w *syntax.Word) bool {
	for i, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(x.Value, globChars+"$`") || (i == 0 && strings.HasPrefix(x.Value, "=")) {
				return false
			}
		case *syntax.SglQuoted:
			// $'...' is decoded by the shell, and zsh and bash decode it
			// differently.
			if x.Dollar {
				return false
			}
		case *syntax.DblQuoted:
			for j, dp := range x.Parts {
				switch y := dp.(type) {
				case *syntax.Lit:
					if !quotedTextStays(y.Value) {
						return false
					}
				case *syntax.ParamExp:
					if subscript, _ := zshSuffix(y, partAfter(x.Parts, j)); subscript || !oneWordParam(y) {
						return false
					}
				case *syntax.CmdSubst, *syntax.ArithmExp:
				default:
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// globChars are the characters that, unquoted, let the shell make several
// arguments of a word or rewrite it: brace and glob expansion, a tilde, and
// zsh's extendedglob `^` and `#`.
const globChars = "{}*?[]~^#"

// quotedTextStays reports whether literal text inside double quotes is passed
// on as it is. A `$` the bash-mode parser left as text is one zsh still
// expands (`$=name`, `$~name`), and so is a backquote.
func quotedTextStays(text string) bool {
	return !strings.ContainsAny(strings.ReplaceAll(strings.ReplaceAll(text, `\\`, ""), `\$`, ""), "$`")
}

// oneWordParam reports a parameter expansion that is one word inside double
// quotes: no array subscript, no "$@" or "$*", none of zsh's flags or nesting,
// and no default or replacement that expands anything itself, since
// `"${u:-$@}"` is as many words as "$@".
func oneWordParam(pe *syntax.ParamExp) bool {
	if pe.Index != nil || pe.Names != 0 || pe.Flags != nil || pe.NestedParam != nil ||
		pe.Param == nil || pe.Param.Value == "@" || pe.Param.Value == "*" {
		return false
	}
	plain := func(w *syntax.Word) bool { return w == nil || IsLiteral(w) }
	if pe.Exp != nil && !plain(pe.Exp.Word) {
		return false
	}
	return pe.Repl == nil || (plain(pe.Repl.Orig) && plain(pe.Repl.With))
}

// partAfter returns the part following parts[i], or nil at the end.
func partAfter(parts []syntax.WordPart, i int) syntax.WordPart {
	if i+1 < len(parts) {
		return parts[i+1]
	}
	return nil
}

// zshSuffix reports text that zsh reads as part of the expansion before it,
// where the bash-mode parser sees an expansion followed by plain text. After a
// `$NAME` written without braces, `[...]` is a subscript -- `$x[2,-1]`, and
// `$x[@]`, which is several words even inside double quotes -- and `:` with a
// letter is a modifier that rewrites the value (`$x:t`, `$x:u`, `$x:s/a/b/`).
func zshSuffix(pe *syntax.ParamExp, next syntax.WordPart) (subscript, modifier bool) {
	lit, ok := next.(*syntax.Lit)
	if !ok || !pe.Short {
		return false, false
	}
	v := lit.Value
	if strings.HasPrefix(v, "[") {
		return true, false
	}
	if len(v) > 1 && v[0] == ':' {
		c := v[1]
		return false, c == '&' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	return false, false
}

// ZshSuffix reports whether zsh reads the text after parts[i], an expansion,
// as a subscript or modifier of it (see zshSuffix), so that the expansion's
// value is not what the word holds there.
func ZshSuffix(parts []syntax.WordPart, i int) bool {
	pe, ok := parts[i].(*syntax.ParamExp)
	if !ok {
		return false
	}
	subscript, modifier := zshSuffix(pe, partAfter(parts, i))
	return subscript || modifier
}

// IsParamWord reports whether w is nothing but one plain parameter expansion,
// `$R`, `${R}`, `"$R"` or `"${R}"` with R a name: a value the guard cannot
// know, standing where a single argument was written. It may still become
// several arguments -- unquoted by splitting, quoted through a bash nameref to
// an array -- so it proves nothing on its own; a rule uses it to tell a
// variable the agent could write out from any other expansion.
func IsParamWord(w *syntax.Word) bool {
	if w == nil || len(w.Parts) != 1 {
		return false
	}
	switch x := w.Parts[0].(type) {
	case *syntax.ParamExp:
		return plainParam(x)
	case *syntax.DblQuoted:
		if len(x.Parts) != 1 {
			return false
		}
		pe, ok := x.Parts[0].(*syntax.ParamExp)
		return ok && plainParam(pe)
	}
	return false
}

// plainParam reports a bare `$NAME` / `${NAME}` with NAME an identifier, so
// none of the special parameters (`$@`, `$*`), and no operator, subscript or
// zsh flag.
func plainParam(pe *syntax.ParamExp) bool {
	if pe.Param == nil || pe.Flags != nil || pe.Excl || pe.Length || pe.Width || pe.IsSet ||
		pe.NestedParam != nil || pe.Index != nil || len(pe.Modifiers) > 0 || pe.Slice != nil ||
		pe.Repl != nil || pe.Names != 0 || pe.Exp != nil {
		return false
	}
	return syntax.ValidName(pe.Param.Value)
}

// CommandName strips any leading path, so `/usr/local/bin/aws` and `aws` both
// resolve to "aws". So does `=aws`: zsh expands an unquoted `=name` to the path
// of the command name, and no other shell runs anything for it.
func CommandName(tok string) string {
	if len(tok) > 1 {
		tok = strings.TrimPrefix(tok, "=")
	}
	if i := strings.LastIndex(tok, "/"); i >= 0 {
		return tok[i+1:]
	}
	return tok
}

// wrapperFlags lists the commands that run another command, mapped to the
// flags of theirs that consume the following token. A guarded command can sit
// behind one of these -- `sudo git push` still pushes -- so a rule matching
// only the first word would miss it.
//
// Kept to wrappers whose argument list is plainly `[flags] command args...`,
// plus timeout, whose one operand before the command word is counted in
// wrapperOperands. `xargs` is absent: its command's arguments come from stdin,
// so the words here do not say what runs.
//
// A long flag may be cut short (`timeout --sig KILL 5 cmd`): these programs
// read their options with getopt_long, which takes any unambiguous prefix. See
// longOption.
var wrapperFlags = map[string]map[string]bool{
	// gtimeout is the name Homebrew's coreutils installs timeout under.
	"timeout":  {"-k": true, "--kill-after": true, "-s": true, "--signal": true},
	"gtimeout": {"-k": true, "--kill-after": true, "-s": true, "--signal": true},
	"nice":     {"-n": true, "--adjustment": true},
	"stdbuf": {
		"-i": true, "-o": true, "-e": true,
		"--input": true, "--output": true, "--error": true,
	},
	"caffeinate": {"-t": true, "-w": true},
	// zsh's precommand modifiers, `-` among them, and its `repeat N command`.
	"noglob":    {},
	"nocorrect": {},
	"-":         {},
	"repeat":    {},
	"sudo": {
		"-u": true, "-g": true, "-p": true, "-C": true,
		"-D": true, "-h": true, "-R": true, "-T": true, "-U": true,
		"-a": true, "-c": true, "-r": true, "-t": true,
		"--chdir": true, "--user": true, "--group": true, "--prompt": true,
		"--close-from": true, "--host": true, "--chroot": true,
		"--command-timeout": true, "--other-user": true, "--role": true, "--type": true,
	},
	"doas": {"-u": true, "-C": true, "-a": true},
	"env": {
		"-u": true, "--unset": true, "-C": true, "--chdir": true,
		"-S": true, "--split-string": true,
	},
	"command": {},
	"builtin": {},
	"exec":    {"-a": true},
	"nohup":   {},
}

// wrapperOperands is how many operands a wrapper takes between its flags and
// the command word: timeout's duration, repeat's count.
var wrapperOperands = map[string]int{"timeout": 1, "gtimeout": 1, "repeat": 1}

// shellWrappers are the wrappers the shell runs itself, so the command behind
// one is still a builtin where it names one. Every other wrapper is a program
// that runs the command as a child process: `env cd /x` runs /usr/bin/cd and
// leaves the shell where it was.
var shellWrappers = map[string]bool{
	"command": true, "builtin": true, "noglob": true, "nocorrect": true, "-": true, "repeat": true,
}

// elsewhereFlags are the wrapper flags that may run the command in a directory
// no word names: env's -S splits a string into more options, `-C dir` among
// them, and sudo's -i starts a login shell in the target user's home.
var elsewhereFlags = map[string]map[string]bool{
	"env":  {"-S": true, "--split-string": true},
	"sudo": {"-i": true, "--login": true},
}

// lookupFlags are the short flags, by wrapper, that turn the wrapper into a
// lookup that runs nothing: `command -v aws` prints where aws lives.
var lookupFlags = map[string]string{"command": "vV"}

// chdirFlags are the wrapper flags that run the wrapped command in another
// directory. Each also appears in wrapperFlags, since it consumes the next word.
var chdirFlags = map[string]map[string]bool{
	"env":  {"-C": true, "--chdir": true},
	"sudo": {"-D": true, "--chdir": true},
}

// Invocation returns the command a call actually runs, plus the words after it.
// Leading wrappers are stepped over, so `sudo -u deploy env FOO=1 aws s3 ls`
// reports "aws". The name is returned as written; apply CommandName to it when
// a path-prefixed spelling means the same thing.
//
// render turns a word into the text to match on. Callers pass WordLit unless
// they resolve more than it does.
//
// An empty name means no command word was found: the call is only wrappers, a
// lookup such as `command -v aws` that runs nothing, or a word render could not
// reduce to text (a command substitution, an unknown variable). Such a call is
// left alone, which is what the rules did before they looked through wrappers
// at all.
func Invocation(args []*syntax.Word, render func(*syntax.Word) string) (name string, rest []*syntax.Word) {
	inv := invoke(args, render)
	return inv.name, inv.rest
}

// wrapperScan is what invoke learns from a call's leading words.
type wrapperScan struct {
	name string
	rest []*syntax.Word
	// dirs are the literal targets of chdirFlags among the wrappers.
	dirs []string
	// unknownDir means a chdir flag's target was not a literal.
	unknownDir bool
	// child means a wrapper runs the command as a child process (see
	// shellWrappers), where it cannot change the shell's own state.
	child bool
}

func invoke(args []*syntax.Word, render func(*syntax.Word) string) wrapperScan {
	var inv wrapperScan
	for i := 0; i < len(args); {
		tok := render(args[i])
		if tok == "" {
			return inv
		}
		wrapper := CommandName(tok)
		flags, isWrapper := wrapperFlags[wrapper]
		if !isWrapper {
			inv.name, inv.rest = tok, args[i+1:]
			return inv
		}
		inv.child = inv.child || !shellWrappers[wrapper]
		var lookup bool
		i, lookup = inv.skipWrapperArgs(args, i+1, wrapper, flags, render)
		if lookup {
			return inv
		}
		i += wrapperOperands[wrapper]
	}
	return inv
}

// skipWrapperArgs advances past a wrapper's own flags and environment
// assignments, returning the index of the word that follows them. lookup
// reports a flag that makes the wrapper run nothing (see lookupFlags).
func (inv *wrapperScan) skipWrapperArgs(args []*syntax.Word, i int, wrapper string, flags map[string]bool,
	render func(*syntax.Word) string,
) (next int, lookup bool) {
	for i < len(args) {
		a := render(args[i])
		if strings.HasPrefix(a, "-") && !IsLiteral(args[i]) {
			// `env "-$X"` renders as `-`, but $X may spell -C/dir.
			inv.unknownDir = true
		}
		switch {
		case a == "--":
			// End of the wrapper's options; the command word is next, except
			// that env still reads assignments (`env -- GIT_DIR=x git`).
			i++
			for wrapper == "env" && i < len(args) && isEnvAssign(render(args[i])) {
				i++
			}
			return i, false
		case a == "-" && wrapper == "env":
			// A lone dash is env's -i.
			i++
		case len(a) > 1 && strings.HasPrefix(a, "-"):
			if !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], lookupFlags[wrapper]) {
				return i, true
			}
			flag, value, attached := SplitOption(a, flags)
			flag, ambiguous := longOption(flag, flags)
			loginCluster := wrapper == "sudo" && !strings.HasPrefix(a, "--") && strings.Contains(a, "i")
			if ambiguous || elsewhereFlags[wrapper][flag] || loginCluster {
				inv.unknownDir = true
			}
			chdir := chdirFlags[wrapper][flag]
			switch {
			case !flags[flag]:
				i++
			case !IsLiteral(args[i]):
				// The value may be attached where the guard cannot read it
				// (`env "-C$X" git push`), so the next word is not taken for it.
				i++
			case attached:
				if chdir {
					inv.addDir(value, IsLiteral(args[i]))
				}
				i++
			case i+1 < len(args):
				if chdir {
					inv.addDir(WordLit(args[i+1]), IsLiteral(args[i+1]))
				}
				i += 2
			default:
				if chdir {
					inv.unknownDir = true
				}
				i++
			}
		case isEnvAssign(a):
			i++
		default:
			return i, false
		}
	}
	return i, false
}

// longOption returns the value-taking long flag that flag abbreviates, as
// getopt_long resolves it: `--sig` is timeout's `--signal`. A flag that is
// spelled in full, is not a long flag, or abbreviates none is returned as it
// is. ambiguous reports a prefix of several value flags; the program rejects
// that, and the first in name order stands in so the word after it is still
// taken as a value and never as the command.
func longOption(flag string, valueFlags map[string]bool) (full string, ambiguous bool) {
	if valueFlags[flag] || len(flag) < len("--x") || !strings.HasPrefix(flag, "--") {
		return flag, false
	}
	var matches []string
	for name := range valueFlags {
		if strings.HasPrefix(name, flag) {
			matches = append(matches, name)
		}
	}
	if len(matches) == 0 {
		return flag, false
	}
	slices.Sort(matches)
	return matches[0], len(matches) > 1
}

// SplitOption reads one option word a against valueFlags, the options that take
// a value. A long option carries its value after `=`. A short cluster ends at
// its first value-taking letter: `-iu` is -u waiting for the next word, `-uFOO`
// is -u with FOO attached. When a takes no value, flag is a itself.
func SplitOption(a string, valueFlags map[string]bool) (flag, value string, attached bool) {
	if strings.HasPrefix(a, "--") {
		return strings.Cut(a, "=")
	}
	for j := 1; j < len(a); j++ {
		if f := "-" + a[j:j+1]; valueFlags[f] {
			return f, a[j+1:], j+1 < len(a)
		}
	}
	return a, "", false
}

func (inv *wrapperScan) addDir(dir string, literal bool) {
	if !literal {
		inv.unknownDir = true
		return
	}
	inv.dirs = append(inv.dirs, dir)
}

// WorkDirs returns every directory a command in file may run in: cwd, plus the
// target of each cd, pushd, `env -C` and `sudo -D` anywhere in it. A target
// starting with `.` or `..` (which CDPATH never redirects) is joined onto every
// directory found before it. known is false when a target cannot be pinned
// down -- another relative form, computed, `-`, `~`, a brace or glob, or absent
// (home) -- or when one may be applied repeatedly or out of order: a relative
// cd in a loop or function body, or any eval or source. Then no directory can
// be assumed for a relative path. An empty or relative cwd is unknown too.
//
// The set over-approximates: a cd inside a subshell, or on a branch that never
// runs, still adds its target. That is the safe direction for a caller that
// accepts a relative path only when it is acceptable from every directory
// returned. popd and pushd's stack rotations only revisit directories already
// in the set, so they add nothing.
func WorkDirs(file *syntax.File, cwd string) (dirs []string, known bool) {
	if !path.IsAbs(cwd) {
		return nil, false
	}
	dirs = []string{path.Clean(cwd)}
	known = true
	repeated := RepeatedSpans(file)
	add := func(dir string, at syntax.Pos) {
		var next []string
		first, _, _ := strings.Cut(dir, "/")
		switch {
		case strings.ContainsAny(dir, "{*?["):
			known = false
			return
		case path.IsAbs(dir):
			next = []string{path.Clean(dir)}
		case (first == "." || first == "..") && !repeated(at):
			for _, d := range dirs {
				next = append(next, path.Join(d, dir))
			}
		default:
			known = false
			return
		}
		for _, d := range next {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		c, ok := n.(*syntax.CallExpr)
		if !ok {
			return known
		}
		if name, _ := Invocation(c.Args, WordLit); name == "eval" || name == "source" || name == "." {
			known = false
			return false
		}
		if _, unread := UnreadCommand(c); unread {
			// It may be cd: `X=cd; $X /srv`, or the "$@" of a function that
			// is handed `cd /srv`.
			known = false
			return false
		}
		if dir, moved := WrapperDir(c.Args); moved {
			if dir == "" {
				known = false
			} else {
				add(dir, c.Pos())
			}
		}
		switch move, target := DirChange(c); move {
		case Stays, Revisits:
		case MovesTo:
			if !IsLiteral(target) {
				known = false
			} else {
				add(WordLit(target), c.Pos())
			}
		case MovesUnknown:
			known = false
		}
		return known
	})
	if !known {
		return nil, false
	}
	return dirs, true
}

// RepeatedSpans returns a test for whether a position lies in code that may run
// more than once, or later than it is written: a loop or a function body. A
// statement written after such a position can still take effect before it.
func RepeatedSpans(file *syntax.File) func(syntax.Pos) bool {
	var spans [][2]syntax.Pos
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.ForClause, *syntax.WhileClause:
			spans = append(spans, [2]syntax.Pos{x.Pos(), x.End()})
		case *syntax.FuncDecl:
			spans = append(spans, [2]syntax.Pos{x.Body.Pos(), x.Body.End()})
		}
		return true
	})
	return func(p syntax.Pos) bool {
		for _, s := range spans {
			if p.Offset() >= s[0].Offset() && p.Offset() < s[1].Offset() {
				return true
			}
		}
		return false
	}
}

// WrapperDir reports the directory a call's wrappers run it in (`env -C dir`,
// `sudo -D dir`). moved is false when no wrapper changes directory; dir is
// empty when one does but its target is not a literal.
func WrapperDir(args []*syntax.Word) (dir string, moved bool) {
	inv := invoke(args, WordLit)
	switch {
	case inv.unknownDir:
		return "", true
	case len(inv.dirs) > 0:
		return inv.dirs[len(inv.dirs)-1], true
	}
	return "", false
}

// DirMove is how a call changes the shell's working directory.
type DirMove int

const (
	// Stays means the call does not change directory.
	Stays DirMove = iota
	// MovesTo means the call changes to the directory its target word names.
	MovesTo
	// Revisits means the call returns to a directory the shell was already in
	// during this command: popd, and pushd's swap and stack rotations.
	Revisits
	// MovesUnknown means the call changes to a directory not named in it:
	// home, `-`, or zsh's two-operand cd.
	MovesUnknown
)

// DirChange reports how c changes the shell's working directory, and for
// MovesTo the word naming the target. The shell's own wrappers are looked
// through, so `builtin cd /x` counts. A cd behind any other wrapper (`env cd
// /x`, `timeout 5 cd /x`) runs in a child process and moves nothing -- unless
// the command defined a function under the wrapper's name (`env() { "$@"; }`),
// which runs the cd in this shell. Nothing real is written that way, so the
// two are not told apart: the call counts as a move to somewhere unknown.
// `env -C` moves only the command it wraps and is WrapperDir's.
func DirChange(c *syntax.CallExpr) (DirMove, *syntax.Word) {
	inv := invoke(c.Args, WordLit)
	switch name := CommandName(inv.name); name {
	case "cd", "chdir", "pushd", "popd":
		switch {
		case inv.child:
			return MovesUnknown, nil
		case name == "popd":
			return Revisits, nil
		}
		return cdTarget(name, inv.rest)
	}
	return Stays, nil
}

// cdTarget reads the operand of a cd, chdir or pushd.
func cdTarget(name string, args []*syntax.Word) (DirMove, *syntax.Word) {
	var operands []*syntax.Word
	optsEnded := false
	for _, a := range args {
		tok := WordLit(a)
		switch {
		case !optsEnded && tok == "--":
			optsEnded = true
		case !optsEnded && len(tok) > 1 && strings.HasPrefix(tok, "-") && !isStackIndex(tok):
			// -L, -P, -e, -@, and zsh's -q and -s.
		default:
			operands = append(operands, a)
		}
	}
	switch {
	case name == "pushd" && (len(operands) == 0 || isStackIndex(WordLit(operands[0]))):
		return Revisits, nil
	case len(operands) != 1:
		return MovesUnknown, nil
	}
	return MovesTo, operands[0]
}

// isStackIndex reports a pushd stack rotation such as +1 or -0.
func isStackIndex(tok string) bool {
	if len(tok) < 2 || (tok[0] != '+' && tok[0] != '-') {
		return false
	}
	for _, r := range tok[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isEnvAssign reports whether tok is a `NAME=value` prefix of the kind env and
// sudo accept before the command word.
func isEnvAssign(tok string) bool {
	name, _, ok := strings.Cut(tok, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		letter := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		digit := i > 0 && r >= '0' && r <= '9'
		if !letter && !digit {
			return false
		}
	}
	return true
}

// shells are the interpreters that take a script as the argument to -c. A
// command guarded by a rule can sit inside that script -- `bash -c 'rm -rf ~'`
// still removes the home directory -- and it is invisible to a walk of the
// outer tree, where the script is one quoted word.
//
// Only shells whose -c argument is a script in this same language are listed.
// `python -c` and `perl -c` are deliberately absent: their argument is not
// shell, and parsing it as shell would report calls that are not there.
var shells = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "ash": true,
}

// shellFileFlags are the long options of a shell that take the next word.
var shellFileFlags = map[string]bool{"--rcfile": true, "--init-file": true}

// shellOperands reads the options of a shell call, given its words after the
// name: whether a -c or a -s is among them, and the words left where they
// end. Short options may be bundled, and each o or O among them takes the
// next word (`-euo pipefail`), which is stepped over so that it is not taken
// for where the options end.
func shellOperands(rest []*syntax.Word) (script, stdin bool, operands []*syntax.Word) {
	for i := 0; i < len(rest); i++ {
		tok := WordLit(rest[i])
		switch {
		case tok == "--" || tok == "-":
			return script, stdin, rest[i+1:]
		case len(tok) < 2 || (tok[0] != '-' && tok[0] != '+'):
			return script, stdin, rest[i:]
		case shellFileFlags[tok]:
			i++
		case strings.HasPrefix(tok, "--"):
		default:
			script = script || strings.ContainsRune(tok[1:], 'c')
			stdin = stdin || strings.ContainsRune(tok[1:], 's')
			i += strings.Count(tok, "o") + strings.Count(tok, "O")
		}
	}
	return script, stdin, nil
}

// maxEmbedDepth caps how far NestedScripts follows nested shells.
// `bash -c 'bash -c "..."'` is worth reading; a chain deeper than this is not
// something a real command does, and the cap keeps a hostile payload from
// making the hook walk an unbounded tree.
const maxEmbedDepth = 4

// Nested is a script a command hands to another shell to run.
type Nested struct {
	Script string
	// OwnDir means the script runs in a directory of its own choosing rather
	// than the one the command was in: git runs a rebase's exec scripts at
	// the top of the worktree. A script nested inside such a script is
	// OwnDir too.
	OwnDir bool
	// Lossy means expansions were dropped from Script (see NestedScripts), so
	// a word in it may name something other than its text says. A script
	// nested inside a lossy one is lossy too.
	Lossy bool
}

// EmbeddedScripts returns the text of every script NestedScripts finds.
func EmbeddedScripts(file *syntax.File) []string {
	nested := NestedScripts(file)
	out := make([]string, len(nested))
	for i, n := range nested {
		out[i] = n.Script
	}
	return out
}

// NestedScripts returns the commands file runs without writing them where
// they run, each as a script, in the order they appear and following nesting
// to maxEmbedDepth:
//
//   - the argument of a shell's -c, and the --exec / -x scripts of a git
//     rebase;
//   - what the current shell is given as code by eval or trap (see
//     deferredScripts);
//   - the command a function is handed to run (see relayedScripts);
//   - a command or script held in a variable (see heldCommands, heldScripts);
//   - the operands of a program that runs them: xargs, find -exec, env -S
//     (see runnerScripts);
//   - a script fed to a shell on standard input or as a process substitution
//     (see stdinScripts, pipedScripts, substitutedScripts);
//   - a call written with braces in its command word, or one whose arguments
//     are variables a rule could not fill in where it is judged (see
//     bracedCommand, filledCalls).
//
// Callers parse the text themselves. Each script is returned once.
//
// A script is returned only when there is text to read. `bash -c "$CMD"`
// yields nothing unless the command gives CMD a value, and neither does a
// shell fed by a program's output -- the same fail-open the rules already
// take on a word they cannot read. (The rebase guard asks for a rebase with
// any expansion in its arguments.)
//
// A shell script that interpolates a variable (`bash -c "rm -rf $DIR"`) is
// returned with the expansion dropped. That can only remove text, never invent
// a call, and what is left still parses: the caller sees `rm -rf` with no
// target rather than nothing at all. It can change a path, though
// (`/tmp$X/home`), so such a script is marked Lossy.
func NestedScripts(file *syntax.File) []Nested {
	scripts, _ := ReadNested(file)
	return scripts
}

// MaxNestedScripts caps the scripts read out of one command. A hook that
// runs out of time lets its command through, so there has to be a cap, and a
// command past it has to be stopped some other way (see ReadNested).
const MaxNestedScripts = 2000

// maxNestedWalks caps the scripts that are themselves read for the scripts
// they hold. One listed script can be read more than once: beside different
// variables it runs different commands.
const maxNestedWalks = 2 * MaxNestedScripts

// maxNestedBytes caps the text of the scripts that are read that way. Words
// handed to a function that runs them are read from each of the first few to
// the end, so every level of nesting can repeat most of a long command.
const maxNestedBytes = 4 << 20

// ReadNested is NestedScripts with its limits shown: complete is false when
// part of what the command runs went unread. There were more scripts than
// MaxNestedScripts, they nested deeper than maxEmbedDepth, or one was built
// in a way that is not followed (see values.cut). Such a command cannot be
// called safe on the scripts that were read.
func ReadNested(file *syntax.File) (scripts []Nested, complete bool) {
	n := nesting{listed: map[Nested]bool{}}
	n.walk(file, maxEmbedDepth, Nested{}, scope{vals: values{cut: &n.cut}})
	return n.out, !n.cut
}

// scope is what a script inherits from the scripts around it: the functions
// they define that run their arguments, those that run their standard input
// (see stdinReaders), and the values they give variables. A function is as
// callable from an eval or a trap as from the script that defines it, and
// bash can export it to a nested shell; a variable's value is handed down the
// same ways.
type scope struct {
	relays  map[string]relay
	readers map[string]bool
	vals    values
}

// nesting collects the scripts of one command. Each is listed once: a script
// handed to a function that runs its arguments is read from every word it
// could start at, and those readings repeat at every level they nest.
type nesting struct {
	out    []Nested
	listed map[Nested]bool
	// walks counts the scripts read for the scripts they hold, and bytes
	// their text.
	walks int
	bytes int
	// cut means part of what the command runs is not in out (see ReadNested).
	// The reading goes on past one, so that out still holds what can be
	// read: a script a rule blocks outright is worth more than the ask a cut
	// comes to.
	cut bool
	// spent means a cap on the whole command was reached, which ends the
	// reading.
	spent bool
}

// walk adds the scripts of file, itself a script with the properties of in,
// that sits inside the scripts outer describes. depth is how many levels of
// scripts may still be listed; a script found with none left is a cut.
func (n *nesting) walk(file *syntax.File, depth int, in Nested, outer scope) {
	if file == nil || n.spent {
		return
	}
	decls := funcDecls(file, maxEmbedDepth)
	funcs := make(map[string]bool, len(decls))
	for _, d := range decls {
		funcs[d.Name.Value] = true
	}
	relays, settled := relayFuncs(decls, outer.relays)
	n.cut = n.cut || !settled
	here := scope{relays: relays, readers: stdinReaders(decls, outer.readers)}
	for name := range here.relays {
		funcs[name] = true
	}
	here.vals = knownValues(file, outer.vals, funcs)

	// A script is listed once for the whole command, and read once for each
	// script it is found in: what it runs depends on the functions and values
	// around it, and how far it is followed on the depth left.
	readHere := map[Nested]bool{}
	add := func(found Nested) {
		found.OwnDir = found.OwnDir || in.OwnDir
		found.Lossy = found.Lossy || in.Lossy
		if strings.TrimSpace(found.Script) == "" || readHere[found] || n.spent {
			return
		}
		readHere[found] = true
		if depth <= 0 {
			n.cut = true
			return
		}
		if n.walks >= maxNestedWalks || n.bytes+len(found.Script) > maxNestedBytes ||
			(!n.listed[found] && len(n.out) >= MaxNestedScripts) {
			n.cut, n.spent = true, true
			return
		}
		if !n.listed[found] {
			n.listed[found] = true
			n.out = append(n.out, found)
		}
		n.bytes += len(found.Script)
		if inner, ok := Parse(found.Script).File(); ok {
			n.walks++
			n.walk(inner, depth-1, Nested{OwnDir: found.OwnDir, Lossy: found.Lossy}, here)
		}
	}
	addAll := func(found []Nested) {
		for _, f := range found {
			add(f)
		}
	}
	// The census is taken only for the few commands that need a word pinned.
	var census *Census
	pin := func(w *syntax.Word) (string, bool) {
		if census == nil {
			taken := TakeCensus(file)
			census = &taken
		}
		return census.WordText(w)
	}
	syntax.Walk(file, func(node syntax.Node) bool {
		// With no depth left the scripts are only looked for, and one is
		// enough.
		if n.spent || (depth <= 0 && n.cut) {
			return false
		}
		switch x := node.(type) {
		case *syntax.Stmt:
			addAll(stdinScripts(x, here))
		case *syntax.BinaryCmd:
			addAll(pipedScripts(x, here))
		case *syntax.CallExpr:
			addAll(bracedCommand(x, here.vals))
			addAll(codeScripts(x))
			addAll(heldScripts(x, here.vals))
			addAll(heldCommands(x, here.vals))
			addAll(relayedScripts(x, here.relays, here.vals))
			addAll(runnerScripts(x, pin, here.vals))
			addAll(substitutedScripts(x, here.vals))
			if depth < maxEmbedDepth || isFind(x) {
				addAll(filledCalls(x, here.vals))
			}
			for _, script := range rebaseExecScripts(x) {
				add(Nested{Script: script, OwnDir: true})
			}
		}
		return true
	})
}

// signalSpec matches a trap operand that names a signal or resets one: EXIT,
// SIGINT, 0, 15, RTMIN+1, `-`. Such a word runs nothing a guard looks for.
var signalSpec = regexp.MustCompile(`^(-|\d+|[A-Z][A-Z0-9]*([+-]\d+)?)$`)

// deferredScripts returns the scripts c hands to the current shell to run as
// code: the words of an eval, which the shell joins with spaces, and the
// action of a trap. They run in this shell rather than a nested one, which
// only makes the caller's reading stricter: variables the script reads stay
// unresolved.
//
// For trap, every operand that is not a signal name is taken as an action.
// Only the first can be one, but an expansion before it (`trap $OPTS 'cmd'
// EXIT`) may expand to nothing, and a signal name parsed as a script is a
// call no guard matches. `trap -p` and `trap -l` only print.
func deferredScripts(c *syntax.CallExpr) []Nested {
	name, rest := Invocation(c.Args, WordLit)
	switch CommandName(name) {
	case "eval":
		var parts []string
		lossy := false
		for i, w := range rest {
			if i == 0 && IsLiteral(w) && WordLit(w) == "--" {
				continue
			}
			parts = append(parts, scriptText(w))
			lossy = lossy || !IsLiteral(w)
		}
		return []Nested{{Script: strings.TrimSpace(strings.Join(parts, " ")), Lossy: lossy}}
	case "trap":
		var out []Nested
		for _, w := range rest {
			text := scriptText(w)
			if IsLiteral(w) && (text == "-p" || text == "-l" || text == "-lp" || text == "-pl") {
				return nil
			}
			if text == "--" || signalSpec.MatchString(text) {
				continue
			}
			out = append(out, Nested{Script: text, Lossy: !IsLiteral(w)})
		}
		return out
	}
	return nil
}

// scriptText renders a word that is about to be re-parsed as shell. It is
// WordLit except inside double quotes, where the backslash escapes the shell
// resolves -- \$ \` \" \\ and a line continuation -- are resolved here too.
//
// WordLit leaves them in place, which is right for the rules that match a word
// against a name but wrong for text that is handed to another parser: the outer
// shell strips those escapes before the inner shell ever sees them, so
// `bash -c "sh -c \"rm -rf ~\""` would otherwise re-parse as a script whose
// quoting no longer balances. Keeping this separate from WordLit is deliberate:
// unescaping there would change what every rule matches on.
func scriptText(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			sb.WriteString(LitText(x))
		case *syntax.SglQuoted:
			sb.WriteString(SglText(x))
		case *syntax.DblQuoted:
			for _, dp := range x.Parts {
				if lit, ok := dp.(*syntax.Lit); ok {
					writeDblQuoted(&sb, lit.Value)
				}
			}
		}
	}
	return sb.String()
}

// writeDblQuoted writes s with the escapes a double-quoted string resolves. A
// backslash before anything else is literal and is kept.
func writeDblQuoted(sb *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			sb.WriteByte(s[i])
			continue
		}
		switch next := s[i+1]; next {
		case '$', '`', '"', '\\':
			sb.WriteByte(next)
			i++
		case '\n':
			// A line continuation: both bytes vanish.
			i++
		default:
			sb.WriteByte(s[i])
		}
	}
}

// ScriptWord returns the word c passes to a shell as the script of -c: the
// first word after the options, wherever among them the -c is. Short flags
// may be bundled, so `sh -ec 'cmd'` and `bash -euo pipefail -c 'cmd'` are
// recognised as well as a bare -c (see shellOperands).
//
// Without a -c that word is a script *file*, which is not something this
// reads.
//
// Rules that inspect every argument of a call use this to leave the script word
// out: it is a program, not an operand, and reading it as one describes
// something the command does not do -- `sh -c 'cat .env'` would report a file
// named "cat .env". The script is checked on its own terms instead, as a
// derived request (see hook.Request.Embedded).
func ScriptWord(c *syntax.CallExpr) (*syntax.Word, bool) {
	name, rest := Invocation(c.Args, WordLit)
	if !shells[CommandName(name)] {
		return nil, false
	}
	script, _, operands := shellOperands(rest)
	if !script || len(operands) == 0 {
		return nil, false
	}
	return operands[0], true
}

// FirstCall walks the whole tree and returns the first CallExpr for which match
// yields true, so a command nested in a pipeline, subshell, command
// substitution, or && / || chain is still found.
func FirstCall[T any](file *syntax.File, match func(*syntax.CallExpr) (T, bool)) (T, bool) {
	var found T
	hit := false
	syntax.Walk(file, func(n syntax.Node) bool {
		if hit {
			return false
		}
		if call, ok := n.(*syntax.CallExpr); ok {
			if v, ok := match(call); ok {
				found, hit = v, true
				return false
			}
		}
		return true
	})
	return found, hit
}
