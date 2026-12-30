// Package awscli guards AWS CLI calls that reach real AWS. What a call may do
// depends on the profile it runs under, set per machine in the hook config
// (awsCli.profiles): allow, readOnly, ask or deny.
//
// It is a tripwire for an `aws` call whose service and operation are written
// out (see package shell). A profile marked deny or ask applies as soon as the
// command names it. A profile marked allow is an exemption, and an exemption
// has to be proven: a call that writes asks unless nothing in the command or
// the hook's environment leaves room for another profile or other credentials.
// A call that only reads (describe-, list-, get- and the like, minus the reads
// that return secrets) runs under any profile not marked ask or deny,
// including one that cannot be read.
//
// A call aimed at a local endpoint (LocalStack) never reaches AWS and is left
// alone, directly or through a function named aws that the command declares to
// aim every call there, as is one whose operation the reader cannot work out.
package awscli

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"agent-hooks/internal/config"
	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// Name identifies this rule to the dispatcher.
const Name = "block-aws-cli"

const (
	profileFlag  = "--profile"
	endpointFlag = "--endpoint-url"
)

// Check returns the worst verdict over the command's aws calls.
func Check(req *hook.Request) hook.Verdict {
	var verdicts []hook.Verdict
	calls := req.Calls()
	for i := range calls {
		if c := &calls[i]; c.Name() == "aws" {
			verdicts = append(verdicts, checkCall(req, c))
		}
	}
	return hook.Merge(verdicts)
}

func checkCall(req *hook.Request, c *shell.Call) hook.Verdict {
	args := c.Args[1:]
	op, rest, ok := findOperation(args)
	if !ok || printsHelp(op, rest) {
		return hook.Allowed()
	}
	g := readGlobals(args)
	if c.Shadowed {
		if isLocalFunction(c, g) {
			return hook.Allowed()
		}
		return checkFunction(req, c, op, g)
	}
	if isLocal(c, g) {
		return hook.Allowed()
	}
	return judge(req, op, resolveProfile(c, g))
}

// checkFunction returns the worst verdict on op over the profile the call
// names and those the function it may run gives the CLI. The function can add a
// profile or an endpoint of its own, so none of them is proven.
func checkFunction(req *hook.Request, c *shell.Call, op operation, g globals) hook.Verdict {
	profile := resolveProfile(c, g)
	profile.proven = false
	verdicts := []hook.Verdict{judge(req, op, profile)}
	// ok is false for a function that is not sure to run; the call's own
	// profile is then all there is to go by.
	body, _ := c.Body()
	for i := range body {
		step := &body[i]
		if step.Name() != "aws" {
			continue
		}
		added := resolveProfile(step, readGlobals(step.Args[1:]))
		added.proven = false
		if listed := req.Config.AWSProfiles[added.name]; added.named && added.name != profile.name &&
			(listed == config.AWSAsk || listed == config.AWSDeny) {
			verdicts = append(verdicts, judge(req, op, added))
		}
	}
	return hook.Merge(verdicts)
}

// judge applies the policy of the profile op runs under.
func judge(req *hook.Request, op operation, profile profileRead) hook.Verdict {
	policy := config.AWSReadOnly
	who := "an AWS profile the guard could not read from the command"
	if profile.named {
		who = fmt.Sprintf("AWS profile %q", profile.name)
		// Nothing says an unlisted profile may write, and nothing says it may
		// not read. allow is believed only when no other profile or
		// credentials could be the ones in use.
		if listed, ok := req.Config.AWSProfiles[profile.name]; ok && (listed != config.AWSAllow || profile.proven) {
			policy = listed
		}
	}
	switch policy {
	case config.AWSAllow:
		return hook.Allowed()
	case config.AWSDeny:
		return hook.Denied(fmt.Sprintf("Blocked: `aws %s` would run under %s, which the hook config "+
			"(awsCli.profiles) marks deny. Nothing was run. If the call is really intended, the user has to "+
			"run it themselves.", op, who))
	case config.AWSAsk:
		return hook.Asked(fmt.Sprintf("`aws %s` runs under %s, which the hook config marks ask. Allow?", op, who))
	case config.AWSReadOnly:
		if isReadOnly(op) {
			return hook.Allowed()
		}
	}
	return hook.Asked(fmt.Sprintf("`aws %s` changes AWS state or returns a secret, under %s. Allow? "+
		"(Only a profile marked allow in the hook config writes unprompted, and only when the command "+
		"shows it: --profile, or AWS_PROFILE exported or set in front of the call.)", op, who))
}

// globals are the global options of an aws call that decide where it goes.
type globals struct {
	// profile and endpoint are the last --profile and --endpoint-url values,
	// which is the one the CLI uses. A value that is not Literal was given but
	// cannot be read.
	profile, endpoint       shell.Arg
	hasProfile, hasEndpoint bool
	// doubt reports an unreadable word that could itself be an option, such
	// as `$ARGS` holding `--profile prod`.
	doubt bool
}

func readGlobals(args []shell.Arg) globals {
	var g globals
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			// The word after an option is that option's value, whatever it
			// holds: `--instance-ids "$ID"`.
			if i == 0 || !isOptionWord(args[i-1]) {
				g.doubt = true
			}
			continue
		}
		flag, value, attached := strings.Cut(a.Text, "=")
		flag = canonical(flag)
		if flag != profileFlag && flag != endpointFlag {
			continue
		}
		v := shell.Lit(value)
		if !attached {
			if i+1 >= len(args) {
				continue
			}
			i++
			v = args[i]
		}
		if flag == profileFlag {
			g.profile, g.hasProfile = v, true
		} else {
			g.endpoint, g.hasEndpoint = v, true
		}
	}
	return g
}

// isOptionWord reports a readable option that takes the next word as its
// value: `--name`, not `--name=value` or one known to take none.
func isOptionWord(a shell.Arg) bool {
	return a.Literal && strings.HasPrefix(a.Text, "--") && !strings.Contains(a.Text, "=") &&
		!globalBoolFlags[canonical(a.Text)] && !strings.HasPrefix(a.Text, "--no-") && !boolOptions[a.Text]
}

// boolOptions are the common options of single operations that take no value,
// so an unreadable word after one may be an option itself: `--delete $EXTRA`.
var boolOptions = map[string]bool{
	"--delete": true, "--recursive": true, "--dryrun": true, "--dry-run": true, "--quiet": true, "--force": true,
	"--only-show-errors": true, "--exact-timestamps": true, "--size-only": true, "--follow-symlinks": true,
	"--ignore-glacier-warnings": true, "--force-glacier-transfer": true, "--human-readable": true,
	"--summarize": true, "--follow": true, "--force-new-deployment": true, "--enable-execute-command": true,
	"--skip-final-snapshot": true, "--apply-immediately": true, "--publish": true, "--with-decryption": true,
	"--overwrite": true, "--force-delete-without-recovery": true, "--include-shadow-trails": true,
}

// credentialVars give the CLI credentials or configuration of their own, so
// the profile's name no longer says whose account a call reaches.
var credentialVars = []string{
	"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN",
	"AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
}

// profileRead is the profile a call runs under, as far as the command shows.
type profileRead struct {
	name string
	// named is false when the profile is given but cannot be read.
	named bool
	// proven is false when the command leaves room for another profile: an
	// unreadable word that could be a --profile option, a variable the reader
	// cannot see, or credentials given directly.
	proven bool
}

func resolveProfile(c *shell.Call, g globals) profileRead {
	proven := !g.doubt
	for _, name := range credentialVars {
		if _, set, known := c.Var(name); set || !known || os.Getenv(name) != "" {
			proven = false
		}
	}
	if g.hasProfile {
		return profileRead{name: g.profile.Text, named: g.profile.Literal, proven: proven && g.profile.Literal}
	}
	for _, name := range []string{"AWS_PROFILE", "AWS_DEFAULT_PROFILE"} {
		value, set, known := c.Var(name)
		if !known {
			return profileRead{}
		}
		if !set {
			value = os.Getenv(name)
		}
		if value != "" {
			return profileRead{name: value, named: true, proven: proven}
		}
	}
	return profileRead{name: "default", named: true, proven: proven}
}

// isLocal reports a call proven to aim at an endpoint on this machine,
// through --endpoint-url or AWS_ENDPOINT_URL.
func isLocal(c *shell.Call, g globals) bool {
	if g.doubt {
		return false
	}
	endpoint := g.endpoint.Text
	if g.hasEndpoint {
		if !g.endpoint.Literal {
			return false
		}
	} else {
		// A per-service endpoint outranks the general one, and the CLI can be
		// told to ignore both.
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AWS_ENDPOINT_URL_") || strings.HasPrefix(kv, "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=") {
				return false
			}
		}
		if c.SetsPrefix("AWS_ENDPOINT_URL_") || c.SetsPrefix("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS") {
			return false
		}
		value, set, known := c.Var("AWS_ENDPOINT_URL")
		if !known {
			return false
		}
		if !set {
			value = os.Getenv("AWS_ENDPOINT_URL")
		}
		endpoint = value
	}
	return isLoopback(endpoint)
}

// isLocalFunction reports a call to a function named aws that the command
// declared, when the function is proven to aim what it runs at an endpoint on
// this machine: `aws() { sealed --endpoint http://127.0.0.1:4566 aws "$@"; }`.
// Its every step has to show the endpoint or be one of harmlessSteps.
func isLocalFunction(c *shell.Call, g globals) bool {
	// An endpoint among the call's words would follow the function's own.
	if c.VarsUnknown || g.doubt || g.hasEndpoint {
		return false
	}
	body, ok := c.Body()
	if !ok {
		return false
	}
	local := false
	for i := range body {
		step := &body[i]
		switch {
		case len(step.Args) == 0:
		case step.VarsUnknown || step.Shadowed:
			return false
		case harmlessSteps[step.Name()]:
		case aimsAtLoopback(step.Args[1:]):
			local = true
		default:
			return false
		}
	}
	return local
}

// harmlessSteps are the commands a function may run beside the one it aims:
// they neither run the words they are given nor change the function's own.
var harmlessSteps = map[string]bool{"echo": true, "printf": true, "return": true, "cd": true}

// aimsAtLoopback reports arguments that give an endpoint (--endpoint-url, or a
// wrapper's own --endpoint), every one of them on this machine, and leave no
// room for another: the only unreadable word is the function's own arguments.
func aimsAtLoopback(args []shell.Arg) bool {
	found := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Literal {
			if a.Text != `"$@"` {
				return false
			}
			continue
		}
		flag, value, attached := strings.Cut(a.Text, "=")
		if canonical(flag) != endpointFlag {
			continue
		}
		if !attached {
			i++
			if i >= len(args) || !args[i].Literal {
				return false
			}
			value = args[i].Text
		}
		if !isLoopback(value) {
			return false
		}
		found = true
	}
	return found
}

// isLoopback reports whether endpoint is a URL on this machine.
func isLoopback(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	switch host := u.Hostname(); {
	case host == "localhost", host == "127.0.0.1", host == "::1":
		return true
	case strings.HasSuffix(host, ".localhost"), strings.HasSuffix(host, "localhost.localstack.cloud"):
		return true
	}
	return false
}
