// Package credfiles keeps secret files out of the session: env files, private
// keys, cloud and registry credentials. A file tool aimed at one is denied, and
// so is a shell command that plainly reads, copies, sources or overwrites one.
//
// For Bash it is a tripwire over the calls package shell reads. A call is
// judged by its literal arguments, taken as paths: `cat .env`, `rg KEY
// backend/.env*`, `git show HEAD:.env`, `source .envrc`, `< .env`. Four things
// are left alone on purpose:
//
//   - Commands that only name a file (ls, stat, test, rm, find, git status):
//     listing `.env*` reads none of them.
//   - Words that are code or a pattern and not a path: the script of sed, awk,
//     jq or an interpreter's -e/-c, and the pattern of grep or rg, wherever
//     the command's own options put it (see flagSpecs). `shadow` in a CSS
//     query and `process.env` in a search are not files.
//   - A copy, move or link that lands on a name that is itself a secret
//     (`cp ../main/.env .env`): the content reaches no one, and the new file
//     is guarded like the old.
//   - Anything the reader cannot work out (see package shell). The harness's
//     own checks see those.
//
// What counts as a secret is decided by isSecret from the path alone, and by
// isHomeToken for the per-user token files, which are ordinary config when the
// same name sits in a project.
package credfiles

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"

	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// Name identifies this rule to the dispatcher.
const Name = "block-credential-files"

// Check inspects whichever surface the tool exposes: a path for the file tools,
// the calls of the command for Bash.
func Check(req *hook.Request) hook.Verdict {
	switch req.ToolName {
	case "Read", "Edit", "Write":
		if secret(req, req.FilePath, req.Cwd, true) {
			return deniedTool(req, req.FilePath)
		}
	case "Grep":
		// Given no path, Grep searches the directory it runs in.
		target := req.FilePath
		if strings.TrimSpace(target) == "" {
			target = "."
		}
		if secret(req, target, req.Cwd, true) {
			return deniedTool(req, target)
		}
		if req.Glob != "" && isSecret(req.Glob, false) {
			return deniedTool(req, req.Glob)
		}
	case "Bash":
		calls := req.Calls()
		for i := range calls {
			if v, hit := checkCall(req, &calls[i]); hit {
				return v
			}
		}
	}
	return hook.Allowed()
}

// verbs describes what each tool would do to the file, so the reason names the
// action that was actually attempted.
var verbs = map[string]string{
	"Read":  "Reading",
	"Edit":  "Editing",
	"Write": "Writing to",
	"Grep":  "Searching",
}

func deniedTool(req *hook.Request, p string) hook.Verdict {
	if abs, ok := resolve(p, req.Cwd, ""); ok && isProcessEnv(abs) {
		return deniedProcessEnv(p)
	}
	return hook.Denied(fmt.Sprintf("%s credential files is blocked. Use the .example/.sample/.template "+
		"variant, or load the value through your secret manager. (path: %s)", verbs[req.ToolName], p))
}

// secret reports whether p, named by a call running in dir, is a secret file.
// bare says the word is surely a file or directory the call reads: then one
// that lands inside a credential directory counts whatever it is called, as
// `deploykey` does after `cd ~/.ssh`, and so does the directory a token file
// sits in (`cp -r ~/.kube`). For a command that may only be passing a word
// along (`aws configure list` run from ~/.aws, `docker --config ~/.docker`) it
// does not.
func secret(req *hook.Request, p, dir string, bare bool) bool {
	p = strings.TrimSpace(p)
	abs, placed := resolve(p, dir, req.HomeDir())
	if placed && (isHomeToken(abs, req.HomeDir()) || isSystemSecret(abs)) {
		return true
	}
	// A file in a temporary directory is scratch the session made. A secret
	// can only get there through a copy, and the copy is what gets denied.
	if placed && isPlainOrGlob(p) && underARoot(abs, tempRoots) && !linkedOut(req, abs) {
		return false
	}
	relaxed := plainPath(p) && (inFixtureDir(p) || (placed && underARoot(abs, req.Config.RelaxedCredRoots)))
	if isSecret(p, relaxed) {
		return true
	}
	if !bare || !placed {
		return false
	}
	return isHomeTokenDir(abs, req.HomeDir()) ||
		(inSecretDir(abs) && !isSharedHalf(path.Base(abs)) && !isClientConfig(abs))
}

var tempRoots = []string{"/tmp", "/var/tmp", "/private/tmp"}

// isPlainOrGlob reports a path whose text says which directory it is in: a
// plain one, or an absolute one with a glob in its last part alone, which
// matches nothing outside that directory. A relative glob is as likely a
// filter or a pathspec for some other place.
func isPlainOrGlob(p string) bool {
	dir, base := path.Split(p)
	return plainPath(p) ||
		(path.IsAbs(p) && plainPath(dir) && plainPath(strings.NewReplacer("*", "", "?", "").Replace(base)))
}

// linkedOut reports that abs lies under a link the command itself makes to a
// place outside the temporary directories: `ln -s ~/app /tmp/a && cat
// /tmp/a/.env`.
func linkedOut(req *hook.Request, abs string) bool {
	calls := req.Calls()
	for i := range calls {
		c := &calls[i]
		if c.Name() != "ln" {
			continue
		}
		var places []string
		for _, a := range c.Args[1:] {
			if a.Literal && !strings.HasPrefix(a.Text, "-") {
				if place, ok := resolve(a.Text, c.Dir, req.HomeDir()); ok {
					places = append(places, place)
				}
			}
		}
		if len(places) < 2 {
			continue
		}
		link, targets := places[len(places)-1], places[:len(places)-1]
		if underARoot(abs, []string{link}) &&
			slices.ContainsFunc(targets, func(target string) bool { return !underARoot(target, tempRoots) }) {
			return true
		}
	}
	return false
}

// strays reports that p, a relative word of the call c, may name a file
// somewhere other than under the directory the call runs in: on another host,
// under the directory a -C moves to, or, for a search filter (`rg -g '.env*' KEY
// ../app`), wherever the search looks.
func strays(c *shell.Call, p string) bool {
	name := c.Name()
	if name == "ssh" || strings.Contains(p, ":") {
		return true
	}
	return slices.ContainsFunc(c.Args[1:], func(a shell.Arg) bool {
		if !strings.HasPrefix(a.Text, "-") {
			return false
		}
		switch name {
		case "git", "tar":
			return strings.HasPrefix(a.Text, "-C") || strings.HasPrefix(a.Text, "--directory") ||
				strings.HasPrefix(a.Text, "--git-dir") || strings.HasPrefix(a.Text, "--work-tree")
		case "rg", "grep", "egrep", "fgrep":
			kind, _, _ := flagSpecs[name].read(name, a.Text)
			return kind == optFile
		}
		return false
	})
}

// plainPath reports whether p holds none of the characters the shell expands
// or separates words with. Only such a path is relaxed: a glob can match a
// file outside the directory its text sits in.
func plainPath(p string) bool {
	return !strings.ContainsAny(p, "{}*?[]$`;&|<>()!\\") && strings.IndexFunc(p, unicode.IsSpace) < 0
}

func underARoot(abs string, roots []string) bool {
	for _, root := range roots {
		if abs == root || strings.HasPrefix(abs, root+"/") {
			return true
		}
	}
	return false
}

// resolve turns p into the absolute, cleaned path it names: "~" expands to
// home and a relative path joins dir. ok is false when the needed base is
// unknown.
func resolve(p, dir, home string) (string, bool) {
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"):
		if home == "" {
			return "", false
		}
		return path.Clean(home + p[1:]), true
	case path.IsAbs(p):
		return path.Clean(p), true
	case !path.IsAbs(dir):
		return "", false
	}
	return path.Join(dir, p), true
}

// namesOnly are the commands that take a file's name without showing what is
// in it. A secret path handed to one of them is fine. The ssh key tools are
// here because they use a private key and print at most its public half.
var namesOnly = map[string]bool{
	"ls": true, "find": true, "fd": true, "fdfind": true, "stat": true, "test": true, "[": true, "[[": true,
	"rm": true, "rmdir": true, "touch": true, "chmod": true, "chown": true, "mkdir": true,
	"echo": true, "printf": true, "print": true, "cd": true, "pushd": true, "basename": true,
	"dirname": true, "realpath": true, "readlink": true, "which": true, "du": true, "tree": true,
	"eza": true, "direnv": true, "file": true, "ssh-add": true, "ssh-keygen": true, "ssh-copy-id": true,
}

// readers are the commands whose operands are surely files they show or
// copy, so a bare name counts by the directory it lands in (see secret).
var readers = map[string]bool{
	"cat": true, "head": true, "tail": true, "less": true, "more": true, "bat": true, "tac": true,
	"nl": true, "cut": true, "sort": true, "base64": true, "xxd": true, "od": true, "hexdump": true,
	"strings": true, "tar": true, "zip": true, "scp": true, "rsync": true, "cp": true, "mv": true,
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "sed": true, "awk": true,
}

// gitNamesOnly are the git subcommands that take a path without showing or
// publishing what is in it. add and commit are absent: they put the file into
// history.
var gitNamesOnly = map[string]bool{
	"status": true, "check-ignore": true, "ls-files": true, "rm": true, "restore": true,
	"checkout": true, "stash": true, "reset": true, "clean": true, "mv": true,
	"ls-tree": true, "rev-list": true, "update-index": true, "filter-repo": true,
}

// optKind is what an option's value is to this rule.
type optKind int

const (
	// optNone takes no value this rule cares about.
	optNone optKind = iota
	// optValue takes one word that is not a file the call shows: a count, a
	// file type, a separator.
	optValue
	// optTwo takes two such words (`jq --arg name value`).
	optTwo
	// optCode takes the program or pattern, so no operand is one.
	optCode
	// optFile takes a file to read or send, or a glob of them, which leaves
	// files out when it starts with `!`.
	optFile
	// optNamedFile takes a name and then a file to read (`jq --slurpfile v f`).
	optNamedFile
	// optPath carries a path attached to it (`--cert=x.pem`, `-d@body.json`).
	optPath
)

// flagSpec says how one command's options are read, so a value is not taken
// for the pattern and the pattern is not taken for a file: in
// `rg -C 2 process.env src`, 2 is the context and process.env the pattern.
type flagSpec struct {
	// script says the first operand is a program or a pattern, not a file:
	// `jq .env`, `rg process.env`, `awk '/x/'`.
	script bool
	// values, code and files are the short options of each kind. One written
	// last in a cluster takes the next word; otherwise the rest of the word
	// is its value (`-nC2`, `-eKEY`).
	values, code, files string
	long                map[string]optKind
}

var grepSpec = flagSpec{
	script: true, values: "ABCmdD", code: "ef",
	long: map[string]optKind{
		"--after-context": optValue, "--before-context": optValue, "--context": optValue,
		"--max-count": optValue, "--label": optValue, "--binary-files": optValue, "--devices": optValue,
		"--directories": optValue, "--exclude": optValue, "--exclude-dir": optValue, "--exclude-from": optValue,
		"--include": optFile, "--file": optCode,
	},
}

var agSpec = flagSpec{
	script: true, values: "ABCmG",
	long: map[string]optKind{
		"--after": optValue, "--before": optValue, "--context": optValue, "--max-count": optValue,
		"--depth": optValue, "--ignore": optValue, "--ignore-dir": optValue, "--file-search-regex": optValue,
		"--path-to-ignore": optValue, "--pager": optValue,
	},
}

var awkSpec = flagSpec{
	script: true, values: "Fv", code: "f",
	long: map[string]optKind{"--field-separator": optValue, "--assign": optValue, "--file": optCode},
}

// The three share few letters: -p is ssh's port and scp's "keep the times",
// -B is ssh's interface and scp's batch mode.
var (
	sshSpec  = flagSpec{values: "BbcDEeFIiJLlmOopQRSWw"}
	scpSpec  = flagSpec{values: "cDFiJloPSX"}
	sftpSpec = flagSpec{values: "BbcDFiJloPRSsX"}
)

// envLoaderSpec reads the options of the env loaders (dotenv-cli, dotenvx,
// env-cmd): the files they load, the variables they set.
var envLoaderSpec = flagSpec{
	values: "efrcvp",
	long: map[string]optKind{
		"--file": optValue, "--environments": optValue, "--rc-file": optValue, "--convention": optValue,
	},
}

// usedNotShown are the options, of whatever command, whose value is a file
// the command loads for itself or writes, and shows none of: a kubeconfig, the
// key openssl or mkcert generates.
var usedNotShown = map[string]bool{
	"--kubeconfig": true, "-keyout": true, "-out": true, "-key-file": true, "--key-file": true,
	"-cert-file": true, "--cert-file": true,
}

// flagSpecs holds the commands whose options are read. Any other command has
// every literal word that is not an option taken as a path.
var flagSpecs = map[string]flagSpec{
	"grep": grepSpec, "egrep": grepSpec, "fgrep": grepSpec,
	"rg": {
		script: true, values: "ABCtTmjMrdE", code: "ef", files: "g",
		long: map[string]optKind{
			"--after-context": optValue, "--before-context": optValue, "--context": optValue,
			"--type": optValue, "--type-not": optValue, "--type-add": optValue, "--type-clear": optValue,
			"--max-count": optValue, "--threads": optValue, "--max-columns": optValue, "--replace": optValue,
			"--max-depth": optValue, "--encoding": optValue, "--sort": optValue, "--sortr": optValue,
			"--color": optValue, "--colors": optValue, "--path-separator": optValue, "--pre": optValue,
			"--pre-glob": optValue, "--max-filesize": optValue, "--engine": optValue,
			"--context-separator": optValue, "--field-match-separator": optValue,
			"--field-context-separator": optValue, "--ignore-file": optValue, "--dfa-size-limit": optValue,
			"--regex-size-limit": optValue, "--hyperlink-format": optValue,
			"--glob": optFile, "--iglob": optFile, "--file": optCode,
		},
	},
	"ag": agSpec, "ack": agSpec,
	"sed": {
		script: true, values: "l", code: "ef",
		long: map[string]optKind{"--line-length": optValue, "--file": optCode},
	},
	"awk": awkSpec, "gawk": awkSpec,
	"jq": {
		script: true, values: "L", code: "f",
		long: map[string]optKind{
			"--arg": optTwo, "--argjson": optTwo, "--slurpfile": optNamedFile, "--rawfile": optNamedFile,
			"--indent": optValue, "--from-file": optCode,
		},
	},
	"yq": {
		script: true, values: "Iop",
		long: map[string]optKind{
			"--indent": optValue, "--output-format": optValue, "--input-format": optValue,
			"--front-matter": optValue, "--from-file": optCode,
		},
	},
	"ssh": sshSpec, "scp": scpSpec, "sftp": sftpSpec,
	// -o and friends write or describe; -T sends the file.
	"curl": {
		values: "oHXAeumwx", files: "T",
		long: map[string]optKind{
			"--output": optValue, "--header": optValue, "--request": optValue, "--user-agent": optValue,
			"--referer": optValue, "--user": optValue, "--max-time": optValue, "--write-out": optValue,
			"--proxy": optValue, "--upload-file": optFile,
		},
	},
	// -x lists what to leave out of the archive.
	"zip": {values: "x"},
}

// interpreters run the program an -e, -c or -r option carries, as do shells.
var interpreters = map[string]bool{
	"python": true, "python3": true, "node": true, "deno": true, "bun": true, "perl": true, "ruby": true,
	"php": true, "bash": true, "sh": true, "zsh": true, "dash": true,
}

// printsCode are the interpreters whose -p evaluates its value and prints the
// result. perl and ruby have a -p too, which takes none.
var printsCode = map[string]bool{"node": true, "bun": true}

// isCodeFlag reports an interpreter's option whose value is a program: -e, -c
// or -r, alone or ending a cluster (`perl -pe`, `bash -lc`), and node's -p.
func isCodeFlag(name, flag string) bool {
	if len(flag) < 2 {
		return false
	}
	if printsCode[name] && (flag == "-p" || flag == "--print") {
		return true
	}
	return !strings.HasPrefix(flag, "--") && strings.ContainsAny(flag[len(flag)-1:], "ecr")
}

// read returns what the option word text is, with the value written in the
// same word, if any.
func (s flagSpec) read(name, text string) (kind optKind, value string, attached bool) {
	if flag, value, attached := strings.Cut(text, "="); usedNotShown[flag] {
		return optValue, value, attached
	}
	if name == "gh" {
		// `-Fbody=@notes.md` and `--field=body=@notes.md` send the file, as
		// `gh pr edit -Fnotes.md` does.
		if _, file, ok := strings.Cut(text, "=@"); ok {
			return optPath, file, true
		}
		if file, ok := strings.CutPrefix(text, "-F"); ok && file != "" {
			return optPath, file, true
		}
	}
	if strings.HasPrefix(text, "--") {
		flag, value, attached := strings.Cut(text, "=")
		switch {
		case flag == "--regexp" || flag == "--expression" || flag == "--eval":
			return optCode, value, attached
		case interpreters[name] && isCodeFlag(name, flag):
			return optCode, value, attached
		case strings.HasPrefix(flag, "--env-file"):
			// A program loading an env file for itself prints none of it.
			return optValue, value, attached
		case strings.HasPrefix(flag, "--exclude"), flag == "--ignore-pattern", flag == "--ignore-path":
			// What tar, rsync, grep or a linter is told to leave out is not read.
			return optValue, value, attached
		}
		if long, known := s.long[flag]; known {
			return long, value, attached
		}
		if attached {
			return optPath, value, true
		}
		return optNone, "", false
	}
	if interpreters[name] {
		if isCodeFlag(name, text) {
			return optCode, "", false
		}
		return optNone, "", false
	}
	// curl's `-d@body.json` posts the file, as `-Ffile=@x;type=text/plain` does.
	if _, file, ok := strings.Cut(text, "@"); ok && name == "curl" {
		file, _, _ = strings.Cut(file, ";")
		return optPath, file, true
	}
	for j := 1; j < len(text); j++ {
		switch c := text[j : j+1]; {
		case strings.Contains(s.code, c):
			kind = optCode
		case strings.Contains(s.files, c):
			kind = optFile
		case strings.Contains(s.values, c):
			kind = optValue
		default:
			continue
		}
		return kind, text[j+1:], j+1 < len(text)
	}
	return optNone, "", false
}

// envLoaders run a command with an env file loaded, printing none of it.
var envLoaders = map[string]bool{"dotenv": true, "dotenvx": true, "dotenv-cli": true, "env-cmd": true}

// runners launch a package's binary: `npx dotenv` runs dotenv.
var runners = map[string]bool{
	"npx": true, "pnpx": true, "bunx": true, "pnpm": true, "yarn": true, "bun": true, "npm": true,
}

// envPrinters are the env loaders' subcommands that print what a file holds.
var envPrinters = map[string]bool{"list": true, "get": true, "decrypt": true, "printenv": true, "keypair": true}

// runnerDepth is how many words after a runner are searched for the tool it
// launches: `pnpm exec dotenv`, `pnpm dlx vercel`.
const runnerDepth = 3

// envUse is what a call does with the env file it names.
type envUse int

const (
	// envOther is any other call: the file is an operand like the rest.
	envOther envUse = iota
	// envLoaded hands the file to a tool that loads it for the command that
	// follows and shows none of it: `dotenv -e .env.local tsx seed.ts`,
	// `npx env-cmd -f .env next dev`. That command's own words are still read.
	envLoaded
	// envFetched writes the file from a host: `vercel env pull .env.local`.
	envFetched
)

// usesEnv reads how a call uses the env file it names.
func usesEnv(c *shell.Call) envUse {
	var words []string
	for _, a := range c.Args {
		if !a.Literal || a.Text == "--" {
			break
		}
		if !strings.HasPrefix(a.Text, "-") {
			tool, _, _ := strings.Cut(path.Base(a.Text), "@")
			words = append(words, tool)
		}
	}
	if len(words) == 0 {
		return envOther
	}
	depth := 1
	if runners[words[0]] {
		depth += runnerDepth
	}
	for i, tool := range words[:min(depth, len(words))] {
		switch {
		case envLoaders[tool]:
			// `dotenv list` and `dotenvx get` print the values.
			if slices.ContainsFunc(words[i+1:], func(w string) bool { return envPrinters[w] }) {
				return envOther
			}
			return envLoaded
		case tool == "vercel" || tool == "vc":
			if len(words) > i+2 && words[i+1] == "env" && words[i+2] == "pull" {
				return envFetched
			}
			return envOther
		}
	}
	return envOther
}

// copiesTo are the commands whose last operand is where they write, which is
// not read: `cp .env.example .env` creates the secret from a template.
var copiesTo = map[string]bool{"cp": true, "mv": true, "ln": true, "install": true, "rsync": true}

// checkCall denies a call that reads, copies or overwrites a secret file.
func checkCall(req *hook.Request, c *shell.Call) (hook.Verdict, bool) {
	for _, target := range c.Reads {
		if target.Literal && secret(req, target.Text, c.Dir, true) {
			return denied("reads", target.Text, c.Dir), true
		}
	}
	for _, target := range c.Writes {
		if target.Literal && secret(req, target.Text, c.Dir, true) {
			return denied("writes over", target.Text, c.Dir), true
		}
	}
	name := c.Name()
	switch name {
	case "find":
		if pattern, reads := findReads(c.Args[1:]); reads {
			return denied("finds and reads", pattern, c.Dir), true
		}
	case "fd", "fdfind":
		if pattern, reads := fdReads(c.Args[1:]); reads {
			return denied("finds and reads", pattern, c.Dir), true
		}
	}
	use := usesEnv(c)
	if name == "" || namesOnly[name] || use == envFetched || listsNames(c) {
		return hook.Verdict{}, false
	}
	var paths []string
	switch {
	case copiesTo[name]:
		paths = copySources(req, c)
	case use == envLoaded:
		paths = readOperands(name, envLoaderSpec, c.Args[1:])
	default:
		paths = operands(name, c.Args[1:])
	}
	for _, p := range paths {
		dir := c.Dir
		if underARoot(dir, tempRoots) && strays(c, p) {
			// The word gets no credit for a scratch directory it may not be in.
			dir = ""
		}
		if secret(req, p, dir, readers[name]) {
			return denied(name+" reads", p, c.Dir), true
		}
	}
	return hook.Verdict{}, false
}

// listsNames reports a search that reads no local file: one told to print the
// names of the files it would search (`rg --files -g '.env*'`), or one that
// runs on GitHub.
func listsNames(c *shell.Call) bool {
	switch c.Name() {
	case "rg":
		return slices.ContainsFunc(c.Args[1:], func(a shell.Arg) bool { return a.Literal && a.Text == "--files" })
	case "gh":
		// `gh search code .env.local` searches GitHub for the words.
		return len(c.Args) > 1 && c.Args[1].Literal && c.Args[1].Text == "search"
	}
	return false
}

// findReads returns the name pattern of a find call that selects secret files
// and hands them to a command that reads them: `find . -name .env -exec cat {}
// +`. Listing or deleting what it finds reads nothing.
func findReads(args []shell.Arg) (pattern string, reads bool) {
	var patterns []string
	// The starting points come first, and can be the file itself.
	for _, a := range args {
		if !a.Literal || strings.HasPrefix(a.Text, "-") || a.Text == "(" || a.Text == "!" {
			break
		}
		patterns = append(patterns, a.Text)
	}
	for i := 0; i+1 < len(args); i++ {
		a, next := args[i], args[i+1]
		if !a.Literal || !next.Literal {
			continue
		}
		switch a.Text {
		case "-name", "-iname", "-path", "-ipath", "-wholename":
			patterns = append(patterns, next.Text)
		case "-regex", "-iregex":
			// A regex matches the whole path: `.*\.env` is any .env.
			patterns = append(patterns, regexMarks.Replace(strings.TrimPrefix(next.Text, ".*")))
		case "-exec", "-execdir", "-ok", "-okdir":
			reads = reads || !namesOnly[path.Base(next.Text)]
		}
	}
	for _, p := range patterns {
		if reads && isSecret(p, false) {
			return p, true
		}
	}
	return "", false
}

// regexMarks are the characters that anchor or escape in a pattern naming one
// file: `^\.env$` names .env.
var regexMarks = strings.NewReplacer("^", "", "$", "", `\`, "")

// fdReads is findReads for fd: `fd -H '^\.env$' -x cat`, `fd -e pem -X cat`.
func fdReads(args []shell.Arg) (pattern string, reads bool) {
	var patterns []string
	for i := 0; i < len(args) && !reads; i++ {
		a := args[i]
		if !a.Literal {
			continue
		}
		next, hasNext := "", i+1 < len(args) && args[i+1].Literal
		if hasNext {
			next = args[i+1].Text
		}
		switch a.Text {
		case "-x", "--exec", "-X", "--exec-batch":
			if !hasNext || namesOnly[path.Base(next)] {
				return "", false
			}
			reads = true
		case "-e", "--extension":
			if hasNext {
				patterns = append(patterns, "*."+strings.TrimPrefix(next, "."))
				i++
			}
		default:
			if !strings.HasPrefix(a.Text, "-") {
				patterns = append(patterns, a.Text, regexMarks.Replace(a.Text))
			}
		}
	}
	for _, p := range patterns {
		if reads && isSecret(p, false) {
			return p, true
		}
	}
	return "", false
}

// yqCommands are yq's subcommands, which come before its expression.
var yqCommands = map[string]bool{"eval": true, "e": true, "eval-all": true, "ea": true}

// operands returns the words of a call that name files it reads, as paths: the
// literal arguments, with option values split from their flags, minus the
// words that are code, patterns or exclusions.
func operands(name string, args []shell.Arg) []string {
	if name == "git" {
		return gitOperands(args)
	}
	return readOperands(name, flagSpecs[name], args)
}

// yqDataExts are the extensions of the documents yq converts. Given one word
// that ends in one and nothing else, yq prints that file: `yq -o json x.yaml`.
var yqDataExts = map[string]bool{
	".yaml": true, ".yml": true, ".json": true, ".toml": true, ".xml": true, ".properties": true,
	".csv": true, ".tsv": true, ".ini": true,
}

// globAlternatives expands the first `{a,b}` list of a glob into the globs it
// stands for; a glob with none is returned as it is.
func globAlternatives(glob string) []string {
	open := strings.Index(glob, "{")
	if open < 0 {
		return []string{glob}
	}
	width := strings.Index(glob[open:], "}")
	if width < 0 {
		return []string{glob}
	}
	var out []string
	for alt := range strings.SplitSeq(glob[open+1:open+width], ",") {
		out = append(out, glob[:open]+alt+glob[open+width+1:])
	}
	return out
}

// readOperands is operands for a command whose options spec describes.
func readOperands(name string, spec flagSpec, args []shell.Arg) []string {
	if name == "yq" && len(args) > 0 && args[0].Literal && yqCommands[args[0].Text] {
		args = args[1:]
	}
	var out []string
	add := func(text string) {
		if isPathWord(text) {
			out = append(out, text)
		}
	}
	// pattern says the next operand is the program or the pattern; script is
	// the word taken for it, and words counts the operands.
	pattern, options := spec.script, true
	script, words := "", 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			// What it is cannot be read, but an operand still takes the
			// pattern's place: in `grep "^$KEY=" .env` the file is .env.
			if !options || !strings.HasPrefix(strings.TrimLeft(a.Text, `"'`), "-") {
				pattern = false
				words++
			}
			continue
		}
		text := a.Text
		switch {
		case text == "" && name == "sed" && i > 0 && args[i-1].Literal && args[i-1].Text == "-i":
			// BSD sed's `-i ''`: an empty backup suffix, not the script.
			continue
		case options && text == "--":
			options = false
			continue
		case options && strings.HasPrefix(text, "-") && text != "-":
			kind, value, attached := spec.read(name, text)
			if !attached && i+1 < len(args) && args[i+1].Literal {
				value = args[i+1].Text
			}
			switch kind {
			case optCode:
				pattern = false
				if !attached {
					i++
				}
			case optValue:
				if !attached {
					i++
				}
				// zip's -x takes every word up to the next option.
				for name == "zip" && i+1 < len(args) && !strings.HasPrefix(args[i+1].Text, "-") {
					i++
				}
			case optTwo:
				i += 2
			case optNamedFile:
				i += 2
				if i < len(args) && args[i].Literal {
					add(args[i].Text)
				}
			case optFile:
				if !attached {
					i++
				}
				if !strings.HasPrefix(value, "!") {
					for _, glob := range globAlternatives(value) {
						add(glob)
					}
				}
			case optPath:
				add(value)
			case optNone:
			}
			continue
		case pattern:
			pattern = false
			script = text
			words++
			continue
		}
		words++
		// curl posts `@file` and `field=@file;type=...`, reads a form field
		// from `field=<file`, and fetches `file://` URLs; dd reads `if=file`.
		switch name {
		case "curl":
			if i := strings.IndexAny(text, "@<"); i == 0 || (i > 0 && text[i-1] == '=') {
				text, _, _ = strings.Cut(text[i+1:], ";")
			}
		case "dd":
			text = strings.TrimPrefix(text, "if=")
		default:
			if _, file, ok := strings.Cut(text, "=@"); ok {
				text = file
			}
		}
		add(strings.TrimPrefix(strings.TrimPrefix(text, "@"), "file://"))
	}
	if name == "yq" && words == 1 && yqDataExts[path.Ext(script)] {
		add(script)
	}
	return out
}

// copyValueOptions are the long options of the copy commands that take the
// next word, which is a pattern, a mode or a program and never a source:
// `rsync --exclude '.env*'` leaves env files where they are.
var copyValueOptions = map[string]bool{
	"--exclude": true, "--include": true, "--exclude-from": true, "--include-from": true, "--filter": true,
	"--files-from": true, "--rsh": true, "--rsync-path": true, "--chmod": true, "--chown": true,
	"--link-dest": true, "--compare-dest": true, "--copy-dest": true, "--backup-dir": true, "--suffix": true,
	"--log-file": true, "--partial-dir": true, "--temp-dir": true, "--max-size": true, "--min-size": true,
	"--timeout": true, "--port": true, "--info": true, "--debug": true, "--out-format": true,
	"--mode": true, "--owner": true, "--group": true,
}

// copyValueLetters are their short options that do the same, per command.
var copyValueLetters = map[string]string{
	"rsync": "efTBM", "install": "mogS", "cp": "S", "mv": "S", "ln": "S",
}

// copySources returns the files a cp, mv, ln, install or rsync call reads:
// every operand but the last, which is where it writes. When that place is
// itself a secret by name (`cp ../main/.env .env`, `mv .env .env.bak`) the
// call reads nothing as far as the session goes: the content is shown to no
// one and the new file is guarded like the old. A place that cannot be read,
// a directory, or another host proves no such thing.
func copySources(req *hook.Request, c *shell.Call) []string {
	name := c.Name()
	var words []shell.Arg
	// into is set by -t, which names the directory first and makes every
	// operand a source. rsync's -t is another option.
	into, options := false, true
	args := c.Args[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		text := a.Text
		if !a.Literal {
			text = strings.TrimLeft(text, `"'`)
		}
		switch {
		case options && a.Literal && text == "--":
			options = false
		case options && strings.HasPrefix(text, "--target-directory"):
			into = true
			if !strings.Contains(text, "=") {
				i++
			}
		case options && strings.HasPrefix(text, "--"):
			if copyValueOptions[text] {
				i++
			}
		case options && strings.HasPrefix(text, "-") && text != "-":
			last := text[len(text)-1:]
			switch {
			case name != "rsync" && strings.Contains(text, "t"):
				into = true
				if last == "t" {
					i++
				}
			case strings.Contains(copyValueLetters[name], last):
				i++
			}
		default:
			words = append(words, a)
		}
	}
	if !into && len(words) > 0 {
		place := words[len(words)-1]
		words = words[:len(words)-1]
		if place.Literal && isPathWord(place.Text) && !strings.Contains(place.Text, ":") &&
			secret(req, place.Text, c.Dir, true) {
			return nil
		}
	}
	var out []string
	for _, w := range words {
		if w.Literal && isPathWord(w.Text) {
			out = append(out, w.Text)
		}
	}
	return out
}

// gitTextFlags take a value that is prose or a pattern, never a path the call
// shows.
var gitTextFlags = map[string]bool{
	"-m": true, "--message": true, "--author": true, "--grep": true, "-S": true, "-G": true,
	"--format": true, "--pretty": true, "-n": true,
}

// gitSummaryFlags make diff, show and log print file names and counts in place
// of content.
var gitSummaryFlags = map[string]bool{
	"--stat": true, "--name-only": true, "--name-status": true, "--numstat": true, "--shortstat": true,
	"--quiet": true,
}

// isGitPatchFlag reports an option that makes log print content: -p, a
// context width (-U3), a combined diff (-c, --cc) or a line range (-L), alone
// or in a cluster (`-1p`, `-pU3`).
func isGitPatchFlag(text string) bool {
	switch {
	case strings.HasPrefix(text, "--"):
		return text == "--cc" || strings.HasPrefix(text, "--patch") || strings.HasPrefix(text, "--unified")
	case !strings.HasPrefix(text, "-"):
		return false
	}
	return strings.HasPrefix(text, "-L") || strings.ContainsAny(text, "pucU")
}

// isMessageCluster reports commit's short options ending in the message
// flag, which takes the next word: `-am`, `-sam`.
func isMessageCluster(text string) bool {
	return len(text) > 2 && !strings.HasPrefix(text, "--") && strings.HasPrefix(text, "-") && strings.HasSuffix(text, "m")
}

// gitOperands returns the paths a git call shows or records. A `rev:path`
// word names the path after the colon. A call that prints only names -- `log`
// without -p, `diff --stat` -- has none. `git grep` is read as grep is.
func gitOperands(args []shell.Arg) []string {
	var out []string
	sub := ""
	patch, summary := false, false
	// revPath adds the path of a `rev:path` word.
	revPath := func(text string) {
		if _, after, ok := strings.Cut(text, ":"); ok && !strings.Contains(text, "://") {
			text = after
		}
		if isPathWord(text) {
			out = append(out, text)
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			// `"$SHA":.env` still writes out the path it shows.
			if j := strings.LastIndex(a.Text, ":"); sub != "" && j >= 0 && !strings.HasPrefix(strings.TrimLeft(a.Text, `"'`), "-") {
				revPath(strings.Trim(a.Text[j+1:], `"'`))
			}
			continue
		}
		switch {
		case sub == "" && (a.Text == "-C" || a.Text == "-c"):
			i++
		case gitTextFlags[a.Text], sub == "commit" && isMessageCluster(a.Text):
			i++
		case sub != "" && isGitPatchFlag(a.Text):
			patch = true
			// `-L1,5:file` names the file whose lines it prints.
			if strings.HasPrefix(a.Text, "-L") {
				revPath(a.Text)
			}
		case gitSummaryFlags[a.Text]:
			summary = true
		case strings.HasPrefix(a.Text, "-"):
		case sub == "":
			sub = a.Text
			switch {
			case gitNamesOnly[sub]:
				return nil
			case sub == "grep":
				return operands("grep", args[i+1:])
			}
		default:
			revPath(a.Text)
		}
	}
	if !patch && (summary || sub == "log") {
		return nil
	}
	return out
}

// isPathWord reports whether text could be a file's path: one word with none
// of the characters that make it code, prose, an assignment or a URL. `[]`
// and `].` mark a query expression (`Items[].Key`, `.tree[0].path`).
func isPathWord(text string) bool {
	return text != "" && !strings.ContainsAny(text, "$`;&|<>(){}!\\\"'=,") &&
		!strings.Contains(text, "[]") && !strings.Contains(text, "].") &&
		strings.IndexFunc(text, unicode.IsSpace) < 0 && !wholeURL.MatchString(text)
}

// deniedProcessEnv says what to read about a process in place of its
// environment, which has no template to point at.
func deniedProcessEnv(p string) hook.Verdict {
	return hook.Denied(fmt.Sprintf("Blocked: %q is a process's whole environment, tokens included, and filtering "+
		"the output does not change what is read. Nothing was run. To tell what a process is, read its directory "+
		"(`readlink /proc/PID/cwd`), command line (`ps -o args= -p PID`) or ports (`ss -ltnp`). For a variable you "+
		"started it with, look at the command or script that did, or have that print it to a log.", p))
}

// denied is the verdict on a Bash call that reads or overwrites p, a path as
// written by a call running in dir.
func denied(action, p, dir string) hook.Verdict {
	if abs, ok := resolve(p, dir, ""); ok && isProcessEnv(abs) {
		return deniedProcessEnv(p)
	}
	return hook.Denied(fmt.Sprintf("Blocked: this command %s the credential file %q. Reading, copying, sourcing "+
		"or overwriting a secret is not allowed, and nothing was run. Use the .example/.sample/.template "+
		"variant, or load the value through your secret manager. Naming the file is fine: ls, stat, test -f, "+
		"rm and `git status` run. If %q is not a file here but a pattern or code, pass it through the "+
		"command's own option for that (`rg -e`, `sed -e`) or put the script in a file.", action, p, p))
}
