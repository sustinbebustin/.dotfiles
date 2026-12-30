package awscli

import (
	"strings"

	"agent-hooks/internal/shell"
)

// globalValueFlags are the CLI's global options that take a value, so the word
// after them is not the service or operation.
var globalValueFlags = map[string]bool{
	"--profile": true, "--region": true, "--output": true, "--query": true, endpointFlag: true,
	"--color": true, "--ca-bundle": true, "--cli-read-timeout": true, "--cli-connect-timeout": true,
	"--cli-binary-format": true, "--cli-error-format": true,
}

// globalBoolFlags are the CLI's global options that take no value.
var globalBoolFlags = map[string]bool{
	"--debug": true, "--no-paginate": true, "--no-sign-request": true, "--no-verify-ssl": true,
	"--no-cli-pager": true, "--cli-auto-prompt": true, "--no-cli-auto-prompt": true,
}

// canonical returns the global option flag stands for. The CLI accepts any
// unambiguous prefix of one (`--prof`, `--endpoint-ur`), so a guard that only
// knew the full spelling would miss the profile a call names. Anything else
// comes back unchanged.
func canonical(flag string) string {
	if globalValueFlags[flag] || globalBoolFlags[flag] || len(flag) < 3 || !strings.HasPrefix(flag, "--") {
		return flag
	}
	match := ""
	for _, flags := range []map[string]bool{globalValueFlags, globalBoolFlags} {
		for full := range flags {
			if strings.HasPrefix(full, flag) {
				if match != "" {
					return flag
				}
				match = full
			}
		}
	}
	if match == "" {
		return flag
	}
	return match
}

// operation is the service and operation an aws call names, such as
// {"sqs", "get-queue-attributes"} or {"s3", "ls"}.
type operation struct {
	service, name string
}

func (o operation) String() string { return o.service + " " + o.name }

// findOperation returns the first two positional words, stepping over global
// options, and the arguments after them. It fails on anything it cannot read
// for certain before the operation -- an unreadable word, an option it does not
// know -- since either could change which words those are.
func findOperation(args []shell.Arg) (op operation, rest []shell.Arg, ok bool) {
	words := make([]string, 0, 2)
	i := 0
	for ; i < len(args) && len(words) < 2; i++ {
		a := args[i]
		// An unreadable word is as written, quotes included: `--region="$R"`.
		flag, _, attached := strings.Cut(strings.TrimLeft(a.Text, `"'`), "=")
		flag = canonical(flag)
		if !a.Literal && (!attached || !globalValueFlags[flag]) {
			return operation{}, nil, false
		}
		switch {
		case globalValueFlags[flag]:
			if attached {
				continue
			}
			// The value is one word even when it cannot be read: `--profile "$P"`.
			i++
		case globalBoolFlags[flag]:
		case strings.HasPrefix(a.Text, "-"):
			return operation{}, nil, false
		default:
			words = append(words, a.Text)
		}
	}
	if len(words) < 2 {
		return operation{}, nil, false
	}
	return operation{service: words[0], name: words[1]}, args[i:], true
}

// printsHelp reports a call that shows a manual page and runs nothing:
// `aws help`, `aws s3 help`, `aws s3 rm help`. After an operation the CLI
// takes the word that way only when it is the one argument; anywhere else it
// is an operand (`aws lambda invoke --function-name f help`).
func printsHelp(op operation, rest []shell.Arg) bool {
	return op.service == "help" || op.name == "help" || (len(rest) == 1 && rest[0] == shell.Lit("help"))
}

// readOnlyPrefixes start operations that only read. The CLI's naming is
// consistent enough that a prefix is a better list than one maintained by hand
// per service; the exceptions are in sensitiveReads.
var readOnlyPrefixes = []string{"describe-", "list-", "get-", "head-", "batch-get-", "search-", "lookup-"}

// readOnlyExtras are reads whose names do not start with a read-only prefix.
var readOnlyExtras = map[string]bool{
	"logs filter-log-events": true,
	"logs tail":              true,
	// Starts a Logs Insights query: it reads log events, and what it creates is
	// the query's own result set.
	"logs start-query": true,
	"s3 ls":            true,
	// The policy simulator evaluates policies and changes none.
	"iam simulate-principal-policy": true,
	"iam simulate-custom-policy":    true,
	"dynamodb query":                true,
	"dynamodb scan":                 true,
	// Signs in through the browser and checks a template; neither changes a
	// resource.
	"sso login":                        true,
	"sso logout":                       true,
	"cloudformation validate-template": true,
	// Prints the profile's settings with the keys masked.
	"configure list":          true,
	"configure list-profiles": true,
}

// sensitiveReads match a read-only prefix but return secrets, mint
// credentials, or download data, so the readOnly policy still asks for them.
var sensitiveReads = map[string]bool{
	// Secret values.
	"secretsmanager get-secret-value":       true,
	"ssm get-parameter":                     true,
	"ssm get-parameters":                    true,
	"ssm get-parameters-by-path":            true,
	"ssm get-parameter-history":             true,
	"lightsail get-instance-access-details": true,
	"lightsail get-bucket-access-keys":      true,
	"apigateway get-api-key":                true,
	"apigateway get-api-keys":               true,
	"appsync list-api-keys":                 true,
	"cognito-idp describe-user-pool-client": true,
	"glue get-connection":                   true,
	"glue get-connections":                  true,
	"codepipeline get-job-details":          true,
	"gamelift get-compute-access":           true,
	"s3control get-data-access":             true,
	// Credentials and tokens.
	"sts get-session-token":                     true,
	"sts get-federation-token":                  true,
	"sso get-role-credentials":                  true,
	"ecr get-login-password":                    true,
	"ecr get-authorization-token":               true,
	"codeartifact get-authorization-token":      true,
	"ec2 get-password-data":                     true,
	"eks get-token":                             true,
	"redshift get-cluster-credentials":          true,
	"redshift get-cluster-credentials-with-iam": true,
	"redshift-serverless get-credentials":       true,
	"connect get-federation-token":              true,
	// Object data, written to a local file.
	"s3api get-object":         true,
	"s3api get-object-torrent": true,
}

// sensitiveWords mark an operation that hands back a credential whatever the
// service: get-cluster-session-credentials, get-compute-auth-token,
// get-relational-database-master-user-password, list-user-pool-client-secrets.
// `secret` alone is left out: secretsmanager list-secrets and describe-secret
// return names and metadata.
var sensitiveWords = []string{"credentials", "password", "-token", "client-secret", "secret-value", "api-key"}

// isReadOnly reports whether op only reads AWS state and returns nothing
// secret. Every cognito-identity get-* is excluded: get-id creates an identity
// and get-credentials-for-identity mints credentials.
func isReadOnly(op operation) bool {
	key := op.String()
	if sensitiveReads[key] || (op.service == "cognito-identity" && strings.HasPrefix(op.name, "get-")) {
		return false
	}
	for _, word := range sensitiveWords {
		if strings.Contains(op.name, word) {
			return false
		}
	}
	// `aws <service> wait <condition>` polls a describe- call until it holds.
	if readOnlyExtras[key] || op.name == "wait" {
		return true
	}
	for _, p := range readOnlyPrefixes {
		if strings.HasPrefix(op.name, p) {
			return true
		}
	}
	return false
}
