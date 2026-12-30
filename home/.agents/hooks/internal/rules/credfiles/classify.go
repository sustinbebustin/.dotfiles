package credfiles

import (
	"path"
	"regexp"
	"strings"
	"unicode"
)

// isSecret decides from a path's basename and directory components whether it
// names credential material. Directory components matter because the filename
// alone is often innocuous -- `credentials`, `config` -- and only the enclosing
// `.aws` or `.ssh` makes it a secret.
//
// relaxed skips the name-word heuristics: in a fixture directory or a
// configured relaxed root, the words a file is named after -- secret,
// credential, token, id_*, a bare `credentials` -- are the project's own
// vocabulary (an AWS emulator's Secrets Manager models, an SDK's credentials
// package). Everything that is credential material by location or format stays
// a secret there too: the secret directories, env files, key extensions and the
// unambiguous dotfile names.
func isSecret(p string, relaxed bool) bool {
	if p == "" {
		return false
	}
	cleaned := path.Clean(strings.TrimSpace(p))
	base := path.Base(cleaned)
	switch base {
	case "", ".", "..", "/":
		return false
	}
	// The shared half of a keypair is exempt wherever it sits; that is what
	// keeps ~/.ssh/id_rsa.pub readable despite the directory around it.
	// An env file stays one whatever extension follows (`.env.pub`).
	if (isSharedHalf(base) && !looksLikeEnv(base)) || isClientConfig(cleaned) {
		return false
	}
	// A credential directory outranks the example markers and the names that
	// suggest a certificate or a signature. Nothing inside ~/.ssh or ~/.aws is
	// a template, so honouring the marker there would make
	// `cp id_rsa id_rsa.template` a one-command way out of the rule, and a
	// .pem there is a key whatever it is called (certbot-ec2.pem).
	if inSecretDir(cleaned) || isSystemSecret(cleaned) {
		return true
	}
	if isSafeVariant(base) || isPublicKeyring(cleaned) || generatedEnvFiles[base] || isPattern(base) ||
		(isNamedPublic(base) && !looksLikeEnv(base)) {
		return false
	}
	if looksLikeEnv(base) || globNamesEnv(base) || hasSecretExt(base) {
		return true
	}
	if relaxed {
		return unambiguousSecretNames[strings.ToLower(base)] || globNamesSecret(base, unambiguousSecretNames)
	}
	return isSecretName(base) || globNamesSecret(base, secretNames)
}

// systemSecrets are the system files that hold password hashes. They are
// matched by their whole path: `shadow` alone is a CSS property and half of
// the infrastructure vocabulary.
var systemSecrets = map[string]bool{
	"/etc/shadow": true, "/etc/gshadow": true, "/etc/sudoers": true,
	// The backups passwd and friends keep of the previous version.
	"/etc/shadow-": true, "/etc/gshadow-": true,
}

// isSystemSecret reports a system file that holds password hashes or the
// host's own private keys (/etc/ssh/ssh_host_ed25519_key).
func isSystemSecret(cleaned string) bool {
	return systemSecrets[cleaned] ||
		(strings.HasPrefix(cleaned, "/etc/ssh/ssh_host_") && strings.HasSuffix(cleaned, "_key")) ||
		isProcessEnv(cleaned)
}

// isProcessEnv reports a process's environment, tokens included, by name or by
// a glob reaching for it (`/proc/42/env*`).
func isProcessEnv(cleaned string) bool {
	base := path.Base(cleaned)
	return strings.HasPrefix(cleaned, "/proc/") &&
		(base == processEnvName || globNamesSecret(base, map[string]bool{processEnvName: true}))
}

const processEnvName = "environ"

// isHomeToken reports whether abs, an absolute cleaned path, is one of the
// per-user files that tools keep registry and cluster tokens in: ~/.npmrc,
// ~/.config/pnpm/auth.ini, ~/.docker/config.json, ~/.kube/config. The same
// names inside a project (a repository's .npmrc) are ordinary tracked config
// and are not matched. A pattern that matches one (`~/.npmrc*`) counts.
func isHomeToken(abs, home string) bool {
	if home == "" {
		return false
	}
	rel, under := strings.CutPrefix(abs, home+"/")
	if !under {
		return false
	}
	base := strings.ToLower(path.Base(rel))
	if homeTokenPaths[rel] || (homeTokenFiles[base] && (path.Dir(rel) == "." || strings.HasPrefix(rel, ".config/"))) {
		return true
	}
	if !strings.ContainsAny(rel, "*?[") {
		return false
	}
	matches := func(name string) bool {
		ok, err := path.Match(rel, name)
		return err == nil && ok
	}
	for name := range homeTokenFiles {
		if matches(name) {
			return true
		}
	}
	for name := range homeTokenPaths {
		if matches(name) {
			return true
		}
	}
	return false
}

// isHomeTokenDir reports whether abs is the directory one of homeTokenPaths
// sits in (~/.kube, ~/.config/gh): copying or searching the whole of it takes
// the token along. Other files inside it are ordinary.
func isHomeTokenDir(abs, home string) bool {
	rel, under := strings.CutPrefix(abs, home+"/")
	if home == "" || !under {
		return false
	}
	for name := range homeTokenPaths {
		if path.Dir(name) == rel {
			return true
		}
	}
	// pnpm keeps auth.ini beside its other settings.
	return rel == ".config/pnpm"
}

// homeTokenFiles hold a registry token when they are the user's own copy, in
// the home directory itself or under ~/.config.
var homeTokenFiles = map[string]bool{
	".npmrc":       true,
	"auth.ini":     true, // pnpm's token file, ~/.config/pnpm/auth.ini
	".pypirc":      true,
	".gemrc":       true,
	".terraformrc": true,
	"kubeconfig":   true,
	".pip.conf":    true,
	"pip.conf":     true, // ~/.config/pip/pip.conf, which can carry an index URL with a password
	".vault-token": true,
	".yarnrc.yml":  true,
}

// homeTokenPaths are token files matched by their whole path under home,
// since their names alone (config, hosts.yml, auth.json) say nothing.
var homeTokenPaths = map[string]bool{
	".docker/config.json":           true,
	".kube/config":                  true,
	".config/gh/hosts.yml":          true,
	".supabase/access-token":        true,
	".config/supabase/access-token": true,
	".codex/auth.json":              true,
	".pip/pip.conf":                 true,
	".gradle/gradle.properties":     true,
	".m2/settings.xml":              true,
	".config/git/credentials":       true,
}

// looksLikeEnv reports whether base names an env file: `.env`, `.envrc`,
// `.env.local`, `.env-staging`, `prod.env`, `app.env.local`. The comparison is
// case-insensitive; `PROD.ENV` holds the same secrets on the case-preserving
// filesystems this runs on.
//
// The leading-dot prefix covers direnv's `.envrc` and `.env.<name>`, but not a
// longer name that merely starts the same way: `.envs` is a directory of env
// files, and listing or entering it reads none of them.
func looksLikeEnv(base string) bool {
	lower := strings.ToLower(base)
	switch {
	case strings.HasPrefix(lower, "process.env") || strings.HasPrefix(lower, "import.meta.env"):
		// How code reads a variable, in a search pattern or a one-liner.
		return false
	case lower == ".env" || lower == ".envrc":
		return true
	case strings.HasPrefix(lower, ".env.") || strings.HasPrefix(lower, ".env-") || strings.HasPrefix(lower, ".env_"):
		return true
	case strings.HasPrefix(lower, ".envrc."):
		return true
	case lower == ".dev.vars" || strings.HasPrefix(lower, ".dev.vars."):
		// Wrangler's local secrets.
		return true
	}
	if strings.HasSuffix(lower, ".env") || strings.Contains(lower, ".env-") {
		return true
	}
	// `app.env.local` is an env file; `import.meta.env.d.ts` is source.
	return strings.Contains(lower, ".env.") && !sourceExts[path.Ext(lower)]
}

// sourceExts are the extensions of code and prose, which a name with `.env.`
// in the middle of it is when it ends in one.
var sourceExts = map[string]bool{
	".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
	".py": true, ".go": true, ".rs": true, ".rb": true, ".md": true,
}

// envSamples are the env file names a pattern is tried against.
var envSamples = []string{".env", ".envrc", ".env.local"}

// minEnvGlobPrefix is the shortest literal prefix a pattern must have before
// it is read as aiming at an env file: `.e`. `.*` names every dotfile, and is
// as often a regex as a glob.
const minEnvGlobPrefix = 2

// globNamesEnv reports whether base is a filename pattern that matches an env
// file: `cat .env*`, `cat .en*` and `cat .e?v` read .env as surely as naming
// it.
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
// Every entry has to be a name nothing else plausibly carries: an ordinary
// English word here denies every file and directory that shares it. That is
// why `identity` (OpenSSH's alternate default key name), `shadow` and a bare
// `credentials` are absent: the first and the last are secrets in ~/.ssh and
// ~/.aws, which secretDirs covers, and are a package, a directory or a
// Kubernetes object anywhere else; `shadow` is matched by its whole path
// (systemSecrets).
var secretNames = map[string]bool{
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
	"master.key":       true, // rails
	"secring.gpg":      true,
	".s3cfg":           true,
	".boto":            true,
	".rclone.conf":     true,
}

// vocabularyNames are the secretNames that double as ordinary domain words, so
// a relaxed root stops treating them as secrets (see isSecret).
var vocabularyNames = map[string]bool{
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

// secretWords name a file after what it holds. They only count on data-ish
// files: `token` on its own is an everyday argument, and `token.ts` is source
// code, but `tokens.json` is a credential store.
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
	// Terraform state records every resource attribute in plaintext, database
	// passwords and generated keys included.
	".tfstate": true,
}

// sshKeyPrefixes are the OpenSSH default private key names, `id_<type>`; the
// _sk security-key variants and renamed copies (`id_rsa.old`) share them.
var sshKeyPrefixes = []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_xmss"}

// isSSHKeyName reports a private key by name: a default name, or any other
// `id_` name with no extension, which is how deploy and CI keys are named
// (`id_deploy`). The public half ends in `.pub` and is exempted before this
// runs.
func isSSHKeyName(lower string) bool {
	for _, prefix := range sshKeyPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return strings.HasPrefix(lower, "id_") && path.Ext(lower) == ""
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
		if strings.Contains(lower, word) && (word != "token" || !isDesignTokens(lower)) {
			return true
		}
	}
	return false
}

// designWords mark a tokens file as a design system's: named values for
// colour, spacing and type, not credentials.
var designWords = []string{"design", "color", "colour", "theme", "style", "spacing", "typograph"}

func isDesignTokens(lower string) bool {
	for _, word := range designWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func hasSecretExt(base string) bool {
	return secretExts[fileExt(base)] || strings.HasSuffix(strings.ToLower(base), ".tfstate.backup")
}

// fileExt returns base's lowercased extension, or "" when what follows the last
// dot is not one: whitespace or a backslash right before the dot marks the word
// as an expression rather than a file name.
func fileExt(base string) string {
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if strings.HasSuffix(stem, `\`) || strings.TrimRightFunc(stem, unicode.IsSpace) != stem {
		return ""
	}
	return strings.ToLower(ext)
}

// secretDirs make every file beneath them credential material, whatever the
// file is called.
var secretDirs = map[string]bool{
	".ssh":        true,
	".aws":        true,
	".gnupg":      true,
	".azure":      true,
	".chef":       true,
	".subversion": true,
}

// inSecretDir reports whether cleaned is, or lies beneath, a secretDirs
// directory or ~/.config/gcloud. gcloud counts only under .config: on its own
// it is the name of a command and of many a project directory.
func inSecretDir(cleaned string) bool {
	if touchesAnyDir(cleaned, secretDirs) {
		return true
	}
	lower := "/" + strings.ToLower(cleaned) + "/"
	return strings.Contains(lower, "/.config/gcloud/")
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
// regex alternation (`UPDATE|process.env`) or escape (`^\.env`). No credential
// file is named with either character.
func isPattern(base string) bool {
	return strings.ContainsAny(base, `|\`)
}

// isSharedHalf exempts the halves of a keypair that are meant to be shared,
// by a format that holds nothing else, plus the SSH bookkeeping files that sit
// beside private keys.
func isSharedHalf(base string) bool {
	lower := strings.ToLower(base)
	if strings.HasPrefix(lower, "known_hosts") || strings.HasPrefix(lower, "authorized_keys") {
		return true
	}
	switch path.Ext(lower) {
	case ".crt", ".cer", ".csr", ".pub":
		return true
	}
	return false
}

// isNamedPublic exempts a file in a format that holds private keys as readily
// as public material, when its name says which it is: a certificate .pem, a
// signature .asc. A name proves less than a format, so a credential directory
// outranks it (isSecret).
func isNamedPublic(base string) bool {
	lower := strings.ToLower(base)
	stem := strings.TrimSuffix(lower, path.Ext(lower))
	switch path.Ext(lower) {
	case ".pem":
		return isCertificateName(stem)
	case ".asc":
		return isSignatureName(stem)
	}
	return false
}

// certificateWords are the words a certificate .pem is named with.
var certificateWords = map[string]bool{
	"cert": true, "certs": true, "certificate": true, "certificates": true, "chain": true,
	"fullchain": true, "pubkey": true, "ca": true, "cacert": true, "cacerts": true, "intermediate": true,
}

// isCertificateName reports a .pem named for a certificate (cert.pem,
// fullchain.pem, ca-bundle.pem, public.pem). The format holds private keys as
// readily, so a name that says key or private is not one, and the words count
// whole: certbot-ec2.pem and blockchain-prod.pem are keys. `bundle` alone is
// not one of them: a server's bundle (haproxy-bundle.pem) carries its key.
// `public` counts where it describes the file (public.pem, jwt-public.pem,
// public_key.pem), not what the key reaches (public-bastion.pem).
func isCertificateName(stem string) bool {
	if strings.Contains(stem, "priv") || (strings.Contains(stem, "key") && !strings.Contains(stem, "pub")) {
		return false
	}
	words := strings.FieldsFunc(stem, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	for i, word := range words {
		switch {
		case certificateWords[word]:
			return true
		case word == "public" && (i == len(words)-1 || words[i+1] == "key"):
			return true
		}
	}
	return false
}

// signedExts are the extensions of what a detached signature signs: archives,
// packages, installers and checksum lists.
var signedExts = map[string]bool{
	".gz": true, ".tgz": true, ".xz": true, ".bz2": true, ".zst": true, ".zip": true, ".tar": true,
	".deb": true, ".rpm": true, ".apk": true, ".dmg": true, ".pkg": true, ".exe": true, ".msi": true,
	".jar": true, ".whl": true, ".gem": true, ".iso": true, ".img": true, ".appimage": true,
	".txt": true, ".json": true, ".sha256": true, ".sha512": true, ".sig": true,
}

// isSignatureName reports an .asc that signs another file: it is named after
// that file (x.tar.gz.asc), after a list of checksums (SHA256SUMS.asc), or is
// an apt repository's Release.asc. An armored key is named for itself
// (private.asc), for a key file (backup.key.asc) or for its owner
// (me@example.com.asc).
func isSignatureName(stem string) bool {
	if ext := path.Ext(stem); ext != "" {
		return signedExts[ext]
	}
	return strings.Contains(stem, "sum") || stem == "release" || stem == "inrelease"
}

// isClientConfig exempts the settings file that sits beside the keys in ~/.ssh
// and ~/.aws: host aliases, profile names and regions, with the secrets kept in
// the files next to it. Only `config` directly inside the directory counts, so
// ~/.aws/sso/cache and ~/.kube/config stay secrets.
func isClientConfig(cleaned string) bool {
	if path.Base(cleaned) != "config" {
		return false
	}
	switch path.Base(path.Dir(cleaned)) {
	case ".ssh", ".aws":
		return true
	}
	return false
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

// wholeURL matches a word that is a single URL.
var wholeURL = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://\S*$`)
