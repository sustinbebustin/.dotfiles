package shellast

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// This file reads the commands a command runs without writing them where
// they run: one held in a variable (`G=git; $G push`), one handed to a
// program that runs its operands (xargs, find -exec), one fed to a shell on
// its standard input. Each is returned as a script for NestedScripts, so
// every rule judges it as it would the command written out.

// values are the texts a command is seen to give its variables, by name. The
// numbered names are a function's arguments, `@` and `*` all of them: what
// its calls, or a `set --`, hand it. An array's elements are also kept one by
// one, under its name followed by elemKey.
//
// They say what a variable may hold, not what it holds at any one point, and
// a value from outside the command (the environment, a command substitution,
// read) is not among them. Their only use is to have more text judged.
type values struct {
	texts map[string][]string
	// long are the names given more than is kept: a text past maxValueLen,
	// or more than maxValues of them.
	long map[string]bool
	// cut is set when something that runs is built from a name in long, or
	// in some other way this file does not follow: what runs is then not
	// among the scripts returned (see ReadNested).
	cut *bool
	// again means the code being read can run more than once, or at another
	// time than its place in the command says: a loop's, a function's, a
	// trap's. A value built there on the variable's own is not worked out
	// (see selfBuilt).
	again bool
}

// anyName stands in values.long for every name: the command assigns a
// variable whose name it computes (`printf -v "$n"`, `declare "$n=git"`).
const anyName = "\x00any"

const (
	// maxValues caps the texts kept for one variable.
	maxValues = 32
	// maxReadings caps the texts one word, or one run of words, is read as.
	// It is the larger: a loop over twenty names that fills one word from
	// two variables is an ordinary command.
	maxReadings = 128
	// maxValueLen caps the length of one such text. Values built from each
	// other double in a few bytes of command (`X="$X $X"`).
	maxValueLen = 8 << 10
	// elemKey follows an array's name in the key its elements are kept under.
	elemKey = "[]"
)

// positional matches an expansion of a function's arguments left in a text.
var positional = regexp.MustCompile(`\$\{?[0-9@*]`)

// refersBack reports a text that would be filled in with itself: one that
// still holds an expansion of name, or, for an argument, of any argument.
// (`try "$@"` hands try the arguments its caller got, which are already
// among the values of `@` when the command shows them.)
func refersBack(name, text string) bool {
	name = strings.TrimSuffix(name, elemKey)
	if !validName(name) {
		return positional.MatchString(text)
	}
	for _, ref := range []string{"$" + name, "${" + name} {
		for rest := text; ; {
			_, after, found := strings.Cut(rest, ref)
			if !found {
				break
			}
			// The name ends here, and is not the start of a longer one.
			if after == "" || !validName("_"+after[:1]) {
				return true
			}
			rest = after
		}
	}
	return false
}

func (v values) add(name, text string) {
	switch {
	case slices.Contains(v.texts[name], text) || refersBack(name, text):
	case len(text) > maxValueLen || len(v.texts[name]) >= maxValues:
		v.long[name] = true
	default:
		v.texts[name] = append(v.texts[name], text)
	}
}

// addWord gives name the texts w may come to: its quoting resolved, the
// variables already given a value filled in, and every other expansion left
// as it is written. `M=/srv/x; GIT="git -C $M"` holds `git -C /srv/x`, which
// reads like the command it becomes when $GIT is run.
func (v values) addWord(name string, w *syntax.Word) {
	rs, over := v.read(w, true)
	if over {
		v.long[name] = true
	}
	for _, r := range rs {
		v.add(name, r.text)
	}
}

// spill records that something that runs was not read in full.
func (v values) spill() {
	if v.cut != nil {
		*v.cut = true
	}
}

// knownValues returns known and the values file gives its variables (see
// collect). funcs are the functions the command defines.
func knownValues(file *syntax.File, known values, funcs map[string]bool) values {
	vals := values{texts: maps.Clone(known.texts), long: maps.Clone(known.long), cut: known.cut}
	if vals.texts == nil {
		vals.texts = map[string][]string{}
	}
	if vals.long == nil {
		vals.long = map[string]bool{}
	}
	vals.collect(file, funcs, maxEmbedDepth)
	return vals
}

// collect adds the values node gives its variables: assignments, the items
// of a for loop, a default assigned in an expansion (`${G:=git}`), printf -v,
// the words handed to a function the command defines or to `set --`, and the
// same inside the text of an eval or a trap, which run in this shell.
func (v values) collect(node syntax.Node, funcs map[string]bool, depth int) {
	syntax.Walk(node, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl, *syntax.WhileClause, *syntax.ForClause:
			if !v.again {
				inner := v
				inner.again = true
				inner.collect(x, funcs, depth)
				return false
			}
		case *syntax.DeclClause:
			v.declare(x)
		case *syntax.Assign:
			v.assign(x)
		case *syntax.WordIter:
			if x.Name != nil {
				for _, item := range x.Items {
					v.addWord(x.Name.Value, item)
				}
			}
		case *syntax.ParamExp:
			if x.Param != nil && x.Exp != nil &&
				(x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull) {
				v.addWord(x.Param.Value, x.Exp.Word)
			}
		case *syntax.CallExpr:
			v.call(x, funcs, depth)
		}
		return true
	})
}

// declare reads the flags of a declaration. A nameref reads another
// variable under its own name, and a word that computes the name it assigns
// (`export "$k=$v"`) could assign any: neither is followed.
func (v values) declare(d *syntax.DeclClause) {
	ref := d.Variant != nil && d.Variant.Value == "nameref"
	for _, a := range d.Args {
		if !a.Naked || a.Value == nil {
			continue
		}
		switch tok := WordLit(a.Value); {
		case !IsLiteral(a.Value):
			v.long[anyName] = true
		case strings.HasPrefix(tok, "-") && strings.Contains(tok, "n"):
			ref = true
		}
	}
	if !ref {
		return
	}
	for _, a := range d.Args {
		if a.Name != nil {
			v.long[a.Name.Value] = true
		}
	}
}

// mentions reports an expansion of the variable name under node.
func mentions(node syntax.Node, name string) bool {
	found := false
	syntax.Walk(node, func(n syntax.Node) bool {
		if pe, ok := n.(*syntax.ParamExp); ok && pe.Param != nil && pe.Param.Value == name {
			found = true
		}
		return !found
	})
	return found
}

// selfBuilt records that name is given a value built on its own (`C="$C
// $a"`, `C+=x`) in code that can run again. Each run adds to it, so the
// texts kept for it are not all it comes to.
func (v values) selfBuilt(name string, appends bool, from syntax.Node) {
	if v.again && (appends || mentions(from, name)) {
		v.long[name], v.long[name+elemKey] = true, true
	}
}

func (v values) assign(x *syntax.Assign) {
	if x.Name == nil {
		return
	}
	name := x.Name.Value
	v.selfBuilt(name, x.Append, x)
	switch {
	case x.Array != nil:
		var elems []string
		for _, e := range x.Array.Elems {
			if e.Value == nil {
				continue
			}
			rs, over := v.read(e.Value, true)
			if over {
				v.long[name], v.long[name+elemKey] = true, true
			}
			for _, r := range rs {
				v.add(name+elemKey, r.text)
			}
			elems = append(elems, rs[0].text)
		}
		joined := strings.Join(elems, " ")
		if x.Append {
			v.appendTo(name, []string{joined}, " ")
			return
		}
		// All of it, as zsh reads the bare name, and the first, as bash does.
		v.add(name, joined)
		if len(elems) > 0 {
			v.add(name, elems[0])
		}
	case x.Naked:
	default:
		rs, over := v.read(x.Value, true)
		if over {
			v.long[name], v.long[name+elemKey] = true, true
		}
		texts := make([]string, len(rs))
		for i, r := range rs {
			texts[i] = r.text
		}
		switch {
		case x.Index != nil:
			for _, t := range texts {
				v.add(name+elemKey, t)
				v.add(name, t)
			}
		case x.Append:
			v.appendTo(name, texts, "")
		default:
			for _, t := range texts {
				v.add(name, t)
			}
		}
	}
}

// appendTo gives name each of texts after each text it already has. More of
// them than are kept, or longer, are not put together at all.
func (v values) appendTo(name string, texts []string, sep string) {
	had := slices.Clone(v.texts[name])
	if v.long[name] || len(had)*len(texts) > maxValues {
		v.long[name] = true
		return
	}
	for _, t := range texts {
		if len(had) == 0 {
			v.add(name, t)
		}
		for _, h := range had {
			if len(h)+len(sep)+len(t) > maxValueLen {
				v.long[name] = true
				continue
			}
			v.add(name, h+sep+t)
		}
	}
}

func (v values) call(c *syntax.CallExpr, funcs map[string]bool, depth int) {
	name, rest := Invocation(c.Args, WordLit)
	switch base := CommandName(name); {
	case base == "eval" || base == "trap":
		if depth <= 0 {
			return
		}
		// A trap runs whenever its signal comes.
		inner := v
		inner.again = v.again || base == "trap"
		for _, s := range deferredScripts(c) {
			if file, ok := Parse(s.Script).File(); ok {
				inner.collect(file, funcs, depth-1)
			}
		}
		return
	case base == "printf":
		v.printedInto(rest)
		return
	case base == "print":
		v.printInto(rest)
		return
	case name == "set":
		if len(rest) == 0 || !IsLiteral(rest[0]) || WordLit(rest[0]) != "--" {
			return
		}
		rest = rest[1:]
	case !funcs[name]:
		return
	}
	for i, w := range rest {
		v.addWord(strconv.Itoa(i+1), w)
	}
	// All of them together: a plain word as it is written, quotes and all,
	// and any other as it reads.
	rows, over := v.each(rest, true)
	if over {
		v.long["@"], v.long["*"] = true, true
	}
	for _, row := range rows {
		for i, w := range rest {
			if IsLiteral(w) {
				row.texts[i] = wordSource(w)
			}
		}
		all := strings.Join(row.texts, " ")
		v.add("@", all)
		v.add("*", all)
	}
}

// printedInto records the text of a `printf -v name format args`. The name
// may be attached (`-vname`), and a `--` may follow it.
func (v values) printedInto(args []*syntax.Word) {
	if len(args) == 0 || !IsLiteral(args[0]) {
		return
	}
	name, into := strings.CutPrefix(WordLit(args[0]), "-v")
	if !into {
		return
	}
	args = args[1:]
	if name == "" {
		if len(args) == 0 {
			return
		}
		if !IsLiteral(args[0]) {
			v.long[anyName] = true
			return
		}
		name, args = WordLit(args[0]), args[1:]
	}
	if len(args) > 0 && IsLiteral(args[0]) && WordLit(args[0]) == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return
	}
	for _, w := range args {
		v.selfBuilt(name, false, w)
	}
	rows, over := v.each(args, true)
	if over {
		v.long[name] = true
	}
	for _, row := range rows {
		text, ok := printfText(row.texts[0], row.texts[1:])
		if !ok {
			v.long[name] = true
			continue
		}
		v.add(name, text)
	}
}

// printInto marks the variable a zsh `print -v name` writes to. What print
// makes of its words is not worked out, so the name has no text kept.
func (v values) printInto(args []*syntax.Word) {
	for i, w := range args {
		tok := WordLit(w)
		if !IsLiteral(w) || len(tok) < 2 || tok[0] != '-' || tok == "--" {
			return
		}
		if !strings.Contains(tok, "v") {
			continue
		}
		if i+1 < len(args) && IsLiteral(args[i+1]) {
			v.long[WordLit(args[i+1])] = true
		} else {
			v.long[anyName] = true
		}
		return
	}
}

// partSource returns p as it is written in the command.
func partSource(p syntax.WordPart) string {
	return wordSource(&syntax.Word{Parts: []syntax.WordPart{p}})
}

// param returns the texts pe may expand to: those of the variable it reads
// (`$G`, `${G}`, `${c[@]}`), of the array element it reads (`${a[0]}`), or
// of a default it supplies (`${G:-git}`). long means not all of them are
// kept. ok is false for an expansion that does more to the value than read
// it.
func (v values) param(pe *syntax.ParamExp) (texts []string, long, ok bool) {
	if pe.Param == nil || pe.Excl || pe.Length || pe.Width || pe.Slice != nil || pe.Repl != nil || pe.Names != 0 {
		return nil, false, false
	}
	name := pe.Param.Value
	if pe.Index != nil {
		all, isWord := pe.Index.(*syntax.Word)
		if !isWord || !IsLiteral(all) || (WordLit(all) != "@" && WordLit(all) != "*") {
			name += elemKey
		}
	}
	texts, long = v.texts[name], v.long[name] || v.long[anyName]
	if pe.Exp == nil {
		return texts, long, true
	}
	if trim, isTrim := trimOps[pe.Exp.Op]; isTrim {
		// The shell trims each element of an array or argument list, not the
		// joined text kept for it, so only a plain variable is worked out.
		elems := pe.Param.Value + elemKey
		if pe.Index != nil || !validName(pe.Param.Value) || len(v.texts[elems]) > 0 || v.long[elems] {
			return nil, false, false
		}
		trimmed, ok := trimAll(texts, pe.Exp.Word, trim)
		return trimmed, long, ok
	}
	supplied := []reading{{}}
	if pe.Exp.Word != nil {
		var over bool
		supplied, over = v.read(pe.Exp.Word, true)
		long = long || over
	}
	switch pe.Exp.Op {
	case syntax.DefaultUnset, syntax.DefaultUnsetOrNull, syntax.AssignUnset, syntax.AssignUnsetOrNull:
		texts = slices.Clone(texts)
	case syntax.AlternateUnset, syntax.AlternateUnsetOrNull:
		texts = nil
	default:
		return nil, false, false
	}
	for _, s := range supplied {
		texts = append(texts, s.text)
	}
	return texts, long, true
}

// trim is one of the four expansions that remove a match of a pattern from
// the start or end of a value: `${p#pat}`, `${p##pat}`, `${p%pat}`, `${p%%pat}`.
type trim struct {
	suffix  bool
	longest bool
}

var trimOps = map[syntax.ParExpOperator]trim{
	syntax.RemSmallPrefix: {},
	syntax.RemLargePrefix: {longest: true},
	syntax.RemSmallSuffix: {suffix: true},
	syntax.RemLargeSuffix: {suffix: true, longest: true},
}

// maxTrimmedLen caps the value a trim is worked out on: every cut point is
// tried against the pattern, which is quadratic in the value's length.
const maxTrimmedLen = 256

// unexpandedChars mark a kept value that is not the text the shell holds: an
// expansion with no known value stays as it is written (`$Q`, `$(cmd)`), and
// a loop item's glob or brace list is expanded only when the loop runs.
const unexpandedChars = "$`*?[]{}~\\"

// trimAll applies t with the pattern word pat to each of texts. ok is false
// when the result is not certain: see trimPattern for the patterns read, a
// value that holds unexpandedChars, and a value past maxTrimmedLen or outside
// ASCII, where a cut could fall inside a character the shell's locale reads
// differently.
func trimAll(texts []string, pat *syntax.Word, t trim) (out []string, ok bool) {
	re, ok := trimPattern(pat)
	if !ok {
		return nil, false
	}
	out = make([]string, 0, len(texts))
	for _, text := range texts {
		if len(text) > maxTrimmedLen || !isASCII(text) || strings.ContainsAny(text, unexpandedChars) {
			return nil, false
		}
		out = append(out, t.apply(text, re))
	}
	return out, true
}

// apply removes from text the shortest or longest match of re at its start or
// end, or nothing when none matches, as the shell does.
func (t trim) apply(text string, re *regexp.Regexp) string {
	cuts := make([]int, len(text)+1)
	for i := range cuts {
		cuts[i] = i
	}
	// The shortest prefix and the longest suffix are found from the start,
	// the others from the end.
	if t.longest != t.suffix {
		slices.Reverse(cuts)
	}
	for _, i := range cuts {
		if t.suffix && re.MatchString(text[i:]) {
			return text[:i]
		}
		if !t.suffix && re.MatchString(text[:i]) {
			return text[i:]
		}
	}
	return text
}

// trimPattern compiles a trim's pattern word into a regexp that matches the
// whole of what the pattern matches. Only a word of plain unquoted ASCII text
// is read, with `*` and `?` as its sole glob characters: quoting changes which
// characters are glob characters, a bracket expression and zsh's extended
// glob read differently in each shell, a leading ~ is the home directory, and
// an expansion has no text here. A missing word is the empty pattern.
func trimPattern(w *syntax.Word) (*regexp.Regexp, bool) {
	var sb strings.Builder
	sb.WriteString(`^(?s:`)
	if w != nil {
		for _, p := range w.Parts {
			lit, isLit := p.(*syntax.Lit)
			if !isLit || !isASCII(lit.Value) || strings.ContainsAny(lit.Value, "\\[]()|<>^~#!@+'\"`${}") {
				return nil, false
			}
			for _, r := range lit.Value {
				switch r {
				case '*':
					sb.WriteString(`.*`)
				case '?':
					sb.WriteString(`.`)
				default:
					sb.WriteString(regexp.QuoteMeta(string(r)))
				}
			}
		}
	}
	sb.WriteString(`)$`)
	re, err := regexp.Compile(sb.String())
	return re, err == nil
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII })
}

// reading is one text a word may come to once its variables are filled in.
type reading struct {
	text string
	// filled means a variable's value went into text.
	filled bool
	// lossy means an expansion with no known value was dropped from it.
	lossy bool
}

// quoting is how the literal text of a word's parts is to be read.
type quoting int

const (
	unquoted quoting = iota
	doubleQuoted
	// inHeredoc is the body of a heredoc the shell expands.
	inHeredoc
	// asWritten is the body of a heredoc whose delimiter is quoted.
	asWritten
)

// reader builds the readings of a word, part by part.
type reader struct {
	vals values
	// keep leaves an expansion with no known value as it is written; without
	// it the expansion is dropped and the reading is lossy.
	keep bool
	out  []reading
	// over means the readings are not all there: one grew past maxValueLen,
	// there were more than maxReadings, or a variable read is in values.long.
	over bool
	// bare is the name of the `$name` the readings end in, kept as written.
	// Text that follows it would read as more of the name.
	bare string
}

// closeName puts braces on the `$name` the readings end in, so that text
// added next does not read as more of the name.
func (r *reader) closeName() {
	if r.bare == "" {
		return
	}
	for i := range r.out {
		r.out[i].text = strings.TrimSuffix(r.out[i].text, "$"+r.bare) + "${" + r.bare + "}"
	}
	r.bare = ""
}

// read returns what w may come to, with each expansion the command gives a
// value (see param) replaced by that value. There is always at least one
// reading. over means they are not all there, and nothing built from them
// can be taken for all that w comes to.
func (v values) read(w *syntax.Word, keep bool) (out []reading, over bool) {
	if w == nil {
		return []reading{{}}, false
	}
	return v.readParts(w.Parts, unquoted, keep)
}

func (v values) readParts(parts []syntax.WordPart, q quoting, keep bool) (out []reading, over bool) {
	r := reader{vals: v, keep: keep, out: []reading{{}}}
	r.parts(parts, q)
	return r.out, r.over
}

// judged is read for a word that is about to run: readings that are not all
// there are recorded as a cut (see values.cut).
func (v values) judged(w *syntax.Word, keep bool) []reading {
	out, over := v.read(w, keep)
	if over {
		v.spill()
	}
	return out
}

func (r *reader) lit(s string) {
	if s == "" {
		return
	}
	if validName("_" + s[:1]) {
		r.closeName()
	}
	r.bare = ""
	for i := range r.out {
		r.out[i].text += s
		r.over = r.over || len(r.out[i].text) > maxValueLen
	}
}

func (r *reader) literal(x *syntax.Lit, q quoting) {
	var sb strings.Builder
	switch q {
	case unquoted:
		sb.WriteString(LitText(x))
	case doubleQuoted:
		writeDblQuoted(&sb, x.Value)
	case inHeredoc:
		writeHeredoc(&sb, x.Value)
	case asWritten:
		sb.WriteString(x.Value)
	}
	r.lit(sb.String())
}

// unknown handles an expansion with no known value.
func (r *reader) unknown(p syntax.WordPart) {
	if !r.keep {
		for i := range r.out {
			r.out[i].lossy = true
		}
		return
	}
	r.lit(partSource(p))
	if pe, ok := p.(*syntax.ParamExp); ok && pe.Short && pe.Param != nil && validName(pe.Param.Value) {
		r.bare = pe.Param.Value
	}
}

func (r *reader) fill(texts []string) {
	r.closeName()
	next := make([]reading, 0, len(r.out)*len(texts))
	for _, o := range r.out {
		for _, t := range texts {
			if len(next) >= maxReadings {
				r.over = true
				break
			}
			next = append(next, reading{text: o.text + t, filled: true, lossy: o.lossy})
			r.over = r.over || len(o.text)+len(t) > maxValueLen
		}
	}
	r.out = next
}

// zshSubscript matches the subscript zsh reads after a bare `$name`.
var zshSubscript = regexp.MustCompile(`^\[[^\]]*\]`)

func (r *reader) parts(parts []syntax.WordPart, q quoting) {
	for i := 0; i < len(parts) && !r.over; i++ {
		switch x := parts[i].(type) {
		case *syntax.Lit:
			r.literal(x, q)
		case *syntax.SglQuoted:
			r.lit(SglText(x))
		case *syntax.DblQuoted:
			r.parts(x.Parts, doubleQuoted)
		case *syntax.ParamExp:
			texts, long, ok := r.vals.param(x)
			// zsh reads `$a[1]` as an element of a; bash-mode parsing leaves
			// the subscript behind as text.
			if ok && x.Short && x.Param != nil && i+1 < len(parts) {
				elems := x.Param.Value + elemKey
				next, isLit := parts[i+1].(*syntax.Lit)
				if isLit && (len(r.vals.texts[elems]) > 0 || r.vals.long[elems]) {
					if sub := zshSubscript.FindString(next.Value); sub != "" {
						texts, long = r.vals.texts[elems], r.vals.long[elems]
						r.over = r.over || long
						r.fill(texts)
						r.literal(&syntax.Lit{Value: next.Value[len(sub):]}, q)
						i++
						continue
					}
				}
			}
			// A value the command gives, changed in a way that is not
			// followed (`${G,,}`, `${!x}`, `${G/a/b}`): what it comes to is
			// one more reading that is not there.
			// The arguments are left out: every word a function is handed
			// is read as a command already (see handedScripts).
			changed := !ok && r.keep && x.Param != nil && validName(x.Param.Value) &&
				(len(r.vals.texts[x.Param.Value]) > 0 || r.vals.long[x.Param.Value])
			r.over = r.over || long || changed
			if !ok || len(texts) == 0 {
				r.unknown(x)
				continue
			}
			r.fill(texts)
		default:
			r.unknown(x)
		}
	}
}

// row is one way a run of words may read: the text of each, in order.
type row struct {
	texts  []string
	filled bool
	lossy  bool
}

// each returns the ways words may read together, every word read as read
// reads it.
func (v values) each(words []*syntax.Word, keep bool) (rows []row, over bool) {
	rows = []row{{}}
	for _, w := range words {
		rs, wordOver := v.read(w, keep)
		over = over || wordOver
		if len(rs) > 1 && len(rows) >= maxReadings {
			// No room for another way to read: the first stands for them.
			over = true
			rs = rs[:1]
		}
		if len(rs) == 1 {
			// The common case, kept linear in the number of words: each row
			// owns its texts, so they grow in place.
			for i := range rows {
				rows[i].texts = append(rows[i].texts, rs[0].text)
				rows[i].filled = rows[i].filled || rs[0].filled
				rows[i].lossy = rows[i].lossy || rs[0].lossy
			}
			continue
		}
		next := make([]row, 0, len(rows)*len(rs))
		for _, have := range rows {
			for _, r := range rs {
				if len(next) >= maxReadings {
					over = true
					break
				}
				next = append(next, row{
					texts:  append(slices.Clone(have.texts), r.text),
					filled: have.filled || r.filled,
					lossy:  have.lossy || r.lossy,
				})
			}
		}
		rows = next
	}
	return rows, over
}

// judgedEach is each for words that are about to run as code (see judged):
// an expansion with no known value is dropped from them.
func (v values) judgedEach(words []*syntax.Word) []row {
	rows, over := v.each(words, false)
	rows, fit := within(rows)
	if over || !fit {
		v.spill()
	}
	return rows
}

// within returns the first of rows whose texts come to no more than
// maxHeldBytes together. fit is false when some were left out.
func within(rows []row) (kept []row, fit bool) {
	room := maxHeldBytes
	for i, r := range rows {
		for _, t := range r.texts {
			room -= len(t) + 1
		}
		if room < 0 {
			return rows[:i], false
		}
	}
	return rows, true
}

// heldCommands returns the commands c runs when its command word is built
// from a variable the command gives a value: `G=gh; $G api -X DELETE ...`
// runs gh. The value is followed by the call's remaining words, as they are
// written and again with their own values filled in (see heldTails). A value
// the command splits on its own IFS is returned split.
func heldCommands(c *syntax.CallExpr, vals values) []Nested {
	w, ok := UnreadCommand(c)
	if !ok {
		return nil
	}
	// Whether the tails are all there is left to filledCalls, which reads
	// each script returned here in its turn.
	tails, _ := heldTails(c.Args[slices.Index(c.Args, w)+1:], vals)
	var out []Nested
	room := maxHeldBytes
	list := func(command string) {
		for _, tail := range tails {
			if room -= len(command) + len(tail); room < 0 {
				vals.spill()
				return
			}
			out = append(out, Nested{Script: strings.TrimSpace(command + tail)})
		}
	}
	for _, r := range vals.judged(w, true) {
		if !r.filled {
			continue
		}
		list(r.text)
		for _, ifs := range vals.texts["IFS"] {
			split := strings.Map(func(ch rune) rune {
				if strings.ContainsRune(ifs, ch) {
					return ' '
				}
				return ch
			}, r.text)
			if split != r.text {
				list(split)
			}
		}
	}
	return out
}

// heldTails returns the ways the words after a command word may read, each
// with a leading space: as they are written, and with the variables the
// command gives a value filled in (`set -- rm -rf /srv/x; $1 $2 $3`). A
// filled word that was quoted stays one word.
//
// The first is always the words as written. over means the filled readings
// are not all there: there were more than are kept, or one was longer.
func heldTails(words []*syntax.Word, vals values) (tails []string, over bool) {
	var written strings.Builder
	for _, w := range words {
		written.WriteString(" ")
		written.WriteString(wordSource(w))
	}
	tails = []string{written.String()}
	if allLiteral(words) {
		return tails, false
	}
	rows, over := vals.each(words, true)
	rows, fit := within(rows)
	over = over || !fit
	for _, row := range rows {
		if !row.filled {
			continue
		}
		size := 0
		for _, t := range row.texts {
			size += len(t) + 1
		}
		if size > maxHeldBytes/maxValues {
			over = true
			continue
		}
		var sb strings.Builder
		for i, w := range words {
			sb.WriteString(" ")
			switch {
			case IsLiteral(w):
				sb.WriteString(wordSource(w))
			case isQuoted(w):
				sb.WriteString(shellQuote(row.texts[i]))
			default:
				sb.WriteString(row.texts[i])
			}
		}
		if tail := sb.String(); !slices.Contains(tails, tail) {
			tails = append(tails, tail)
		}
	}
	return tails, over
}

// maxHeldBytes caps the text of the scripts one call is read as with its
// variables filled in: every value of the command word, split and unsplit,
// beside every reading of the words after it.
const maxHeldBytes = 1 << 20

// filledCalls returns c with the values the command gives the variables
// among its arguments written in: `rm $F /srv/x` as `rm -r /srv/x`.
//
// A rule fills in a call it is shown beside the assignments. A call inside a
// script judged on its own has lost them (`F=-r; ls | xargs rm $F /srv/x`),
// and a find is judged on arguments read as text (see FindRemoves), so those
// are the calls this is for. Readings that are not all there are a cut.
func filledCalls(c *syntax.CallExpr, vals values) []Nested {
	if len(c.Args) < 2 || !IsLiteral(c.Args[0]) {
		return nil
	}
	tails, over := heldTails(c.Args, vals)
	if over {
		vals.spill()
	}
	out := make([]Nested, 0, len(tails)-1)
	for _, tail := range tails[1:] {
		out = append(out, Nested{Script: strings.TrimSpace(tail)})
	}
	return out
}

// heldScripts returns the scripts c hands a shell as code built from
// variables the command gives a value: `cmd="git push"; eval "$cmd"`, `bash
// -c "$cmd"`, `trap "$cmd" EXIT`. codeScripts reads the same words with their
// expansions dropped; only a reading that a value went into is returned here.
func heldScripts(c *syntax.CallExpr, vals values) []Nested {
	var words []*syntax.Word
	joined := false
	if word, ok := ScriptWord(c); ok {
		words = []*syntax.Word{word}
	} else {
		name, rest := Invocation(c.Args, WordLit)
		switch CommandName(name) {
		case "eval":
			if len(rest) > 0 && IsLiteral(rest[0]) && WordLit(rest[0]) == "--" {
				rest = rest[1:]
			}
			words, joined = rest, true
		case "trap":
			words = rest
		}
	}
	if len(words) == 0 || allLiteral(words) {
		return nil
	}
	var out []Nested
	if joined {
		// eval joins its words with spaces into one script.
		for _, row := range vals.judgedEach(words) {
			if row.filled {
				out = append(out, Nested{Script: strings.Join(row.texts, " "), Lossy: row.lossy})
			}
		}
		return out
	}
	for _, w := range words {
		for _, r := range vals.judged(w, false) {
			if r.filled {
				out = append(out, Nested{Script: r.text, Lossy: r.lossy})
			}
		}
	}
	return out
}

// runners are the programs that run their operands as a command.
var runners = map[string]bool{"xargs": true, "parallel": true, "watch": true, "script": true, "find": true}

// runnerScripts returns the commands c hands one of the runners.
//
//   - xargs and parallel append operands the text does not show, so their
//     scripts are lossy (but see xargsScripts);
//   - watch hands its operands to a shell, and script runs them;
//   - find runs the command of each -exec on what it finds, and removes it
//     with -delete (see findScripts);
//   - env -S splits one string into a command.
//
// Except for xargs and find, where the command starts among the operands is
// not worked out: the program's own flags come first, and handedScripts reads
// from every word. pin returns the text a word is certain to come to
// (Census.WordText).
func runnerScripts(c *syntax.CallExpr, pin func(*syntax.Word) (string, bool), vals values) []Nested {
	name, rest := Invocation(c.Args, WordLit)
	switch CommandName(name) {
	case "xargs":
		return xargsScripts(rest, vals)
	case "parallel":
		return allLossy(handedScripts(rest, false, vals))
	case "watch":
		return handedScripts(rest, true, vals)
	case "script":
		return handedScripts(rest, false, vals)
	case "find":
		return findScripts(rest, pin, vals)
	}
	return envSplitScripts(c, vals)
}

// isFind reports a call of find.
func isFind(c *syntax.CallExpr) bool {
	name, _ := Invocation(c.Args, WordLit)
	return CommandName(name) == "find"
}

func allLossy(scripts []Nested) []Nested {
	for i := range scripts {
		scripts[i].Lossy = true
	}
	return scripts
}

// envOperandFlags are the short options of env that take an operand.
const envOperandFlags = "uCP"

// envSplitScripts returns the command an `env -S 'cmd args'` among c's
// leading words splits out of one string. The -S may be bundled with other
// short options (`env -vS '...'`).
func envSplitScripts(c *syntax.CallExpr, vals values) []Nested {
	env := slices.IndexFunc(c.Args, func(w *syntax.Word) bool {
		return IsLiteral(w) && CommandName(WordLit(w)) == "env"
	})
	if env < 0 {
		return nil
	}
	for i := env + 1; i < len(c.Args); i++ {
		tok := WordLit(c.Args[i])
		if !strings.HasPrefix(tok, "-") && !strings.Contains(tok, "=") {
			return nil
		}
		if !IsLiteral(c.Args[i]) || !strings.HasPrefix(tok, "-") {
			continue
		}
		after := c.Args[i+1:]
		switch {
		case tok == "--split-string":
			return handedScripts(after, true, vals)
		case strings.HasPrefix(tok, "--split-string="):
			return splitString(strings.TrimPrefix(tok, "--split-string="), after)
		case strings.HasPrefix(tok, "--"):
			continue
		}
		for k := 1; k < len(tok); k++ {
			if tok[k] == 'S' {
				if k+1 < len(tok) {
					return splitString(tok[k+1:], after)
				}
				return handedScripts(after, true, vals)
			}
			if strings.IndexByte(envOperandFlags, tok[k]) >= 0 {
				if k+1 == len(tok) {
					i++
				}
				break
			}
		}
	}
	return nil
}

// splitString returns the command env makes of text, the string of its -S,
// and the words after it.
func splitString(text string, after []*syntax.Word) []Nested {
	parts := []string{text}
	for _, w := range after {
		parts = append(parts, scriptText(w))
	}
	return []Nested{{Script: strings.TrimSpace(strings.Join(parts, " ")), Lossy: !allLiteral(after)}}
}

// findFlags are the options find takes before the places it searches. Like
// any getopt options they may be bundled (`-Ls`), and `--` ends them. The f
// of BSD find takes the next word as a place to search.
const findFlags = "HLPEXdsxf"

// findRunners are the find primaries that run the words after them, up to a
// `;` or `{} +`, as a command. The value is true for one that runs it in the
// directory of each thing found, not the one the find runs in.
var findRunners = map[string]bool{"-exec": false, "-execdir": true, "-ok": false, "-okdir": true}

// maxFindRoots caps the places findScripts writes one -exec command out for.
// The rest are written once, as findRoot: a quoted variable nothing binds,
// which reads as a place that is not known.
const (
	maxFindRoots = 8
	findRoot     = `"${find_root}"`
)

// maxFindExecs caps the -exec commands read out of one find.
const maxFindExecs = 64

// findScripts returns the commands a find with the arguments args runs.
//
// A `{}` in an -exec command stands for a path at or below one of the places
// searched, so the command is returned once for each place, with the place
// written in for `{}`: `find /srv/x -exec chmod -R 777 {} +` changes nothing
// that `chmod -R 777 /srv/x` would not. What the find removes is left to
// FindRemoves.
//
// A place held in a variable is written out only when pin is certain of it:
// the script is judged without the command's variables, and a value the
// variable merely may hold is no ground for calling the place scratch.
func findScripts(args []*syntax.Word, pin func(*syntax.Word) (string, bool), vals values) []Nested {
	f := parseFind(args)
	if f.unread {
		vals.spill()
	}
	roots := make([]string, 0, maxFindRoots)
	for _, w := range f.roots[:min(len(f.roots), maxFindRoots)] {
		root := wordSource(w)
		if text, ok := pin(w); ok && !IsLiteral(w) {
			root = shellQuote(text)
		}
		roots = append(roots, root)
	}
	switch {
	case len(roots) == 0:
		roots = []string{"."}
	case len(f.roots) > maxFindRoots:
		roots = append(roots, findRoot)
	}
	var out []Nested
	for _, e := range f.execs {
		if removesFound(e.words) {
			continue
		}
		for _, found := range findCommands(e.words, roots) {
			found.OwnDir = e.ownDir
			found.Lossy = found.Lossy || f.unlisted
			out = append(out, found)
		}
	}
	return out
}

// find is what a find's arguments come to.
type find struct {
	// roots are the places searched; none means the current directory.
	roots []*syntax.Word
	// unlisted means find searches places the arguments do not show: read
	// from a file (GNU's -files0-from), or attached to an option.
	unlisted bool
	// execs are the commands of its findRunners primaries.
	execs []findExec
	// deletes means the expression holds a -delete.
	deletes bool
	// unread means the arguments were not all read: a brace expansion too
	// wide to write out, or more commands than maxFindExecs.
	unread bool
}

// findExec is a command a find runs on what it comes across.
type findExec struct {
	words []*syntax.Word
	// ownDir means find runs it in the directory of each thing found
	// (-execdir, -okdir).
	ownDir bool
}

// gnuFindLevel matches the optimisation option of GNU find.
var gnuFindLevel = regexp.MustCompile(`^-O\d*$`)

// parseFind reads the arguments of a find, braces expanded.
//
// Where an -exec command ends, and so where the rest of the expression goes
// on, is read every way a find might: BSD's ends at any word that starts with
// `;`, GNU's only at a `;`, and a word that looks like -exec may be the
// operand of the primary before it (`-name -exec`). So a -delete counts
// wherever it is written, and every -exec starts a command, to each place it
// may end.
func parseFind(args []*syntax.Word) find {
	var f find
	if expanded, ok := ExpandBraces(args); ok {
		args = expanded
	} else {
		f.unread = true
	}
	i := 0
options:
	for i < len(args) && IsLiteral(args[i]) {
		tok := WordLit(args[i])
		switch {
		case tok == "--":
			i++
			break options
		case tok == "-D":
			// GNU's debug option takes the next word.
			i += 2
		case gnuFindLevel.MatchString(tok) || strings.HasPrefix(tok, "-D"):
			i++
		case len(tok) > 1 && tok[0] == '-' && strings.Trim(tok[1:], findFlags) == "":
			i++
			switch at := strings.IndexByte(tok, 'f'); {
			case at < 0:
			case at < len(tok)-1:
				// The place is the rest of this word.
				f.unlisted = true
			case i < len(args):
				f.roots = append(f.roots, args[i])
				i++
			}
		default:
			break options
		}
	}
	for ; i < len(args); i++ {
		tok := WordLit(args[i])
		// GNU find takes a lone `-` as a place.
		if (strings.HasPrefix(tok, "-") && tok != "-") || tok == "(" || tok == "!" {
			break
		}
		f.roots = append(f.roots, args[i])
	}
	expr := args[min(i, len(args)):]
	for j, w := range expr {
		if !IsLiteral(w) {
			continue
		}
		tok := WordLit(w)
		ownDir, runs := findRunners[tok]
		switch {
		case tok == "-delete":
			f.deletes = true
		case tok == "-files0-from":
			f.unlisted = true
		case runs && len(f.execs) >= maxFindExecs:
			f.unread = true
		case runs:
			for _, end := range findCommandEnds(expr, j+1) {
				f.execs = append(f.execs, findExec{words: expr[j+1 : end], ownDir: ownDir})
			}
		}
	}
	return f
}

// findCommandEnds returns where the -exec command that starts at from may
// end: at the first `;` or `+` after `{}`, and, when it comes sooner, at the
// first word that only starts with one, which is where BSD find ends it.
func findCommandEnds(expr []*syntax.Word, from int) []int {
	loose, strict := len(expr), len(expr)
	for i := from; i < len(expr); i++ {
		if !IsLiteral(expr[i]) {
			continue
		}
		tok := WordLit(expr[i])
		afterFound := i > 0 && WordLit(expr[i-1]) == "{}"
		if loose == len(expr) && (strings.HasPrefix(tok, ";") || (afterFound && strings.HasPrefix(tok, "+"))) {
			loose = i
		}
		if tok == ";" || (afterFound && tok == "+") {
			strict = i
			break
		}
	}
	if loose == strict {
		return []int{strict}
	}
	return []int{loose, strict}
}

// removesFound reports an -exec command that is an rm of what find found and
// of nothing else: `rm {}`, `rm -rf {}`. Every word after rm is a flag or
// `{}`.
func removesFound(words []*syntax.Word) bool {
	if len(words) < 2 || !IsLiteral(words[0]) || CommandName(WordLit(words[0])) != "rm" {
		return false
	}
	found := false
	for _, w := range words[1:] {
		tok := WordLit(w)
		switch {
		case !IsLiteral(w):
			return false
		case tok == "{}":
			found = true
		case strings.HasPrefix(tok, "-") && len(tok) > 1 && !found:
		default:
			return false
		}
	}
	return found
}

// FindRemoval is where a find removes what it comes across.
type FindRemoval struct {
	// Roots are the places searched. None means the current directory.
	Roots []*syntax.Word
	// Unlisted means find also searches places its arguments do not show.
	Unlisted bool
}

// FindRemoves returns the places a find with the arguments args removes what
// it comes across in: one that runs rm on what it finds (`-exec rm {} +`),
// or that has a -delete.
//
// It removes nothing that a recursive rm of those places would not, which is
// how the rm guard judges it: with the places as the targets, placed against
// the directory the find runs in. NestedScripts leaves these out for that
// reason. A test in front (`-name '*.pyc' -delete`) or an rm without -r
// changes nothing in that: find walks all the way down, and the test only
// chooses among what it meets there.
//
// A find whose arguments could not all be read is taken to remove, in places
// that are not known.
func FindRemoves(args []*syntax.Word) (FindRemoval, bool) {
	f := parseFind(args)
	removes := slices.ContainsFunc(f.execs, func(e findExec) bool { return removesFound(e.words) })
	if !f.deletes && !removes && !f.unread {
		return FindRemoval{}, false
	}
	return FindRemoval{Roots: f.roots, Unlisted: f.unlisted || f.unread}, true
}

// needsNoQuotes matches text the shell reads as itself, unquoted.
var needsNoQuotes = regexp.MustCompile(`^[A-Za-z0-9_./+:,@-]+$`)

// shellQuote writes s as one shell word.
func shellQuote(s string) string {
	if needsNoQuotes.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// findCommands returns the command words of an -exec once for each of roots,
// with the root written in for `{}`.
func findCommands(words []*syntax.Word, roots []string) []Nested {
	if len(words) == 0 {
		return nil
	}
	if !slices.ContainsFunc(words, func(w *syntax.Word) bool { return strings.Contains(WordLit(w), "{}") }) {
		roots = roots[:1]
	}
	out := make([]Nested, 0, len(roots))
	for _, root := range roots {
		parts := make([]string, len(words))
		lossy := false
		for i, w := range words {
			text, ok := writtenWith(w, "{}", root)
			parts[i] = text
			lossy = lossy || !ok
		}
		out = append(out, Nested{Script: strings.Join(parts, " "), Lossy: lossy})
	}
	return out
}

// writtenWith returns w as it is written, with each placeholder in it
// replaced by with, which is shell source. The text around a placeholder is
// quoted afresh, so with keeps its own meaning whatever quotes the
// placeholder stood in. ok is false for a placeholder in a word that also
// holds an expansion: that word is returned as written, and the script it
// goes into no longer says what runs.
func writtenWith(w *syntax.Word, placeholder, with string) (text string, ok bool) {
	lit := WordLit(w)
	if !strings.Contains(lit, placeholder) {
		return wordSource(w), true
	}
	if !IsLiteral(w) {
		return wordSource(w), false
	}
	pieces := strings.Split(lit, placeholder)
	for i, p := range pieces {
		if p != "" {
			pieces[i] = shellQuote(p)
		}
	}
	return strings.Join(pieces, with), true
}

// xargsItem stands in a script for the operand xargs writes in place of its
// -I placeholder: one word, whose text the command does not show.
const xargsItem = `"${xargs_item}"`

// xargsScripts returns the commands an xargs with the arguments args runs.
//
// Without -I it appends operands the text does not show, flags among them, so
// the script is lossy. With -I each operand replaces a placeholder in the
// command's arguments and stays one word, which reads as a quoted variable
// nothing binds.
//
// The two xargs differ in where they write: BSD's leaves the command's own
// name as it is written, and replaces in the first xargsReplaced arguments
// that hold the placeholder (or as many as -R says); GNU's replaces
// everywhere. So a placeholder in the name, in more arguments than that, or
// beside a -R is read both ways, and neither reading is trusted.
func xargsScripts(args []*syntax.Word, vals values) []Nested {
	x := parseXargs(args)
	if !x.known {
		return allLossy(handedScripts(args, false, vals))
	}
	cmd := args[x.util:]
	if len(cmd) == 0 {
		return nil
	}
	written := make([]string, len(cmd))
	replaced := make([]string, len(cmd))
	exact := x.placeholder != "" && !x.limited
	holders := 0
	for i, w := range cmd {
		written[i] = wordSource(w)
		replaced[i] = written[i]
		if x.placeholder == "" {
			continue
		}
		text, ok := writtenWith(w, x.placeholder, xargsItem)
		exact = exact && ok && (i > 0 || text == written[i])
		if ok {
			replaced[i] = text
		}
		if text != written[i] {
			holders++
		}
	}
	if exact && holders <= xargsReplaced {
		return []Nested{{Script: strings.Join(replaced, " ")}}
	}
	out := []Nested{{Script: strings.Join(written, " "), Lossy: true}}
	if with := strings.Join(replaced, " "); with != out[0].Script {
		out = append(out, Nested{Script: with, Lossy: true})
	}
	return out
}

// xargs is what the options of an xargs come to.
type xargs struct {
	// util is where the command starts among the arguments.
	util int
	// placeholder is the string each operand replaces (-I, or GNU's -i and
	// --replace). It is empty when xargs appends its operands, which is also
	// how -J is read: it writes them all in as separate words.
	placeholder string
	// limited means a -R says how many arguments the placeholder is replaced
	// in.
	limited bool
	// known is false when an option could not be read, so that where the
	// command starts is not known either.
	known bool
}

// xargsReplaced is how many arguments BSD xargs replaces a placeholder in
// when no -R says otherwise.
const xargsReplaced = 5

// The options of BSD and GNU xargs, by what follows them.
const (
	// xargsBare take nothing.
	xargsBare = "0oprtx"
	// xargsOperand take an operand, attached or as the next word.
	xargsOperand = "EIJLnPRSsad"
	// xargsAttached take an optional operand, which must be attached.
	xargsAttached = "eil"
)

// xargsLong are the long options of GNU xargs; true for one that takes an
// operand as the next word when none is attached with `=`.
var xargsLong = map[string]bool{
	"--arg-file": true, "--delimiter": true, "--max-args": true, "--max-procs": true, "--max-chars": true,
	"--process-slot-var": true,
	"--null":             false, "--no-run-if-empty": false, "--verbose": false, "--interactive": false,
	"--exit": false, "--open-tty": false, "--show-limits": false, "--eof": false, "--max-lines": false,
	"--replace": false,
}

func parseXargs(args []*syntax.Word) xargs {
	x := xargs{known: true}
	unknown := func(at int) xargs {
		return xargs{util: min(at, len(args))}
	}
	i := 0
	for ; i < len(args); i++ {
		tok := WordLit(args[i])
		if !IsLiteral(args[i]) {
			return unknown(i)
		}
		if len(tok) < 2 || tok[0] != '-' {
			break
		}
		if tok == "--" {
			i++
			break
		}
		if strings.HasPrefix(tok, "--") {
			name, value, attached := strings.Cut(tok, "=")
			takesNext, listed := xargsLong[name]
			switch {
			case !listed:
				return unknown(i)
			case name == "--replace":
				x.placeholder = "{}"
				if attached {
					x.placeholder = value
				}
			case takesNext && !attached:
				i++
			}
			continue
		}
	flags:
		for k := 1; k < len(tok); k++ {
			rest := tok[k+1:]
			switch ch := tok[k]; {
			case strings.IndexByte(xargsBare, ch) >= 0:
			case strings.IndexByte(xargsAttached, ch) >= 0:
				if ch == 'i' {
					x.placeholder = "{}"
					if rest != "" {
						x.placeholder = rest
					}
				}
				break flags
			case strings.IndexByte(xargsOperand, ch) >= 0:
				if rest == "" {
					i++
					if i >= len(args) || !IsLiteral(args[i]) {
						return unknown(i)
					}
					rest = WordLit(args[i])
				}
				switch ch {
				case 'I':
					x.placeholder = rest
				case 'J':
					x.placeholder = ""
				case 'R':
					x.limited = true
				}
				break flags
			default:
				return unknown(i)
			}
		}
	}
	x.util = min(i, len(args))
	return x
}

// stdinFile matches the names a shell's standard input, or another of its
// descriptors, goes by as a file.
var stdinFile = regexp.MustCompile(`^(/dev/stdin|/dev/fd/\d+|/proc/self/fd/\d+)$`)

// readsStdinScript reports a call of a shell that takes its script from
// standard input: one given no -c and no script file, or given its input as
// the file (`bash /dev/stdin`).
func readsStdinScript(c *syntax.CallExpr) bool {
	name, rest := Invocation(c.Args, WordLit)
	if !shells[CommandName(name)] {
		return false
	}
	script, stdin, operands := shellOperands(rest)
	return !script && (stdin || len(operands) == 0 || stdinFile.MatchString(WordLit(operands[0])))
}

// sourcers are the builtins that run a file as code in the current shell.
var sourcers = map[string]bool{".": true, "source": true}

// sourcesStdin reports a `source /dev/stdin`.
func sourcesStdin(c *syntax.CallExpr) bool {
	name, rest := Invocation(c.Args, WordLit)
	if !sourcers[name] {
		return false
	}
	if len(rest) > 0 && IsLiteral(rest[0]) && WordLit(rest[0]) == "--" {
		rest = rest[1:]
	}
	return len(rest) > 0 && IsLiteral(rest[0]) && stdinFile.MatchString(WordLit(rest[0]))
}

// takesStdinScript reports whether node may run the standard input it is
// given as a script. Something under it does: a shell given no other script
// (see readsStdinScript), a source of the input, a call of one of readers
// (see stdinReaders), or a shell whose -c script holds one of those in turn.
// Of a pipeline only the first stage reads that input.
//
// Any command under node counts, whether or not it is the first to read:
// that only has more text judged. depth caps the -c scripts followed; one
// past it is taken to read.
func takesStdinScript(node syntax.Node, readers map[string]bool, depth int) bool {
	if depth <= 0 {
		return true
	}
	found := false
	syntax.Walk(node, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			// Defining a function runs nothing.
			return false
		case *syntax.BinaryCmd:
			if x.Op == syntax.Pipe || x.Op == syntax.PipeAll {
				found = found || takesStdinScript(x.X, readers, depth)
				return false
			}
		case *syntax.CallExpr:
			name, _ := Invocation(x.Args, WordLit)
			found = found || readsStdinScript(x) || sourcesStdin(x) || readers[name]
			if word, ok := ScriptWord(x); ok && !found {
				inner, parsed := Parse(scriptText(word)).File()
				found = parsed && takesStdinScript(inner, readers, depth-1)
			}
		}
		return !found
	})
	return found
}

// stdinReaders returns known and the functions among decls that may run
// their standard input as a script: `f() { sh; }`, so that `echo cmd | f`
// is read like `echo cmd | sh`.
func stdinReaders(decls []*syntax.FuncDecl, known map[string]bool) map[string]bool {
	if len(decls) == 0 {
		return known
	}
	readers := maps.Clone(known)
	if readers == nil {
		readers = map[string]bool{}
	}
	// A function that calls a reader is found on the pass after the reader.
	for range maxEmbedDepth {
		grew := false
		for _, d := range decls {
			if !readers[d.Name.Value] && takesStdinScript(d.Body, readers, maxEmbedDepth) {
				readers[d.Name.Value] = true
				grew = true
			}
		}
		if !grew {
			break
		}
	}
	return readers
}

// stdinScripts returns the script st feeds a shell on its standard input
// from a heredoc, a here-string or a process substitution.
func stdinScripts(st *syntax.Stmt, sc scope) []Nested {
	// The redirects are looked at first: every statement comes through here,
	// and a chain of them is searched whole for its shell.
	if len(st.Redirs) == 0 || !takesStdinScript(st.Cmd, sc.readers, maxEmbedDepth) {
		return nil
	}
	return redirectedText(st, sc.vals)
}

// bracedCommand returns c with the braces in its command word expanded:
// `{rm,-rf} /srv/x` runs rm, which no rule sees in a command named
// `{rm,-rf}`.
func bracedCommand(c *syntax.CallExpr, vals values) []Nested {
	name, rest := Invocation(c.Args, WordLit)
	at := len(c.Args) - len(rest) - 1
	if !strings.Contains(name, "{") || at < 0 || WordLit(c.Args[at]) != name {
		return nil
	}
	expanded, ok := ExpandBraces(c.Args[at : at+1])
	if !ok {
		vals.spill()
		return nil
	}
	if len(expanded) == 1 && wordSource(expanded[0]) == wordSource(c.Args[at]) {
		return nil
	}
	var parts []string
	for _, w := range slices.Concat(c.Args[:at], expanded, c.Args[at+1:]) {
		parts = append(parts, wordSource(w))
	}
	return []Nested{{Script: strings.Join(parts, " ")}}
}

// procSubst returns the commands of w when it is one `<(...)`.
func procSubst(w *syntax.Word) ([]*syntax.Stmt, bool) {
	if w == nil || len(w.Parts) != 1 {
		return nil, false
	}
	ps, ok := w.Parts[0].(*syntax.ProcSubst)
	if !ok || ps.Op != syntax.CmdIn {
		return nil, false
	}
	return ps.Stmts, true
}

// substitutedScripts returns the scripts c runs out of a process
// substitution it is given as a file: `source <(echo 'cmd')`, `bash <(...)`.
// Only text that can be read off the substitution is returned (see
// printedText).
func substitutedScripts(c *syntax.CallExpr, vals values) []Nested {
	name, rest := Invocation(c.Args, WordLit)
	if !sourcers[name] && !shells[CommandName(name)] {
		return nil
	}
	var out []Nested
	for _, w := range rest {
		stmts, ok := procSubst(w)
		if !ok {
			continue
		}
		for _, st := range stmts {
			out = append(out, printedText(st, vals)...)
		}
	}
	return out
}

// writeHeredoc writes s with the escapes the body of a heredoc resolves:
// fewer than a double-quoted string, which also unescapes a double quote.
func writeHeredoc(sb *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			sb.WriteByte(s[i])
			continue
		}
		switch next := s[i+1]; next {
		case '$', '`', '\\':
			sb.WriteByte(next)
			i++
		case '\n':
			i++
		default:
			sb.WriteByte(s[i])
		}
	}
}

// redirectedText returns the text st takes on its standard input when the
// command shows it: a heredoc, a here-string, or what a process substitution
// prints. The variables the command gives a value are filled in; any other
// expansion is dropped, which makes the text lossy.
func redirectedText(st *syntax.Stmt, vals values) []Nested {
	var out []Nested
	list := func(rs []reading) {
		for _, r := range rs {
			out = append(out, Nested{Script: r.text, Lossy: r.lossy})
		}
	}
	for _, r := range st.Redirs {
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			if r.Hdoc == nil {
				continue
			}
			q := inHeredoc
			if r.Word != nil && wordSource(r.Word) != WordLit(r.Word) {
				q = asWritten
			}
			rs, over := vals.readParts(r.Hdoc.Parts, q, false)
			if over {
				vals.spill()
			}
			list(rs)
		case syntax.WordHdoc:
			list(vals.judged(r.Word, false))
		case syntax.RdrIn:
			if stmts, ok := procSubst(r.Word); ok {
				for _, inner := range stmts {
					out = append(out, printedText(inner, vals)...)
				}
			}
		}
	}
	return out
}

// pipedScripts returns the script a pipeline feeds a shell when the text can
// be read off the stage before it (see printedText). Text from any other
// program is not known and is not read.
func pipedScripts(b *syntax.BinaryCmd, sc scope) []Nested {
	if (b.Op != syntax.Pipe && b.Op != syntax.PipeAll) || !takesStdinScript(b.Y, sc.readers, maxEmbedDepth) {
		return nil
	}
	return printedText(b.X, sc.vals)
}

// catsInput reports the operands of a cat that prints only its standard
// input: no file but that input by one of its names.
func catsInput(operands []*syntax.Word) bool {
	return !slices.ContainsFunc(operands, func(w *syntax.Word) bool {
		tok := WordLit(w)
		return !strings.HasPrefix(tok, "-") && !stdinFile.MatchString(tok)
	})
}

// passesInput reports a pipeline stage that prints what it is fed: a tee, a
// cat given no file, or a group or subshell that holds only one of those.
func passesInput(st *syntax.Stmt) bool {
	if len(st.Redirs) > 0 {
		return false
	}
	switch x := st.Cmd.(type) {
	case *syntax.Block:
		return len(x.Stmts) == 1 && passesInput(x.Stmts[0])
	case *syntax.Subshell:
		return len(x.Stmts) == 1 && passesInput(x.Stmts[0])
	case *syntax.CallExpr:
		name, rest := Invocation(x.Args, WordLit)
		switch CommandName(name) {
		case "tee":
			return true
		case "cat":
			return catsInput(rest)
		}
	}
	return false
}

// printedText returns the text st prints when that can be read off it: the
// words of an echo or printf, the input of a cat, or the same from the
// commands of a group, a chain, or the last stage of a pipeline.
func printedText(st *syntax.Stmt, vals values) []Nested {
	all := func(stmts []*syntax.Stmt) []Nested {
		var out []Nested
		for _, s := range stmts {
			out = append(out, printedText(s, vals)...)
		}
		return out
	}
	switch x := st.Cmd.(type) {
	case *syntax.CallExpr:
		return printedBy(st, x, vals)
	case *syntax.Block:
		return all(x.Stmts)
	case *syntax.Subshell:
		return all(x.Stmts)
	case *syntax.BinaryCmd:
		if x.Op != syntax.Pipe && x.Op != syntax.PipeAll {
			return all([]*syntax.Stmt{x.X, x.Y})
		}
		if passesInput(x.Y) {
			return printedText(x.X, vals)
		}
		return printedText(x.Y, vals)
	}
	return nil
}

// printedBy returns the text the call of st prints, when it is one of the
// commands printedText reads.
func printedBy(st *syntax.Stmt, call *syntax.CallExpr, vals values) []Nested {
	name, rest := Invocation(call.Args, WordLit)
	switch CommandName(name) {
	case "cat":
		if !catsInput(rest) {
			return nil
		}
		return redirectedText(st, vals)
	case "printf":
		if len(rest) > 0 && IsLiteral(rest[0]) && strings.HasPrefix(WordLit(rest[0]), "-v") {
			return nil
		}
		return formatted(rest, vals)
	case "echo":
		// A word echo does not know as an option is printed like any other.
		for len(rest) > 0 && IsLiteral(rest[0]) && echoFlags.MatchString(WordLit(rest[0])) {
			rest = rest[1:]
		}
		out := joined(rest, " ", vals)
		// zsh's echo drops a `-` that ends its options.
		if len(rest) > 0 && IsLiteral(rest[0]) && WordLit(rest[0]) == "-" {
			out = append(out, joined(rest[1:], " ", vals)...)
		}
		return out
	case "print":
		sep := " "
		for len(rest) > 0 && IsLiteral(rest[0]) && strings.HasPrefix(WordLit(rest[0]), "-") {
			tok := WordLit(rest[0])
			rest = rest[1:]
			switch {
			case tok == "-" || tok == "--":
				return joined(rest, sep, vals)
			case tok == "-f":
				return formatted(rest, vals)
			case !printFlags.MatchString(tok):
				// What the option makes of the words is not worked out.
				vals.spill()
				return nil
			case strings.Contains(tok, "l"):
				sep = "\n"
			}
		}
		return joined(rest, sep, vals)
	}
	return nil
}

var (
	// echoFlags matches a word echo takes as options.
	echoFlags = regexp.MustCompile(`^-[neE]+$`)
	// printFlags matches the options of zsh's print that change no text but
	// what separates the words: -l prints each on a line of its own.
	printFlags = regexp.MustCompile(`^-[rnl]+$`)
)

// joined returns the text an echo of words prints, sep between them, and
// that text with its backslash escapes resolved, which zsh's echo does and
// bash's does with -e.
func joined(words []*syntax.Word, sep string, vals values) []Nested {
	var out []Nested
	for _, row := range vals.judgedEach(words) {
		text := strings.Join(row.texts, sep)
		out = append(out, Nested{Script: text, Lossy: row.lossy})
		if decoded, _, err := expand.Format(nil, text, nil); err == nil && decoded != text {
			out = append(out, Nested{Script: decoded, Lossy: row.lossy})
		}
	}
	return out
}

// formatted returns the text a printf of words prints: a format, then its
// arguments.
func formatted(words []*syntax.Word, vals values) []Nested {
	if len(words) > 0 && IsLiteral(words[0]) && WordLit(words[0]) == "--" {
		words = words[1:]
	}
	if len(words) == 0 {
		return nil
	}
	var out []Nested
	for _, row := range vals.judgedEach(words) {
		text, ok := printfText(row.texts[0], row.texts[1:])
		if !ok {
			// What the format makes of its arguments is not worked out.
			vals.spill()
			continue
		}
		out = append(out, Nested{Script: strings.TrimSpace(text), Lossy: row.lossy})
	}
	return out
}

// sizedFormat matches a printf conversion with a width or a precision, which
// pads or cuts its argument.
var sizedFormat = regexp.MustCompile(`%[-+ #0]*[0-9*.]`)

// printfText returns what printf prints for format and args, reusing the
// format until the arguments run out, as printf does. ok is false for a
// format this does not work out.
func printfText(format string, args []string) (text string, ok bool) {
	if sizedFormat.MatchString(strings.ReplaceAll(format, "%%", "")) {
		return "", false
	}
	if args == nil {
		// A nil list tells Format not to read conversions at all.
		args = []string{}
	}
	var sb strings.Builder
	for {
		out, used, err := expand.Format(nil, format, args)
		if err != nil {
			return "", false
		}
		sb.WriteString(out)
		if used == 0 || used >= len(args) || sb.Len() > maxValueLen {
			break
		}
		args = args[used:]
	}
	return sb.String(), sb.Len() <= maxValueLen
}
