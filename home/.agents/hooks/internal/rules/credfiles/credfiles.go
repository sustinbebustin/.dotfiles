// Package credfiles guards credential files. Read/Edit/Write/Grep are checked
// by their path argument; for Bash, every command argument and every
// redirection target is classified, so `cat .env`, `cp ~/.aws/credentials
// /tmp`, `source .env`, and `tr a b < .env` are all caught.
//
// What that does not reach: a path that only ever appears as a variable
// assignment value or in a loop or case word list is not inspected, because
// the walk visits call arguments and redirects rather than every Word.
//
// Paths that are acted on fall into two tiers. Credential material -- env files, private keys,
// ~/.aws/credentials, .netrc, anything under ~/.ssh or ~/.gnupg -- is denied
// outright. Config files that merely tend to carry a token (.npmrc, ~/.kube,
// Terraform state) are sent to the human as an ask, because they are also
// edited routinely and a hard block would be wrong more often than right.
//
// Example variants (.env.example, .sample, .template) and public key material
// (*.pub, known_hosts, authorized_keys, certificates) stay allowed so the
// documented shape of a config remains readable. The example markers do not
// carry inside a credential directory; see classify. So do the system apt
// keyrings, mws's generated port lease, and quoted regex words that only look
// like a path, including a wholly quoted `^`-anchored one (see
// isAnchoredRegex). A Bash word holding whitespace is also classified field by
// field (see wordTier), so a sentence for echo is not one file name.
//
// In a test fixture directory (fixtures, __fixtures__, testdata) the name-word
// heuristics are relaxed as in a configured relaxed root; see inFixtureDir.
// The accepted cost: a real secret saved there under a vocabulary name
// (fixtures/credentials.json) is not caught by its name.
//
// For Bash, an operand that names a file only to keep it out of a search -- an
// rg exclusion glob, a negated find name test -- is skipped, and so is a sed
// script made only of s commands; see unreadOperands. Any other
// sed script is classified piece by piece, since it can open a file it names
// (`1r .env`, `s/x/cat .env/e`). The cost is accepted: a sed address that
// mentions an env-like word (`sed -n '/process.env.X/p'`) is denied too.
//
// Skipped on the same footing are words a command takes as a program or as
// text, never as a file to open: rg's pattern, the query expression of jq, gh
// and aws, esbuild's --define, a git commit message, a git pathspec that
// excludes, and the operands of the git subcommands that print names only
// (unread.go). None applies when
// the command may have redefined the name it is keyed on. The accepted cost is
// the one a sed s command already carried: such a word can print a file name
// for a later command to open (`jq -rn '".env"' | xargs cat`). Where the word
// is the secret's own name (`git ls-files .env`), it is skipped only while the
// output goes to the terminal.
//
// A word holding a variable is relaxed, in a fixture directory or relaxed
// root, only when the command pins that variable to one literal value (see
// shellast.Census.WordText); what is classified stays the word's literal text.
package credfiles

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"

	"agent-hooks/internal/hook"
	"agent-hooks/internal/shellast"
)

// Name identifies this rule to the dispatcher.
const Name = "block-credential-files"

// tier is how sensitive a path is: nothing to act on, worth a human's
// approval, or never allowed.
type tier int

const (
	tierNone tier = iota
	tierSensitive
	tierSecret
)

// Check inspects whichever surface the tool exposes: a path for the file tools,
// the whole command for Bash.
func Check(req *hook.Request) hook.Verdict {
	relaxed := relaxedIn(req)
	switch req.ToolName {
	case "Read", "Edit", "Write", "Grep":
		return checkPath(req.ToolName, req.FilePath, relaxed(req.FilePath))
	case "Bash":
		return checkBash(req, relaxed)
	}
	return hook.Allowed()
}

// relaxedIn returns whether a path named in req lies in a test fixture
// directory (see inFixtureDir) or under one of the configured relaxed roots,
// where the name-word heuristics are skipped (see classifyIn).
//
// Only a plain path is relaxed. Its cleaned text is what the shell hands the
// command only when nothing in it expands or separates: a brace list climbs
// out (`testdata/{x,..}/secrets.json` reaches ./secrets.json while path.Clean
// keeps `{x,..}` as one component), a glob can match a symlink, and a word
// that is code for eval or ssh (`cd${IFS}/testdata/;cat${IFS}secrets.json`)
// names other files than its own parents suggest.
func relaxedIn(req *hook.Request) func(string) bool {
	underRoot := underRelaxedRoot(req)
	return func(p string) bool {
		return plainPath(p) && (inFixtureDir(p) || underRoot(p))
	}
}

// plainPath reports whether p holds none of the characters the shell
// expands, separates commands with, or splits words on.
func plainPath(p string) bool {
	return !strings.ContainsAny(p, "{}*?[]$`;&|<>()!\\") && strings.IndexFunc(p, unicode.IsSpace) < 0
}

// fixtureDirs are the directories test fixtures conventionally live in. A
// fixture is fake by construction, and its name says what it stands in for
// (app-token.json, client-credentials.json), so the name words prove nothing
// there.
var fixtureDirs = map[string]bool{"fixtures": true, "__fixtures__": true, "testdata": true}

// inFixtureDir reports whether p, once cleaned, has a fixtureDirs directory
// among its parents. Cleaning first keeps `fixtures/../secrets.json` out.
func inFixtureDir(p string) bool {
	return touchesAnyDir(path.Dir(path.Clean(strings.TrimSpace(p))), fixtureDirs)
}

// underRelaxedRoot returns whether a path named in req lies under one of the
// configured relaxed roots. A relative path must lie under one from every
// directory the tool may run in (see workDirs); one that cannot be placed is
// never relaxed.
func underRelaxedRoot(req *hook.Request) func(string) bool {
	roots := req.Config.RelaxedCredRoots
	if len(roots) == 0 {
		return func(string) bool { return false }
	}
	home, _ := os.UserHomeDir()
	dirs := workDirs(req)
	return func(p string) bool {
		targets, ok := resolve(strings.TrimSpace(p), dirs, home)
		if !ok {
			return false
		}
		for _, abs := range targets {
			if !underARoot(abs, roots) {
				return false
			}
		}
		return true
	}
}

func underARoot(abs string, roots []string) bool {
	for _, root := range roots {
		if abs == root || strings.HasPrefix(abs, root+"/") {
			return true
		}
	}
	return false
}

// workDirs returns the directories a relative path in req may be relative to:
// the cwd, and for Bash every directory a cd in the command may move to. nil
// means unknown.
func workDirs(req *hook.Request) []string {
	if file, ok := req.Shell.File(); ok {
		dirs, _ := shellast.WorkDirs(file, req.Cwd)
		return dirs
	}
	if !path.IsAbs(req.Cwd) {
		return nil
	}
	return []string{path.Clean(req.Cwd)}
}

// resolve turns p into the absolute, cleaned paths it may name: "~" expands to
// home, and a relative path joins each of dirs. ok is false when the needed
// base is unknown.
func resolve(p string, dirs []string, home string) ([]string, bool) {
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"):
		if home == "" {
			return nil, false
		}
		return []string{path.Clean(home + p[1:])}, true
	case path.IsAbs(p):
		return []string{path.Clean(p)}, true
	case len(dirs) == 0:
		return nil, false
	}
	out := make([]string, len(dirs))
	for i, d := range dirs {
		out[i] = path.Join(d, p)
	}
	return out, true
}

// verbs describes what each tool would do to the file, so the reason names the
// action that was actually attempted.
var verbs = map[string]string{
	"Read":  "Reading",
	"Edit":  "Editing",
	"Write": "Writing to",
	"Grep":  "Searching",
}

func checkPath(tool, p string, relaxed bool) hook.Verdict {
	verb, ok := verbs[tool]
	if !ok {
		verb = "Accessing"
	}
	switch classifyIn(p, relaxed) {
	case tierSecret:
		return hook.Denied(fmt.Sprintf("%s credential files is blocked for security. Use the .example/.sample/.template variant, or load the value through your secret manager. (path: %s)", verb, p))
	case tierSensitive:
		return hook.Asked(fmt.Sprintf("%s %s needs approval: this file commonly holds an auth token. Allow only if you know this copy carries no secret.", verb, p))
	}
	return hook.Allowed()
}

// classify decides the tier of a path from its basename and its directory
// components. Directory components matter because the filename alone is often
// innocuous -- `credentials`, `config` -- and only the enclosing `.aws` or
// `.ssh` makes it a secret.
func classify(p string) tier { return classifyIn(p, false) }

// classifyIn is classify with the name-word heuristics optionally relaxed. In
// a relaxed root the words a file is named after -- secret, credential, token,
// id_*, a bare `credentials` -- no longer make it a secret, because there they
// are the project's own vocabulary (an AWS emulator's Secrets Manager models,
// an SDK's credentials package). Everything that is credential material by
// location or format stays denied: the secret directories, env files, key
// extensions and the unambiguous dotfile names.
func classifyIn(p string, relaxed bool) tier {
	if p == "" {
		return tierNone
	}
	// A URL's query and fragment are not part of the path it names, and a `?`
	// there would otherwise read as a glob (`trees/master?recursive=1`). Only
	// a word that is a URL through and through counts: a script handed to ssh
	// or `python -c` can hold a URL and then a secret path in one word.
	if wholeURL.MatchString(p) {
		if q := strings.IndexAny(p, "?#"); q >= 0 {
			p = p[:q]
		}
	}
	cleaned := path.Clean(strings.TrimSpace(p))
	base := path.Base(cleaned)
	switch base {
	case "", ".", "..", "/":
		return tierNone
	}
	// Public key material is exempt wherever it sits; that is what keeps
	// ~/.ssh/id_rsa.pub readable despite the directory around it.
	if isPublicMaterial(base) {
		return tierNone
	}
	// A credential directory outranks the example markers. Nothing inside
	// ~/.ssh or ~/.aws is a template, so honouring the marker there would make
	// `cp id_rsa id_rsa.template` a one-command way out of the rule.
	if touchesAnyDir(cleaned, secretDirs) {
		return tierSecret
	}
	if isSafeVariant(base) || isPublicKeyring(cleaned) || generatedEnvFiles[base] || isPattern(base) {
		return tierNone
	}
	if looksLikeEnv(base) || globNamesEnv(base) || hasSecretExt(base) {
		return tierSecret
	}
	if relaxed {
		if isUnambiguousSecretName(base) || globNamesSecret(base, unambiguousSecretNames) {
			return tierSecret
		}
	} else if isSecretName(base) || globNamesSecret(base, secretNames) {
		return tierSecret
	}
	if isSensitiveName(base) || touchesAnyDir(cleaned, sensitiveDirs) {
		return tierSensitive
	}
	return tierNone
}

// wholeURL matches a word that is a single URL: a scheme, then nothing a shell
// command line would separate words or statements with.
var wholeURL = regexp.MustCompile("^[A-Za-z][A-Za-z0-9+.-]*://[^\\s'\";&|<>()`]*$")

// looksLikeEnv reports whether base names an env file: `.env`, `.envrc`,
// `.env.local`, `.env-staging`, `prod.env`, `app.env.local`. The comparison is
// case-insensitive; `PROD.ENV` holds the same secrets on the case-preserving
// filesystems this runs on.
//
// The leading-dot `.env*` prefix deliberately covers direnv's `.envrc` and any
// other `.env`-prefixed dotfile: those carry secrets just like `.env` does, so
// matching the exact name `.env` alone would leave a hole.
func looksLikeEnv(base string) bool {
	lower := strings.ToLower(base)
	if strings.HasPrefix(lower, ".env") {
		return true
	}
	if strings.HasSuffix(lower, ".env") {
		return true
	}
	if strings.Contains(lower, ".env.") || strings.Contains(lower, ".env-") {
		return true
	}
	return false
}

// envSamples are the env file names a pattern is tried against.
var envSamples = []string{".env", ".envrc", ".env.local"}

// minEnvGlobPrefix is the shortest literal prefix a pattern must have before
// it is read as aiming at an env file: `.e`. `.*` names every dotfile, and is
// as often a regex as a glob.
const minEnvGlobPrefix = 2

// globNamesEnv reports whether base is a filename pattern that matches an env
// file without spelling the `.env` looksLikeEnv goes by: `cat .en*` and
// `cat .e?v` read .env as surely as naming it.
func globNamesEnv(base string) bool {
	if i := strings.IndexAny(base, "*?["); i < minEnvGlobPrefix {
		return false
	}
	lower := strings.ToLower(base)
	for _, sample := range envSamples {
		if ok, err := path.Match(lower, sample); err == nil && ok {
			return true
		}
	}
	return false
}

// minGlobPrefix is the shortest literal prefix a pattern must have before it is
// read as aiming at a credential name. Below it a pattern is too broad to say
// anything: `c*` matches most of a source tree, not just `credentials`.
const minGlobPrefix = 3

// globNamesSecret reports whether base is a filename pattern whose literal part
// can only be reaching for a credential file. `cat credential*` reads
// ~/.aws/credentials as surely as naming it, but the truncated token matches
// none of the name checks, which compare whole basenames.
//
// Only secretNames are measured against. The other secret checks already handle
// their own patterns: a `.env*` or `id_*` pattern still carries the prefix they
// match on, and an extension pattern like `*.pem` still ends in the extension.
func globNamesSecret(base string, names map[string]bool) bool {
	i := strings.IndexAny(base, "*?[")
	if i < 0 {
		return false
	}
	prefix := strings.ToLower(base[:i])
	if len(prefix) < minGlobPrefix {
		return false
	}
	for name := range names {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// secretNames are basenames that are credential material wherever they appear.
// Every entry has to be a name nothing else plausibly carries, because checkBash
// classifies each call argument without knowing whether it is a path: an
// ordinary English word here denies it as a grep pattern too. That is why
// `identity` -- OpenSSH's alternate default private key name -- is absent. It
// lives in ~/.ssh, which secretDirs already denies wholesale, so listing it by
// name added no real coverage while blocking every directory and search term
// called identity.
var secretNames = map[string]bool{
	"credentials":      true, // aws, and the conventional name elsewhere
	"credentials.json": true,
	"credentials.yml":  true,
	"credentials.yaml": true,
	".credentials":     true,
	".git-credentials": true,
	".netrc":           true,
	"_netrc":           true,
	".authinfo":        true,
	".pgpass":          true,
	".my.cnf":          true,
	".htpasswd":        true,
	".dockercfg":       true,
	"shadow":           true, // /etc/shadow
	"master.key":       true, // rails
	"secring.gpg":      true,
	".s3cfg":           true,
	".boto":            true,
	".rclone.conf":     true,
}

// vocabularyNames are the secretNames that double as ordinary domain words, so
// a relaxed root stops treating them as secrets (see classifyIn).
var vocabularyNames = map[string]bool{
	"credentials":      true,
	"credentials.json": true,
	"credentials.yml":  true,
	"credentials.yaml": true,
}

// unambiguousSecretNames are the secretNames still denied in a relaxed root.
var unambiguousSecretNames = func() map[string]bool {
	m := make(map[string]bool, len(secretNames))
	for name := range secretNames {
		if !vocabularyNames[name] {
			m[name] = true
		}
	}
	return m
}()

func isUnambiguousSecretName(base string) bool {
	return unambiguousSecretNames[strings.ToLower(base)]
}

// secretWords name a file after what it holds. They only count on data-ish
// files: `token` on its own is an everyday grep argument, and `token.ts` is
// source code, but `tokens.json` is a credential store.
var secretWords = []string{
	"secret", "credential", "password", "passwd", "apikey", "api_key",
	"api-key", "token", "privatekey", "private_key", "private-key",
}

// dataExts are the formats a credential actually gets stored in.
var dataExts = map[string]bool{
	".json": true, ".yaml": true, ".yml": true, ".toml": true,
	".ini": true, ".conf": true, ".cfg": true, ".txt": true,
	".csv": true, ".xml": true, ".properties": true, ".plist": true,
}

// secretExts are formats that are key material by definition.
var secretExts = map[string]bool{
	".pem": true, ".key": true, ".p12": true, ".pfx": true, ".jks": true,
	".keystore": true, ".ppk": true, ".kdbx": true, ".keytab": true,
	".gpg": true, ".pkcs12": true, ".asc": true, ".ovpn": true,
	".enc": true, // sops/ansible-vault ciphertext; the plaintext name it shadows
}

// sshKeyPrefixes are the OpenSSH default private key names, `id_<type>`; the
// _sk security-key variants and renamed copies (`id_rsa.old`) share them.
var sshKeyPrefixes = []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_xmss"}

// isSSHKeyName reports a private key by name: a default name, or any other
// `id_` name with no extension, which is how deploy and CI keys are named
// (`id_deploy`). An `id_` word with an extension or a `|` in it is a doc page
// or a search pattern (`id_root-user.md`, `id_string|Exception`). The public
// half ends in `.pub` and is exempted before this runs.
func isSSHKeyName(lower string) bool {
	for _, prefix := range sshKeyPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return strings.HasPrefix(lower, "id_") && path.Ext(lower) == "" && !strings.Contains(lower, "|")
}

func isSecretName(base string) bool {
	lower := strings.ToLower(base)
	if secretNames[lower] || isSSHKeyName(lower) {
		return true
	}
	if !dataExts[fileExt(lower)] {
		return false
	}
	for _, word := range secretWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func hasSecretExt(base string) bool {
	return secretExts[fileExt(base)]
}

// fileExt returns base's lowercased extension, or "" when what follows the last
// dot is not one. checkBash classifies every argument, and a jq filter
// (`... | .key`) or a regex (`cert-[0-9]+\.pem`) ends in what path.Ext reads as
// an extension: a `|` anywhere, or whitespace or a backslash right before the
// dot, marks the word as an expression rather than a file name.
func fileExt(base string) string {
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if strings.Contains(base, "|") || strings.HasSuffix(stem, `\`) ||
		strings.TrimRightFunc(stem, unicode.IsSpace) != stem {
		return ""
	}
	return strings.ToLower(ext)
}

// sensitiveNames hold tokens often enough to warrant a prompt, but are also
// ordinary config that gets edited by hand.
var sensitiveNames = map[string]bool{
	".npmrc":       true,
	"auth.ini":     true, // pnpm's token file, ~/.config/pnpm/auth.ini
	".pypirc":      true,
	".gemrc":       true,
	".terraformrc": true,
	"kubeconfig":   true,
	".pip.conf":    true,
}

func isSensitiveName(base string) bool {
	lower := strings.ToLower(base)
	if sensitiveNames[lower] {
		return true
	}
	// Terraform state inlines resource attributes, passwords included.
	if strings.HasSuffix(lower, ".tfstate") || strings.HasSuffix(lower, ".tfstate.backup") {
		return true
	}
	if strings.HasSuffix(lower, ".tfvars") || strings.HasSuffix(lower, ".tfvars.json") {
		return true
	}
	return false
}

// secretDirs make every file beneath them credential material, whatever the
// file is called.
var secretDirs = map[string]bool{
	".ssh":        true,
	".aws":        true,
	".gnupg":      true,
	".azure":      true,
	"gcloud":      true, // ~/.config/gcloud
	".chef":       true,
	".subversion": true,
}

// sensitiveDirs hold registry and cluster credentials next to plain config.
var sensitiveDirs = map[string]bool{
	".docker": true,
	".kube":   true,
}

// touchesAnyDir reports whether any component of cleaned names a directory in
// dirs. The last component counts too: `grep -r BEGIN ~/.ssh` and
// `tar -czf /tmp/x.tgz ~/.aws` name the directory itself and read every key in
// it, so checking only the parent components would miss the broadest read of
// all.
func touchesAnyDir(cleaned string, dirs map[string]bool) bool {
	for part := range strings.SplitSeq(cleaned, "/") {
		if dirs[strings.ToLower(part)] {
			return true
		}
	}
	return false
}

func isSafeVariant(base string) bool {
	for _, marker := range []string{".example", ".sample", ".template", ".dist"} {
		if strings.HasSuffix(base, marker) || strings.Contains(base, marker+".") {
			return true
		}
	}
	return false
}

// publicKeyringDirs are the system directories apt reads repository signing
// keys from. They hold public keys only, in the .gpg and .asc formats that are
// otherwise key material by extension.
var publicKeyringDirs = []string{"/usr/share/keyrings/", "/etc/apt/keyrings/", "/etc/apt/trusted.gpg.d/"}

func isPublicKeyring(cleaned string) bool {
	for _, dir := range publicKeyringDirs {
		if strings.HasPrefix(cleaned, dir) {
			return true
		}
	}
	return false
}

// generatedEnvFiles are env-named files a tool renders from tracked config, so
// they hold nothing a checkout does not already show. mws writes its port
// lease (MWS_SLOT, MWS_PORT_*, the .mws.toml [vars]) to .mws-ports.env. The
// match is the exact name: a copy beside it (.mws-ports.env.local) is
// hand-made and stays a secret.
var generatedEnvFiles = map[string]bool{".mws-ports.env": true}

// isPattern reports a word that is a search pattern rather than a file name: a
// regex alternation (`UPDATE|process.env`) or escape (`^\.env`). A `|` or `\`
// survives in the word only when quoted -- the shell splits an unquoted `|`
// into a pipe and LitText strips an unquoted escape -- and no credential file
// is named with either, so the real file behind the pattern is never what the
// word names.
func isPattern(base string) bool {
	return strings.ContainsAny(base, `|\`)
}

// isPublicMaterial exempts the halves of a keypair that are meant to be shared,
// plus the SSH bookkeeping files that sit beside private keys.
func isPublicMaterial(base string) bool {
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".pub") {
		return true
	}
	switch {
	case strings.HasPrefix(lower, "known_hosts"), strings.HasPrefix(lower, "authorized_keys"):
		return true
	}
	switch path.Ext(lower) {
	case ".crt", ".cer", ".csr", ".pub":
		return true
	}
	return false
}

// checkBash inspects any command that references a credential path, whether as
// a command argument (`cat .env`, `xxd .envrc`, `cp ~/.aws/credentials /tmp`,
// `source .env`) or as a redirection target (`tr a b < .env`). There is
// intentionally no allowlist of "reader" commands: enumerating every binary
// that can read a file is a losing game, and there is no benign reason for a
// command to name a secret.
func checkBash(req *hook.Request, relaxed func(string) bool) hook.Verdict {
	file, ok := req.Shell.File()
	if !ok {
		if req.Shell.Status() != shellast.Unparseable {
			return hook.Allowed()
		}
		// Unparseable: fail CLOSED if the raw text names a credential path.
		// Better to over-block a malformed command than to leak on a parse
		// edge case the AST walk would have caught.
		if worst, _ := rawWorstTier(req.Command); worst == tierSecret {
			return hook.Denied("This command references a credential file but could not be parsed safely, so it is blocked. Use the .example/.sample/.template variant, or load the value through your secret manager.")
		}
		return hook.Allowed()
	}

	facts := gatherFacts(file, req.Command)
	found := tierNone
	var foundPath string
	// foundInText reports that foundPath was read out of a longer text: a
	// script or sentence in one word, or a sed program.
	foundInText := false
	consider := func(lit string, relaxed func(string) bool, program bool) {
		if t, name, inText := wordTier(lit, relaxed); t > found {
			found, foundPath, foundInText = t, name, inText || program
		}
	}
	// WordLit drops a word's expansions, so `fixtures/$X/secrets.json` would
	// read as a fixture whatever X climbs to. Such a word is relaxed only when
	// the census pins every variable in it to one literal value, and then by
	// where the whole path lies; what is classified stays its literal text.
	considerWord := func(w *syntax.Word) {
		lit := shellast.WordLit(w)
		if shellast.IsLiteral(w) {
			consider(lit, relaxed, false)
			return
		}
		full, known := facts.vars.WordText(w)
		consider(lit, func(string) bool { return known && relaxed(full) }, false)
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		if found == tierSecret {
			return false
		}
		switch x := n.(type) {
		case *syntax.CallExpr:
			skip, programs := unreadOperands(x, facts)
			for _, arg := range x.Args {
				if !skip[arg] && !isAnchoredRegex(arg) {
					considerWord(arg)
				}
			}
			for _, p := range programs {
				for _, piece := range programPieces(p) {
					consider(piece, relaxed, true)
				}
			}
		case *syntax.Redirect:
			considerWord(x.Word)
		}
		return true
	})
	return bashVerdict(found, foundPath, foundInText)
}

// wordTier classifies one command word and returns the worst tier found with
// the text that reached it. A trailing `:` or `,` is prose punctuation and is
// dropped; no credential file is named with one. inText reports that the word
// is more than a name -- it holds whitespace or code -- so what was found is
// one piece of it.
//
// A word holding whitespace -- a sentence for echo, a script for an
// interpreter -- is classified field by field, so an example marker at its end
// (`"... missing in .env.example:"`) neither hides an env file named earlier
// (`"open('.env.prod') # .env.example"`) nor makes a sentence that merely
// mentions one (`"   .env.example missing in infra:"`) read as a file. Every
// other signal classify reads -- an env-file affix, a secret directory, a key
// extension or name -- sits inside one field, so the fields see it. The one
// that can span fields, a secret word in a name with a data extension
// (`"my secret notes.txt"`), is also checked on the whole word.
func wordTier(lit string, relaxed func(string) bool) (worst tier, name string, inText bool) {
	trim := func(s string) string { return strings.TrimRight(s, ":,") }
	note := func(t tier, s string) {
		if t > worst {
			worst, name = t, s
		}
	}
	whole := trim(lit)
	if strings.IndexFunc(lit, unicode.IsSpace) < 0 {
		if !isCodeField(whole) {
			note(classifyIn(whole, relaxed(whole)), whole)
			// A brace list is several words to the command, and only the last
			// reaches the basename checks above: `{x,.env}`.
			if strings.Contains(whole, "{") {
				for _, alt := range strings.FieldsFunc(whole, func(r rune) bool { return strings.ContainsRune("{},", r) }) {
					note(classify(alt), alt)
				}
			}
			return worst, name, false
		}
		for _, piece := range programPieces(whole) {
			note(classify(piece), piece)
		}
		return worst, name, true
	}
	if isSecretName(whole) {
		note(tierSecret, whole)
	}
	for field := range strings.FieldsSeq(lit) {
		f := trim(field)
		if !isCodeField(f) {
			note(classifyIn(f, relaxed(f)), f)
			continue
		}
		for _, piece := range programPieces(f) {
			note(classify(piece), piece)
		}
	}
	return worst, name, true
}

// isCodeField reports a word, or a field of a spaced word, that is code rather
// than a name: it holds a statement separator, redirect, call or quote. Its suffix
// says nothing about what it reads -- `readFileSync('.env.local');s.example`
// and `cat<~/.ssh/id_rsa;:<x.pub` end in an example marker and a public key
// extension -- so it is classified piece by piece instead (see
// programPieces). A search pattern (`(process\.env|x)`) keeps the exemption
// isPattern gives it, as the whole word did before it was split.
func isCodeField(f string) bool {
	return strings.ContainsAny(f, ";&<>()'\"`$") && !isPattern(f)
}

// isAnchoredRegex reports a word that is wholly one quoted, plain string
// starting with `^`: a search pattern anchored to the start of a line
// (`'^./.dev.env'`), not a file name. Quoted, the `^` reaches the command as
// written, and no credential file sits under a directory whose name starts
// with one. Unquoted, zsh's extendedglob reads `^x` as a glob, so that word is
// classified. So is one holding whitespace, an expansion or a command
// separator: it may be code for eval, ssh or trap (`eval '^x; cat .env'`),
// where the `^x` is just a failing command before the real one.
func isAnchoredRegex(w *syntax.Word) bool {
	if len(w.Parts) != 1 || !shellast.IsLiteral(w) {
		return false
	}
	switch w.Parts[0].(type) {
	case *syntax.SglQuoted, *syntax.DblQuoted:
	default:
		return false
	}
	text := shellast.WordLit(w)
	return strings.HasPrefix(text, "^") && !strings.ContainsAny(text, ";&|<>()$`{}") &&
		strings.IndexFunc(text, unicode.IsSpace) < 0
}

// unreadOperands returns the words of c that name a file without anything
// reading it, and so are not classified:
//
//   - the script a nested shell runs, which is a program rather than a path
//     operand and is classified on its own as a derived request (`sh -c 'cat
//     .env'` would otherwise name a file called "cat .env");
//   - an exclusion glob given to rg (`-g '!.env'`) or a negated find name test
//     (`-not -name .env`), which keep the file out of what the tool reads;
//   - a sed script made only of plain s commands (`s/x/process.env.X/g`),
//     which edits the pattern space and opens no file (see sedScripts);
//   - the pattern rg searches for (see rgPatterns), the query expression of
//     jq, gh and aws (see jqFilter, ghExpression, awsQuery) and esbuild's
//     `--define:` (see esbuildDefines), which are programs in their own
//     languages;
//   - for git, a pathspec with exclude magic, a commit message, and the
//     operands of the subcommands that print names only (see gitUnread).
//
// Each of these is a word the command does not open. Commands that seem to
// read nothing at all (test, touch) get no exemption: the name proves nothing
// about what runs, since a function, an alias or a binary of that name
// elsewhere on PATH can take it. For the same reason nothing here applies to a
// name the command itself may have redefined (see commandFacts.redefines).
//
// programs are the sed scripts that are not plain s commands. Such a script
// can open a file named anywhere inside it (`1r .env`, `s/x/cat .env/e`),
// which classifying the whole word misses, since its basename is whatever
// follows the last slash; each is classified piece by piece instead (see
// programPieces).
//
// A call of a wrapper function (see shellast.WrapperFuncs) is read as the
// call it runs, so `a ecs list-tasks --query=...` behind `a() { aws "$@"; }`
// gets what an aws call would.
func unreadOperands(c *syntax.CallExpr, facts commandFacts) (skip map[*syntax.Word]bool, programs []string) {
	skip = map[*syntax.Word]bool{}
	if script, nested := shellast.ScriptWord(c); nested {
		skip[script] = true
	}
	words := c.Args
	if expanded, wrapped := facts.wrappers.Expand(c); wrapped {
		words = expanded
	}
	name, rest := shellast.Invocation(words, shellast.WordLit)
	cmd := shellast.CommandName(name)
	if facts.redefines(cmd) {
		return skip, nil
	}
	switch cmd {
	case "rg":
		rgExclusions(rest, skip)
		facts.rgPatterns(rest, skip)
	case "find":
		findExclusions(rest, skip)
	case "esbuild":
		esbuildDefines(rest, skip)
	case "sed":
		programs = sedScripts(rest, skip)
	case "jq":
		facts.jqFilter(rest, skip)
	case "gh":
		ghExpression(rest, skip)
	case "aws":
		awsQuery(rest, skip)
	case "git":
		if len(c.Assigns) == 0 && !facts.setsGitEnv() {
			gitUnread(rest, skip, facts.toTerminal(c))
		}
	}
	// Whatever a word was skipped as, the shell must hand it over as that one
	// argument: `rg {^,.env}` is a pattern and then a file.
	for w := range skip {
		if !shellast.IsOneArgument(w) {
			delete(skip, w)
		}
	}
	return skip, programs
}

// programPieces splits a sed program into the words a file name could be:
// runs of the characters a path component is spelled with. Splitting at `/`
// still catches a secret path, because each of its components is classified
// on its own and the credential directories (.ssh, .aws) are secret by name.
func programPieces(program string) []string {
	return strings.FieldsFunc(program, func(r rune) bool {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return false
		}
		return !strings.ContainsRune("._-~*?", r)
	})
}

// sedValueFlags are GNU sed's short options that take a value, attached or as
// the next word. -i is not one: it takes the rest of its cluster as an
// optional backup suffix, so `-ie` is -i with suffix e, not -i then -e.
const sedValueFlags = "efl"

// sedLongValue and sedLongPlain are GNU sed's long options with and without a
// required value. --in-place takes its suffix only attached.
var (
	sedLongValue = map[string]bool{"--expression": true, "--file": true, "--line-length": true}
	sedLongPlain = map[string]bool{
		"--quiet": true, "--silent": true, "--debug": true, "--posix": true, "--regexp-extended": true,
		"--separate": true, "--sandbox": true, "--unbuffered": true, "--null-data": true,
		"--follow-symlinks": true, "--in-place": true, "--binary": true,
	}
)

// sedScript is one script a sed call runs: its text, and the word that is
// nothing but that text (nil when the script shares a word with its option,
// as in `-es/x/y/`).
type sedScript struct {
	word *syntax.Word
	text string
}

// sedScripts finds the scripts of a sed call with arguments args. A script
// word made only of plain s commands (see isPlainSubstitution) goes into skip:
// it is the program, not a file, so `process.env.X` inside it names nothing.
// Every other script is returned as a program to classify piece by piece.
//
// The scripts are every -e value, or, when no -e or -f is given, the first
// operand; GNU sed permutes, so an -e anywhere turns every operand into a
// file. An option it does not know makes any word a possible script, so then
// every word is returned as a program and none is skipped.
func sedScripts(args []*syntax.Word, skip map[*syntax.Word]bool) []string {
	var scripts []sedScript
	var operands []*syntax.Word
	unknown := func() []string {
		programs := make([]string, len(args))
		for i, w := range args {
			programs[i] = shellast.WordLit(w)
		}
		return programs
	}
	hasScriptFlag := false
	for i := 0; i < len(args); i++ {
		tok := shellast.WordLit(args[i])
		switch {
		case tok == "--":
			operands = append(operands, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(tok, "--"):
			name, value, attached := strings.Cut(tok, "=")
			switch {
			case sedLongValue[name]:
				hasScriptFlag = hasScriptFlag || name != "--line-length"
				var word *syntax.Word
				if !attached {
					if i+1 >= len(args) {
						return unknown()
					}
					i++
					word, value = args[i], shellast.WordLit(args[i])
				}
				if name == "--expression" {
					scripts = append(scripts, sedScript{word, value})
				}
			case !sedLongPlain[name]:
				return unknown()
			}
		case len(tok) > 1 && strings.HasPrefix(tok, "-"):
			flag, value, ok := sedShortCluster(tok)
			if !ok {
				return unknown()
			}
			hasScriptFlag = hasScriptFlag || flag == 'e' || flag == 'f'
			var word *syntax.Word
			if flag != 0 && value == "" {
				if i+1 >= len(args) {
					return unknown()
				}
				i++
				word, value = args[i], shellast.WordLit(args[i])
			}
			if flag == 'e' {
				scripts = append(scripts, sedScript{word, value})
			}
		default:
			operands = append(operands, args[i])
		}
	}
	if !hasScriptFlag && len(operands) > 0 {
		scripts = append(scripts, sedScript{operands[0], shellast.WordLit(operands[0])})
	}
	var programs []string
	for _, s := range scripts {
		if s.word != nil && shellast.IsLiteral(s.word) && isPlainSubstitution(s.text) {
			skip[s.word] = true
		} else {
			programs = append(programs, s.text)
		}
	}
	return programs
}

// sedShortCluster reads a short option cluster. flag is the value-taking
// letter that ends it (0 when none) and value what follows it in the cluster,
// "" when its value is the next word. ok is false for a letter GNU sed does
// not have.
func sedShortCluster(tok string) (flag byte, value string, ok bool) {
	for j := 1; j < len(tok); j++ {
		c := tok[j]
		switch {
		case c == 'i':
			// The rest of the cluster is the backup suffix.
			return 0, "", true
		case strings.IndexByte(sedValueFlags, c) >= 0:
			return c, tok[j+1:], true
		case strings.IndexByte("nrEsuzb", c) < 0:
			return 0, "", false
		}
	}
	return 0, "", true
}

// sedSafeFlags are the s command flags that touch no file: not w (write), e
// (execute) or anything else.
const sedSafeFlags = "gpiImM0123456789"

// isPlainSubstitution reports whether script is nothing but s commands whose
// flags are all sedSafeFlags, one or more, separated by `;` or a newline with
// blanks around them. Such commands read and write only the pattern space;
// any other command, an address, or a w or e flag could reach a file.
func isPlainSubstitution(script string) bool {
	rest := script
	for {
		end, ok := plainSubstitutionEnd(strings.TrimLeft(rest, " \t"))
		if !ok {
			return false
		}
		rest = strings.TrimLeft(strings.TrimLeft(rest, " \t")[end:], " \t")
		if rest == "" {
			return true
		}
		if rest[0] != ';' && rest[0] != '\n' {
			return false
		}
		rest = rest[1:]
	}
}

// plainSubstitutionEnd reads one s command at the start of script and returns
// the offset just past its flags, all of which must be sedSafeFlags. The
// delimiter scan matches GNU sed's: a backslash escapes the next byte, and
// nothing else (not even a bracket expression) hides a delimiter.
func plainSubstitutionEnd(script string) (int, bool) {
	if len(script) < 4 || script[0] != 's' {
		return 0, false
	}
	delim := script[1]
	if delim == '\\' || delim == '\n' {
		return 0, false
	}
	seen := 0
	k := 2
	for ; k < len(script) && seen < 2; k++ {
		switch script[k] {
		case '\\':
			k++
		case '\n':
			return 0, false
		case delim:
			seen++
		}
	}
	if seen < 2 {
		return 0, false
	}
	for k < len(script) && strings.IndexByte(sedSafeFlags, script[k]) >= 0 {
		k++
	}
	return k, true
}

// rgGlobFlags are rg's flags whose value is a glob; a value with one leading
// `!` excludes the files it matches. `!!x` is not a double negation to rg but
// it is not an exclusion of x either, so only a single `!` counts.
var rgGlobFlags = []string{"-g", "--glob", "--iglob"}

func rgExclusions(args []*syntax.Word, skip map[*syntax.Word]bool) {
	excludes := func(glob string) bool {
		return strings.HasPrefix(glob, "!") && !strings.HasPrefix(glob, "!!")
	}
	for i, w := range args {
		tok := shellast.WordLit(w)
		for _, flag := range rgGlobFlags {
			if tok == flag && i+1 < len(args) && excludes(shellast.WordLit(args[i+1])) {
				skip[args[i+1]] = true
			}
			if value, ok := strings.CutPrefix(tok, flag+"="); ok && excludes(value) {
				skip[w] = true
			}
		}
	}
}

// findNameTests are find's tests whose operand is a file name pattern.
var findNameTests = map[string]bool{
	"-name": true, "-iname": true, "-path": true, "-ipath": true,
	"-wholename": true, "-iwholename": true,
}

// findBranching are the find operators that can undo a negation: a group can
// be negated again from outside (`-not \( -not -name .env \)`), and an `-o` or
// `,` branch runs its actions on exactly the files the negation dropped. An
// expression holding any of them is left fully classified.
var findBranching = map[string]bool{"-o": true, "-or": true, ",": true, "(": true, ")": true}

func isFindNot(tok string) bool { return tok == "-not" || tok == "!" }

// findExclusions skips the operand of a name test negated exactly once in an
// expression that is a plain AND chain. There a negated test drops the file
// from every action after it; an action before it already reads every file,
// which no name in the command could reveal.
func findExclusions(args []*syntax.Word, skip map[*syntax.Word]bool) {
	toks := make([]string, len(args))
	for i, w := range args {
		toks[i] = shellast.WordLit(w)
		if findBranching[toks[i]] {
			return
		}
	}
	for i := 1; i+1 < len(toks); i++ {
		if findNameTests[toks[i]] && isFindNot(toks[i-1]) && (i < 2 || !isFindNot(toks[i-2])) {
			skip[args[i+1]] = true
		}
	}
}

// esbuildDefines skips esbuild's `--define:NAME=VALUE` words: NAME is an
// identifier the bundler replaces in the code it builds and VALUE the
// expression put in its place, so `--define:process.env.NODE_ENV=...` names
// no file.
func esbuildDefines(args []*syntax.Word, skip map[*syntax.Word]bool) {
	for _, w := range args {
		if strings.HasPrefix(shellast.WordLit(w), "--define:") {
			skip[w] = true
		}
	}
}

// textHint is added to a denial whose name was read out of a script or
// sentence. There the name may be code and no file at all (`doc.key`,
// `process.env.HOME`), which the guard cannot tell from the command text, so
// the denial stands and says how to do the same work where it is not judged
// as a shell word.
const textHint = " If %q is code or prose inside that script or message and not a file, nothing is wrong with it, " +
	"but the guard cannot tell from here: make a file edit with the Edit tool, or Write the script to a file " +
	"and run the file."

// bashVerdict turns the worst tier found in a command, and the name p that
// reached it, into the verdict. inText reports that p was one piece of a
// longer word (see textHint).
func bashVerdict(t tier, p string, inText bool) hook.Verdict {
	switch t {
	case tierSecret:
		reason := fmt.Sprintf("Blocked: command references the credential file %q. Reading, copying, sourcing, or redirecting a secret is not allowed. Use the .example/.sample/.template variant, or load the value through your secret manager.", p)
		if inText {
			reason += fmt.Sprintf(textHint, p)
		}
		return hook.Denied(reason)
	case tierSensitive:
		return hook.Asked(fmt.Sprintf("This command references %q, which commonly holds an auth token. Approve only if you know this copy carries no secret.", p))
	}
	return hook.Allowed()
}

// rawWorstTier is the fail-closed fallback for commands the shell parser
// rejects. It splits on whitespace and shell metacharacters and classifies each
// resulting token, returning the highest tier found and the token that reached
// it. A command with nothing to act on yields tierNone and an empty path.
func rawWorstTier(cmd string) (worst tier, worstPath string) {
	fields := strings.FieldsFunc(cmd, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', ';', '|', '&', '<', '>', '(', ')', '"', '\'', '=':
			return true
		default:
			return false
		}
	})
	for _, f := range fields {
		if t := classify(f); t > worst {
			worst, worstPath = t, f
		}
	}
	return worst, worstPath
}
