// Package config loads the machine-local settings the guards consult.
//
// The hooks live in a public dotfiles repository, so anything machine-specific
// -- above all the directories where a recursive rm may run unprompted -- must
// stay out of the tracked tree. It is read from ~/.agents/hooks/config.json,
// which is gitignored and stowed like the binary beside it; config.json.example
// records the shape. $AGENT_HOOKS_CONFIG overrides the location.
//
// Having no config file at all is the normal state, not an error: the guards
// then run exactly as they did before this package existed.
//
// Everything is validated here rather than where it is used, so a rule only
// ever sees absolute, cleaned paths and known policies. Validation rejects the
// whole file rather than dropping the offending entry, and unknown fields are an
// error too: a typo that silently half-applied an allowlist is the wrong kind of
// surprise.
//
// Almost everything here widens what runs unprompted. The one exception is an
// awsCli profile policy of deny, which narrows it: a broken file drops such a
// deny along with everything else, and the affected calls fall back to asking.
// That is a lost block, never a gained allow.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"agent-hooks/internal/grant"
)

// EnvPath names the environment variable that overrides the config location.
// It is the seam the tests read a fixture through, and the way a second machine
// or a sandbox can point the same binary somewhere else.
const EnvPath = "AGENT_HOOKS_CONFIG"

// defaultRel is where the config lives when EnvPath is unset, relative to the
// user's home directory.
var defaultRel = filepath.Join(".agents", "hooks", "config.json")

// Config is the validated configuration a rule reads. Its zero value is the
// no-config state and is what every caller falls back to, so a rule must behave
// correctly with every field empty.
type Config struct {
	// AllowedRmRoots are absolute, cleaned directories under which a recursive
	// rm needs no approval. Membership is decided in dangerousrm; see
	// underAllowedRoot there for what "under" means.
	AllowedRmRoots []string
	// RelaxedCredRoots are absolute, cleaned directories where credfiles skips
	// its name-word heuristics (secret, credential, token, id_*): projects whose
	// own domain vocabulary trips them, such as an AWS emulator with a Secrets
	// Manager service. Credential material proper stays denied there too; see
	// credfiles.classify for the split.
	RelaxedCredRoots []string
	// UnguardedGitRoots are absolute, cleaned directories holding throwaway
	// repositories and worktrees. A git command that only discards work --
	// reset --hard, clean, branch -D -- runs unprompted when git provably runs
	// at or below one; see dangerousgit for the proof. None lies inside
	// another repository (see enclosingRepo).
	UnguardedGitRoots []string
	// AWSProfiles maps an AWS CLI profile name to what block-aws-cli does with a
	// call made under it. A profile missing from the map gets AWSAsk.
	AWSProfiles map[string]AWSPolicy
	// GrantPolicies maps a skill's slash-command name to the prompts typing it
	// can waive for the session, once the user confirms; see package grant.
	GrantPolicies grant.Policies
}

// AWSPolicy is what block-aws-cli does with an aws call that would reach real
// AWS under one profile. The zero value is AWSAsk, the rule's behaviour for any
// profile the config does not name.
type AWSPolicy int

const (
	// AWSAsk prompts for every call.
	AWSAsk AWSPolicy = iota
	// AWSReadOnly runs read-only operations unprompted and asks for the rest.
	AWSReadOnly
	// AWSAllow runs every call unprompted.
	AWSAllow
	// AWSDeny blocks every call.
	AWSDeny
)

// awsPolicyNames are the spellings config.json accepts, in the order the error
// for an unknown one lists them.
var awsPolicyNames = []struct {
	name   string
	policy AWSPolicy
}{
	{"allow", AWSAllow},
	{"readOnly", AWSReadOnly},
	{"ask", AWSAsk},
	{"deny", AWSDeny},
}

// String returns the policy as config.json spells it.
func (p AWSPolicy) String() string {
	for _, n := range awsPolicyNames {
		if n.policy == p {
			return n.name
		}
	}
	return fmt.Sprintf("AWSPolicy(%d)", int(p))
}

// file mirrors config.json on the wire. It is kept separate from Config so the
// JSON shape can be namespaced per rule -- room for a second rule's settings
// without disturbing the first -- while Config stays flat and validated.
type file struct {
	DangerousRm struct {
		AllowedRoots []string `json:"allowedRoots"`
	} `json:"dangerousRm"`
	DangerousGit struct {
		UnguardedRoots []string `json:"unguardedRoots"`
	} `json:"dangerousGit"`
	CredentialFiles struct {
		RelaxedRoots []string `json:"relaxedRoots"`
	} `json:"credentialFiles"`
	AWSCli struct {
		Profiles map[string]string `json:"profiles"`
	} `json:"awsCli"`
	Grants struct {
		Skills map[string]grantSkill `json:"skills"`
	} `json:"grants"`
}

// grantSkill mirrors one grants.skills entry on the wire.
type grantSkill struct {
	Roots   []string `json:"roots"`
	Allow   []string `json:"allow"`
	Confirm string   `json:"confirm"`
}

// Load reads and validates the configuration.
//
// A missing file yields the zero Config and no error. Every other failure --
// unreadable file, malformed JSON, an unusable root -- is returned, and the
// caller runs with the zero Config, which costs extra prompts and never fewer.
// The one exception is an ErrPartial, which comes with a Config holding all
// but the settings the error names.
func Load() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("locating the home directory to find the hook config: %w", err)
	}

	path := os.Getenv(EnvPath)
	if path == "" {
		path = filepath.Join(home, defaultRel)
	}

	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("reading the hook config at %s: %w", path, err)
	}

	cfg, err := parse(raw, home)
	if err != nil {
		return Config{}, fmt.Errorf("in the hook config at %s: %w", path, err)
	}
	cfg.UnguardedGitRoots, err = dropEnclosedGitRoots(cfg.UnguardedGitRoots, path)
	return cfg, err
}

// ErrPartial marks a Load error that cost only part of the configuration: the
// Config returned with it is valid and holds everything else.
var ErrPartial = errors.New("part of the hook config was not applied")

// dropEnclosedGitRoots returns roots, the unguarded git roots of the config at
// path, without those that lie inside another repository (see enclosingRepo),
// which it reports in an ErrPartial.
//
// Unlike the checks in parse, this one reads the filesystem as it is now, so a
// file that was right when written can fail it later (a `git init` in a parent
// directory). That is why it costs the one root and not the whole file.
func dropEnclosedGitRoots(roots []string, path string) (kept []string, err error) {
	var problems []error
	for i, root := range roots {
		repo := enclosingRepo(root, isRepo)
		if resolved, linkErr := filepath.EvalSymlinks(root); repo == "" && linkErr == nil && resolved != root {
			// The root is, or is reached through, a symlink: git runs where
			// it leads.
			repo = enclosingRepo(resolved, isRepo)
		}
		if repo == "" {
			kept = append(kept, root)
			continue
		}
		problems = append(problems, fmt.Errorf("dangerousGit.unguardedRoots[%d]: %q lies inside the git "+
			"repository at %s, so git run from a plain directory below the root would reset or clean "+
			"that repository. The root is ignored and git commands under it keep asking; the rest of "+
			"the config applies. Use a directory outside every repository", i, root, repo))
	}
	if len(problems) == 0 {
		return kept, nil
	}
	return kept, fmt.Errorf("%w: in the hook config at %s: %w", ErrPartial, path, errors.Join(problems...))
}

// isRepo reports whether git, climbing from below, would stop at dir: it holds
// a `.git` file (a worktree or submodule) or a `.git` directory with a HEAD in
// it, or is itself a bare repository, whose HEAD sits in dir. git passes over
// any other `.git` and keeps climbing.
func isRepo(dir string) bool {
	if pathExists(filepath.Join(dir, "HEAD")) && pathExists(filepath.Join(dir, "refs")) {
		return true
	}
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return false
	}
	return !info.IsDir() || pathExists(filepath.Join(dotGit, "HEAD"))
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// enclosingRepo returns the nearest directory above root that is a
// repository, or "" when there is none. git looks for its repository in the
// directory it runs in and then in each one above, so a root inside a
// repository would hand that repository over along with the ones below the
// root. isRepo is a parameter so the walk is testable without a filesystem.
func enclosingRepo(root string, isRepo func(dir string) bool) string {
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		if isRepo(dir) {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return ""
		}
	}
}

// parse decodes and validates raw. home resolves a leading "~" and is passed in
// rather than looked up so the whole validation path is testable without
// touching the environment.
func parse(raw []byte, home string) (Config, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	// A misspelled key would otherwise decode cleanly to nothing, leaving a
	// config that looks applied and is not.
	dec.DisallowUnknownFields()

	var f file
	if err := dec.Decode(&f); err != nil {
		return Config{}, fmt.Errorf("decoding JSON: %w. Compare against config.json.example", err)
	}

	rmRoots, err := normalizeRoots(f.DangerousRm.AllowedRoots, "dangerousRm.allowedRoots", home)
	if err != nil {
		return Config{}, err
	}
	credRoots, err := normalizeRoots(f.CredentialFiles.RelaxedRoots, "credentialFiles.relaxedRoots", home)
	if err != nil {
		return Config{}, err
	}
	gitRoots, err := normalizeRoots(f.DangerousGit.UnguardedRoots, "dangerousGit.unguardedRoots", home)
	if err != nil {
		return Config{}, err
	}
	awsProfiles, err := parseAWSProfiles(f.AWSCli.Profiles)
	if err != nil {
		return Config{}, err
	}
	grantPolicies, err := parseGrantSkills(f.Grants.Skills, home)
	if err != nil {
		return Config{}, err
	}
	return Config{
		AllowedRmRoots:    rmRoots,
		RelaxedCredRoots:  credRoots,
		UnguardedGitRoots: gitRoots,
		AWSProfiles:       awsProfiles,
		GrantPolicies:     grantPolicies,
	}, nil
}

// parseGrantSkills validates the grants.skills map. Every field of an entry is
// required: an entry with no roots would count in any project that has a skill
// of the same name, and one with no confirming answer would have nothing to
// wait for. Keys are checked in sorted order so the error for a file with
// several bad entries is stable.
func parseGrantSkills(raw map[string]grantSkill, home string) (grant.Policies, error) {
	out := make(grant.Policies, len(raw))
	for _, skill := range slices.Sorted(maps.Keys(raw)) {
		setting := fmt.Sprintf("grants.skills[%q]", skill)
		if skill == "" || strings.ContainsFunc(skill, unicode.IsSpace) || strings.HasPrefix(skill, "/") {
			return nil, fmt.Errorf("%s is not a skill name. Use the slash command's name without the "+
				"slash and without arguments, such as \"deploy\"", setting)
		}
		if skill == grant.MergeSkill {
			return nil, fmt.Errorf("%s cannot be configured: its merge flags already grant the merge. "+
				"Remove the entry", setting)
		}
		entry := raw[skill]

		if len(entry.Roots) == 0 {
			return nil, fmt.Errorf("%s.roots is empty. List the project directories the skill may grant "+
				"in, such as ~/dev/project; without one it would count in every project", setting)
		}
		roots, err := normalizeRoots(entry.Roots, setting+".roots", home)
		if err != nil {
			return nil, err
		}

		if len(entry.Allow) == 0 {
			return nil, fmt.Errorf("%s.allow is empty. List the prompts to waive: %s",
				setting, strings.Join(grant.OpNames(), ", "))
		}
		ops := make(grant.Ops, 0, len(entry.Allow))
		for i, name := range entry.Allow {
			op, ok := grant.ParseOp(name)
			if !ok {
				return nil, fmt.Errorf("%s.allow[%d] is %q, which is not an operation. Use one of: %s",
					setting, i, name, strings.Join(grant.OpNames(), ", "))
			}
			ops = append(ops, op)
		}

		confirm := strings.TrimSpace(entry.Confirm)
		if confirm == "" {
			return nil, fmt.Errorf("%s.confirm is empty. Give how the approving answer in the skill's "+
				"question dialog begins, such as \"Proceed\"", setting)
		}
		out[skill] = grant.Policy{Roots: roots, Ops: ops, Confirm: confirm}
	}
	return out, nil
}

// parseAWSProfiles validates the awsCli.profiles map. Keys are checked in sorted
// order so the error for a file with several bad entries is stable.
func parseAWSProfiles(raw map[string]string) (map[string]AWSPolicy, error) {
	out := make(map[string]AWSPolicy, len(raw))
	for _, profile := range slices.Sorted(maps.Keys(raw)) {
		if strings.TrimSpace(profile) == "" {
			return nil, errors.New("awsCli.profiles has an empty profile name. Use the name as it appears " +
				"in ~/.aws/config, such as \"default\" or \"dev\"")
		}
		if strings.TrimSpace(profile) != profile {
			return nil, fmt.Errorf("awsCli.profiles[%q] has surrounding whitespace. Profile names match "+
				"exactly, so this entry would never apply; remove the spaces", profile)
		}
		policy, ok := parseAWSPolicy(raw[profile])
		if !ok {
			names := make([]string, len(awsPolicyNames))
			for i, n := range awsPolicyNames {
				names[i] = n.name
			}
			return nil, fmt.Errorf("awsCli.profiles[%q] is %q, which is not a policy. Use one of: %s",
				profile, raw[profile], strings.Join(names, ", "))
		}
		out[profile] = policy
	}
	return out, nil
}

func parseAWSPolicy(s string) (AWSPolicy, bool) {
	for _, n := range awsPolicyNames {
		if n.name == s {
			return n.policy, true
		}
	}
	return AWSAsk, false
}

// normalizeRoots normalizes every root of one setting, naming the setting and
// index of the first one that cannot be used.
func normalizeRoots(raws []string, setting, home string) ([]string, error) {
	roots := make([]string, 0, len(raws))
	for i, raw := range raws {
		root, err := normalizeRoot(raw, home)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", setting, i, err)
		}
		roots = append(roots, root)
	}
	return roots, nil
}

// minRootDepth is the shallowest root that is accepted. A one-directory root
// (/home, /var, /Users) is almost never what someone means, and getting it
// wrong hands away recursive rm over most of a filesystem, so it is refused
// rather than trusted.
const minRootDepth = 2

// normalizeRoot turns one configured root into the absolute, cleaned form the
// rules compare against, or explains why it cannot be used.
func normalizeRoot(raw, home string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("is empty. Give an absolute directory, such as /home/you/dev/project")
	}

	switch {
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(home, p[len("~/"):])
	}

	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q is relative. Roots must be absolute (or start with ~/) so they "+
			"mean the same directory whatever the command's working directory is", raw)
	}

	p = filepath.Clean(p)
	if depth(p) < minRootDepth {
		return "", fmt.Errorf("%q is only %d directories deep, and a root must be at least %d. "+
			"A root this broad would wave through recursive rm across most of the filesystem",
			p, depth(p), minRootDepth)
	}
	return p, nil
}

// depth counts the directories in an absolute, cleaned path: "/" is 0, "/home"
// is 1, "/home/you/dev" is 3.
func depth(p string) int {
	if p == "/" {
		return 0
	}
	return strings.Count(p, "/")
}
