// Package supabaseremote guards Supabase CLI commands that write to a remote
// database. Commands that wipe data or delete a project (db reset, migration
// down, projects delete, branches delete) return a hard `deny` when they point
// at anything but the local stack; other remote writes (db push, migration
// up/repair/squash, db query, storage rm) return `ask`. Local work and every
// read, including a remote `db dump`, pass untouched.
//
// Most of these commands target the local stack unless given --linked,
// --project-ref or --db-url, so the danger is one copied flag away from a
// routine command. A few target the linked project when given nothing; those
// count as remote unless --local is passed.
//
// It is a tripwire for the CLI written out, however it is launched: bare, by
// path, behind sudo or env, or through a package runner (`pnpm exec supabase`,
// `npx supabase`); see package shell. A call whose subcommand the reader
// cannot work out is left alone. A guarded subcommand whose target it cannot
// work out (`--db-url "$URL"`) counts as remote: local is the exemption, and
// it has to be shown.
package supabaseremote

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// Name identifies this rule to the dispatcher.
const Name = "block-supabase-remote"

// Check returns the worst verdict over the command's supabase calls.
func Check(req *hook.Request) hook.Verdict {
	var verdicts []hook.Verdict
	calls := req.Calls()
	for i := range calls {
		args, ok := supabaseArgs(&calls[i])
		if !ok {
			continue
		}
		if v, hit := checkArgs(args); hit {
			verdicts = append(verdicts, v)
		}
	}
	return hook.Merge(verdicts)
}

// defaultTarget is where a command points when no target flag is given.
type defaultTarget int

const (
	// localByDefault commands reach a remote database only through a flag.
	localByDefault defaultTarget = iota
	// remoteByDefault commands reach the linked project unless --local is
	// passed. db push says so in its help; migration repair and storage rm
	// do not state a default, so they are treated the same way to fail safe.
	remoteByDefault
	// alwaysRemote commands act on the Supabase platform, never the local stack.
	alwaysRemote
)

type guard struct {
	decision hook.Decision
	target   defaultTarget
	// effect completes "it <effect>" in the reason.
	effect string
}

// guarded maps a command path to its guard. Commands absent here are allowed.
var guarded = map[string]guard{
	"db reset":         {hook.Deny, localByDefault, "wipes all of its data and replays the local migrations over it"},
	"migration down":   {hook.Deny, localByDefault, "reverts its applied migrations, dropping the data they hold"},
	"projects delete":  {hook.Deny, alwaysRemote, "deletes the whole project and its database"},
	"branches delete":  {hook.Deny, alwaysRemote, "deletes a preview branch and its database"},
	"db push":          {hook.Ask, remoteByDefault, "applies the local migrations to its schema"},
	"migration up":     {hook.Ask, localByDefault, "applies the pending migrations to its schema"},
	"migration repair": {hook.Ask, remoteByDefault, "rewrites its migration history table"},
	"migration squash": {hook.Ask, localByDefault, "rewrites its migration history table"},
	"db query":         {hook.Ask, localByDefault, "runs arbitrary SQL against it"},
	"storage rm":       {hook.Ask, remoteByDefault, "deletes storage objects from it"},
}

// checkArgs judges the words following the supabase command word.
func checkArgs(args []string) (hook.Verdict, bool) {
	if hasHelp(args) {
		return hook.Verdict{}, false
	}
	path := commandPath(args)
	g, ok := guarded[path]
	if !ok {
		return hook.Verdict{}, false
	}
	target, remote := remoteTarget(args, g.target)
	if !remote {
		return hook.Verdict{}, false
	}

	if g.decision == hook.Deny {
		return hook.Denied(fmt.Sprintf(
			"[BLOCKED] `supabase %s` would run against %s, a remote database: it %s. "+
				"Nothing was run. Only the local stack may be changed this way from an agent -- "+
				"drop the remote flag to target local. If the remote change is really intended, "+
				"the user has to run it themselves.",
			path, target, g.effect,
		)), true
	}
	return hook.Asked(fmt.Sprintf(
		"`supabase %s` would run against %s, a remote database: it %s. Pass --local to target the local stack instead. Allow?",
		path, target, g.effect,
	)), true
}

// runners launch a package's binary, so `pnpm exec supabase` or
// `npx supabase@x` runs the same CLI as `supabase` does.
var runners = map[string]bool{
	"npx": true, "pnpx": true, "pnx": true, "pn": true, "bunx": true, "pnpm": true, "yarn": true, "bun": true, "npm": true,
	"corepack": true,
}

// unreadable stands in for a word the reader could not work out. It matches
// no subcommand or flag, and as a --db-url it has no host, which reads as
// remote.
const unreadable = "\x00"

// runnerValueFlags are the runners' own options that take the next word as
// their value, which may itself be the word `supabase`: a directory, a
// workspace filter, or the package to install.
var runnerValueFlags = map[string]bool{
	"-C": true, "--dir": true, "--cwd": true, "--prefix": true, "--filter": true, "-F": true,
	"--workspace": true, "-p": true, "--package": true,
}

// isRunnerValueFlag reports a word of runner whose value is the next word.
// `-w` names a workspace for npm and is a switch for pnpm; `yarn workspace`
// takes the workspace's name.
func isRunnerValueFlag(runner, word string) bool {
	switch word {
	case "-w":
		return runner == "npm" || runner == "npx"
	case "workspace":
		return runner == "yarn"
	}
	return runnerValueFlags[word]
}

// supabaseArgs returns the words following the supabase command word, and
// false when c does not run the Supabase CLI. Through a runner, everything up
// to the first `supabase`, `supabase@<version>` or path to the binary is the
// runner's own.
func supabaseArgs(c *shell.Call) ([]string, bool) {
	name := c.Name()
	if name != "supabase" && !runners[name] {
		return nil, false
	}
	args := make([]string, len(c.Args)-1)
	for i, a := range c.Args[1:] {
		args[i] = readable(a)
	}
	if name == "supabase" {
		return args, true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case isRunnerValueFlag(name, a):
			i++
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "@"):
			// An option with its value attached, or a scoped package's name.
		case a == "supabase" || strings.HasPrefix(a, "supabase@") || strings.HasSuffix(a, "/supabase"):
			return args[i+1:], true
		}
	}
	return nil, false
}

// readable returns a word as the rule reads it. One the reader could not work
// out still shows the flag it starts with (`--db-url="$URL"`), so that much is
// kept and its value alone is unreadable.
func readable(a shell.Arg) string {
	if a.Literal {
		return a.Text
	}
	text := strings.TrimLeft(a.Text, `"'`)
	if flag, _, attached := strings.Cut(text, "="); attached && strings.HasPrefix(flag, "--") && !strings.ContainsAny(flag, "$`") {
		return flag + "=" + unreadable
	}
	return unreadable
}

// valueFlags take the following token as their value when not written with
// `=`. They are skipped so a value is never read as a subcommand word:
// `supabase --workdir db reset` names a directory, not the db command.
var valueFlags = map[string]bool{
	// Global.
	"--workdir": true, "--profile": true, "--network-id": true, "--dns-resolver": true,
	"--output": true, "-o": true, "--output-format": true, "--log-level": true, "--agent": true,
	// Target selection, which may sit between the subcommand words.
	"--project-ref": true, "--db-url": true, "--password": true, "-p": true, "--schema": true, "-s": true,
}

// aliases are other spellings of a command group. Only `migrations` is
// documented; the rest cost nothing to read the same way.
var aliases = map[string]string{"migrations": "migration", "project": "projects", "branch": "branches"}

// commandPath joins the first two positional words: "db reset", "projects
// delete". Every guarded command is exactly two deep.
func commandPath(args []string) string {
	var words []string
	for i := 0; i < len(args) && len(words) < 2; i++ {
		a := args[i]
		switch {
		case !strings.HasPrefix(a, "-"):
			words = append(words, a)
		case valueFlags[a]:
			i++
		}
	}
	if len(words) > 0 && aliases[words[0]] != "" {
		words[0] = aliases[words[0]]
	}
	return strings.Join(words, " ")
}

// isTrue reads a boolean flag's attached value as the CLI does. A value the
// CLI would refuse reads as def.
func isTrue(val string, def bool) bool {
	if on, err := strconv.ParseBool(val); err == nil {
		return on
	}
	return def
}

// remoteTarget describes the remote database args point at, and reports false
// when they point at the local stack. A remote flag wins over --local, since
// the CLI refuses the pair rather than choosing local.
func remoteTarget(args []string, def defaultTarget) (string, bool) {
	local := false
	for i := 0; i < len(args); i++ {
		name, val, attached := strings.Cut(args[i], "=")
		if !attached && valueFlags[name] && i+1 < len(args) {
			i++
			val = args[i]
		}
		switch name {
		case "--linked":
			// Unreadable, it may be on: local is what has to be shown.
			if !attached || isTrue(val, true) {
				return "the linked project", true
			}
		case "--project-ref":
			return "project " + strings.ReplaceAll(val, unreadable, "(unreadable)"), true
		case "--db-url":
			host, remote := dbURLHost(val)
			if remote {
				return host, true
			}
			local = true
		case "--local":
			local = !attached || isTrue(val, false)
		}
	}

	switch def {
	case alwaysRemote:
		return "the Supabase platform", true
	case remoteByDefault:
		if !local {
			return "the linked project (this command's default without --local)", true
		}
	case localByDefault:
	}
	return "", false
}

// dbURLHost returns a --db-url's host for the reason, never the whole URL,
// which carries the password. A URL that cannot be read -- most often a
// variable the hook cannot expand -- counts as remote.
func dbURLHost(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "an unreadable --db-url (the hook cannot see where it points)", true
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return "", false
	}
	return "the database at " + u.Hostname(), true
}

// hasHelp reports a call that only prints usage. A flag's value is stepped
// over, so `--password -h` is a password.
func hasHelp(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--help" || a == "-h":
			return true
		case valueFlags[a]:
			i++
		}
	}
	return false
}
