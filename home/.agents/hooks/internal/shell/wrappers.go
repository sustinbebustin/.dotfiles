package shell

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// wrapper describes a program that runs the command given after its own
// options, so the call that matters is that command.
type wrapper struct {
	// values are the options that take the next word as their value.
	values []string
	// operands is how many words of its own the wrapper takes before the
	// command: timeout's duration.
	operands int
	// assigns reports that `NAME=value` words may come before the command and
	// set its environment.
	assigns bool
}

var wrappers = map[string]wrapper{
	"command": {},
	"builtin": {},
	"exec":    {values: []string{"-a"}},
	"nohup":   {},
	"time":    {values: []string{"-f", "-o", "--format", "--output"}},
	"nice":    {values: []string{"-n", "--adjustment"}},
	"ionice":  {values: []string{"-c", "-n", "-p", "--class", "--classdata", "--pid"}},
	"stdbuf":  {values: []string{"-i", "-o", "-e", "--input", "--output", "--error"}},
	"setsid":  {},
	"sudo": {assigns: true, values: []string{
		"-u", "-g", "-C", "-h", "-p", "-U", "-D", "-R", "-T", "--user", "--group", "--close-from", "--host",
		"--prompt", "--other-user", "--chdir", "--chroot", "--command-timeout", "--role", "--type",
	}},
	"doas":       {values: []string{"-u", "-C"}},
	"timeout":    {values: []string{"-k", "-s", "--kill-after", "--signal"}, operands: 1},
	"gtimeout":   {values: []string{"-k", "-s", "--kill-after", "--signal"}, operands: 1},
	"taskset":    {values: []string{"-c"}},
	"caffeinate": {values: []string{"-t", "-w"}},
	"noglob":     {},
	"nocorrect":  {},
	"repeat":     {operands: 1},
	"env": {assigns: true, values: []string{
		"-u", "--unset", "-C", "--chdir", "-S", "--split-string",
	}},
	// --replace, --max-lines and --eof take a value only attached with `=`.
	"xargs": {values: []string{
		"-I", "-n", "-P", "-d", "-a", "-L", "-s", "-E", "--max-args", "--max-procs", "--delimiter",
		"--arg-file", "--max-chars",
	}},
}

// inShell are the wrappers that run their command in the shell itself, so a
// builtin behind one still changes the shell.
var inShell = map[string]bool{
	"command": true, "builtin": true, "noglob": true, "nocorrect": true, "time": true, "repeat": true,
}

// maxWrappers bounds how many wrappers are removed from one call. Each removal
// copies the rest of the words, and no real command stacks this many.
const maxWrappers = 16

// unwrapped is a call with the wrappers in front of it removed.
type unwrapped struct {
	args []Arg
	env  map[string]Arg
	// external reports that one of the wrappers is a program of its own.
	external bool
	// envUnknown reports that a wrapper runs the command with another
	// environment than the shell's: sudo, `env -i`, `env -u NAME`.
	envUnknown bool
	// moved reports that a wrapper runs the command in another directory:
	// `env -C dir`, `sudo -D dir`, `sudo -i`.
	moved bool
}

// unwrap removes the wrappers in front of a call: `sudo -u me env A=b git
// push` is a call to git with A set. It stops at a word it cannot read.
func unwrap(args []Arg, env map[string]Arg) unwrapped {
	u := unwrapped{args: args, env: env}
	owned := false
	for range maxWrappers {
		if len(u.args) == 0 || !u.args[0].Literal {
			break
		}
		name := path.Base(u.args[0].Text)
		var (
			s  stripped
			ok bool
		)
		if w, known := wrappers[name]; known {
			s, ok = w.strip(name, u.args[1:])
		} else if dashRunners[name] || (packageRunners[name] && launches(u.args[1:], dashRunners)) {
			s, ok = afterDashes(u.args[1:])
		}
		if !ok {
			break
		}
		u.args = s.rest
		u.external = u.external || !inShell[name]
		u.moved = u.moved || s.moved
		if !owned && (s.resets || len(s.assigns) > 0) {
			u.env, owned = maps.Clone(u.env), true
			if u.env == nil {
				u.env = map[string]Arg{}
			}
		}
		if s.resets {
			// What was set for the call so far may not reach the command.
			u.envUnknown = true
			for k := range u.env {
				u.env[k] = Arg{}
			}
		}
		maps.Copy(u.env, s.assigns)
	}
	return u
}

// dashRunners run the command given after `--` with an environment of their
// own making: variables from an env file or a secret store (`dotenv -e .env --
// next dev`, `op run -- make deploy`), credentials (`aws-vault exec prod --`),
// or a toolchain (`mise exec --`). Their own options and subcommands differ too
// much to read, so only the `--` form is seen through.
var dashRunners = map[string]bool{
	"dotenv": true, "dotenvx": true, "dotenv-cli": true, "env-cmd": true, "op": true, "doppler": true,
	"aws-vault": true, "mise": true, "infisical": true,
}

// packageRunners launch a package's binary, which may be a dashRunner:
// `npx dotenv -e .env -- next dev`.
var packageRunners = map[string]bool{
	"npx": true, "pnpx": true, "bunx": true, "pnpm": true, "yarn": true, "bun": true, "npm": true,
}

// launchDepth is how many words after a package runner may come before the
// binary it launches: `pnpm exec dotenv`, `yarn dlx dotenv-cli`.
const launchDepth = 3

// launches reports whether one of the first words after a package runner
// names a program in names.
func launches(args []Arg, names map[string]bool) bool {
	seen := 0
	for _, a := range args {
		if !a.Literal || a.Text == "--" || seen == launchDepth {
			break
		}
		if strings.HasPrefix(a.Text, "-") {
			continue
		}
		seen++
		if tool, _, _ := strings.Cut(path.Base(a.Text), "@"); names[tool] {
			return true
		}
	}
	return false
}

// afterDashes returns the command after the first `--`, run in an environment
// the reader does not know.
func afterDashes(args []Arg) (stripped, bool) {
	for i, a := range args {
		if a.Literal && a.Text == "--" {
			return stripped{rest: args[i+1:], resets: true}, i+1 < len(args)
		}
	}
	return stripped{}, false
}

// stripped is what a wrapper leaves once its own words are removed.
type stripped struct {
	rest          []Arg
	assigns       map[string]Arg
	moved, resets bool
}

// option is one option word of a wrapper, read against the options of its
// that take a value.
type option struct {
	// long is the option when it is a long one: "--chdir".
	long string
	// letters are the short options in the word that take no value.
	letters string
	// valued is the option that takes a value, if the word has one.
	valued string
	// value is that value when it is attached: `-uNAME`, `--unset=NAME`.
	value string
	// next reports that the value is the next word.
	next bool
}

func (w wrapper) option(word string) option {
	if strings.HasPrefix(word, "--") {
		flag, value, attached := strings.Cut(word, "=")
		o := option{long: flag}
		if slices.Contains(w.values, flag) {
			o.valued, o.value, o.next = flag, value, !attached
		}
		return o
	}
	for j := 1; j < len(word); j++ {
		if short := "-" + word[j:j+1]; slices.Contains(w.values, short) {
			return option{letters: word[1:j], valued: short, value: word[j+1:], next: j == len(word)-1}
		}
	}
	return option{letters: word[1:]}
}

// strip returns the command after the wrapper's own options, assignments and
// operands, and false when one of those is unreadable or the wrapper runs
// nothing (`command -v git` looks a name up).
func (w wrapper) strip(name string, args []Arg) (stripped, bool) {
	s := stripped{resets: name == "sudo" || name == "doas"}
	// replace is the placeholder xargs substitutes in the command's words.
	replace := ""
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if name == "env" && a.Literal && a.Text == "-" {
			// `env -` is `env -i`.
			s.resets = true
			continue
		}
		if !a.Literal || a.Text == "-" || !strings.HasPrefix(a.Text, "-") {
			break
		}
		if a.Text == "--" {
			i++
			break
		}
		o := w.option(a.Text)
		value := Lit(o.value)
		if o.next {
			i++
			if i < len(args) {
				value = args[i]
			}
		}
		switch name {
		case "command":
			if strings.ContainsAny(o.letters, "vV") {
				return stripped{}, false
			}
		case "env":
			switch o.valued {
			case "-S", "--split-string":
				// The value is the command line, split at spaces.
				if !value.Literal {
					return stripped{}, false
				}
				for word := range strings.FieldsSeq(value.Text) {
					s.rest = append(s.rest, Lit(word))
				}
				s.rest = append(s.rest, args[min(i+1, len(args)):]...)
				return s, len(s.rest) > 0
			case "-C", "--chdir":
				s.moved = true
			case "-u", "--unset":
				s.resets = true
			}
			if o.long == "--ignore-environment" || strings.Contains(o.letters, "i") {
				s.resets = true
			}
		case "sudo":
			if o.valued == "-D" || o.valued == "--chdir" || o.long == "--login" || strings.Contains(o.letters, "i") {
				s.moved = true
			}
		case "xargs":
			switch {
			case o.valued == "-I":
				replace = value.Text
			case o.long == "--replace" || strings.Contains(o.letters, "i"):
				if _, v, attached := strings.Cut(a.Text, "="); attached {
					replace = v
				} else {
					replace = "{}"
				}
			}
		}
	}
	for ; w.assigns && i < len(args); i++ {
		// An unreadable word keeps its text as written, quotes included.
		variable, value, assigns := strings.Cut(strings.TrimLeft(args[i].Text, `"'`), "=")
		if !assigns || !isName(variable) {
			break
		}
		if s.assigns == nil {
			s.assigns = map[string]Arg{}
		}
		if args[i].Literal {
			s.assigns[variable] = Lit(value)
		} else {
			s.assigns[variable] = Arg{}
		}
	}
	// taskset takes a CPU mask as an operand unless -c gave a list. An operand
	// is one word whether or not it can be read: `timeout "$T" cmd`.
	operands := w.operands
	if name == "taskset" && !hasOption(args[:min(i, len(args))], "-c") {
		operands = 1
	}
	i += operands
	if i >= len(args) {
		return stripped{}, false
	}
	s.rest = args[i:]
	if name == "xargs" {
		// The words xargs reads from its input follow the ones written here,
		// and stand in for the placeholder wherever it appears.
		s.rest = append(slices.Clone(s.rest), Arg{})
		for j, a := range s.rest {
			if replace != "" && a.Literal && strings.Contains(a.Text, replace) {
				s.rest[j] = Arg{Text: a.Text}
			}
		}
	}
	return s, true
}

func hasOption(args []Arg, option string) bool {
	for _, a := range args {
		if a.Literal && (a.Text == option || strings.HasPrefix(a.Text, option+"=")) {
			return true
		}
	}
	return false
}
