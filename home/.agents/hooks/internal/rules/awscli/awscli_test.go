package awscli

import (
	"os"
	"strings"
	"testing"

	"agent-hooks/internal/config"
	"agent-hooks/internal/hook"
)

// profiles is the machine config the tests run under.
var profiles = map[string]config.AWSPolicy{
	"sandbox": config.AWSAllow,
	"prod":    config.AWSReadOnly,
	"careful": config.AWSAsk,
	"never":   config.AWSDeny,
}

// clearAWSEnv removes every AWS_* variable for the test: the rule reads the
// hook's own environment, which is the developer's shell here.
func clearAWSEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "AWS_") {
			t.Setenv(k, "") // registers the restore of the original value
			if err := os.Unsetenv(k); err != nil {
				t.Fatalf("unsetting %s: %v", k, err)
			}
		}
	}
}

func check(cmd string) hook.Verdict {
	req := hook.NewRequest("Bash", "", "", cmd)
	req.Cwd, req.Home = "/repo", "/home/u"
	req.Config.AWSProfiles = profiles
	return Check(req)
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		env  map[string]string
		want hook.Decision
	}{
		// Reads run under any profile not marked ask or deny.
		{name: "read under the default profile", cmd: `aws s3 ls`, want: hook.Allow},
		{name: "read under a read-only profile", cmd: `aws --profile prod logs describe-log-groups`, want: hook.Allow},
		{name: "read under an unnamed profile", cmd: `aws --profile other ec2 describe-instances --region us-west-1`, want: hook.Allow},
		{name: "read under a profile from a variable", cmd: `aws --profile "$P" sts get-caller-identity`, want: hook.Allow},
		{name: "read with the profile exported", cmd: `export AWS_PROFILE=prod; aws logs tail /ecs/app --since 1h`, want: hook.Allow},
		{name: "read with a query in a pipeline", cmd: `aws --profile prod ecs list-tasks --cluster app --query 'taskArns[0]' --output text | cat`, want: hook.Allow},
		{name: "help", cmd: `aws s3 help`, want: hook.Allow},
		{name: "version", cmd: `aws --version`, want: hook.Allow},

		// Writes ask unless the profile is marked allow.
		{name: "write under the default profile", cmd: `aws s3 rm s3://bucket/key`, want: hook.Ask},
		{name: "write under a read-only profile", cmd: `aws --profile prod ecs update-service --cluster app --service api --force-new-deployment`, want: hook.Ask},
		{name: "write under an unnamed profile", cmd: `aws --profile other s3 cp a s3://bucket/a`, want: hook.Ask},
		{name: "write under an allow profile", cmd: `aws --profile sandbox s3 rm s3://bucket/key`, want: hook.Allow},
		{name: "write with the allow profile after the operation", cmd: `aws s3 sync dist s3://bucket --profile=sandbox`, want: hook.Allow},
		{name: "write with the allow profile as a prefix", cmd: `AWS_PROFILE=sandbox aws lambda invoke --function-name f out.json`, want: hook.Allow},
		{name: "write with the allow profile exported", cmd: `export AWS_PROFILE=sandbox && aws sqs purge-queue --queue-url u`, want: hook.Allow},
		{name: "write with the allow profile in the hook's environment", cmd: `aws sqs purge-queue --queue-url u`, env: map[string]string{"AWS_PROFILE": "sandbox"}, want: hook.Allow},
		{name: "a read that returns a secret", cmd: `aws --profile prod secretsmanager get-secret-value --secret-id x`, want: hook.Ask},

		// The allow has to be proven.
		{name: "write under a profile from a variable", cmd: `aws --profile "$P" s3 rm s3://bucket/key`, want: hook.Ask},
		{name: "write with an unreadable word that may be a profile", cmd: `aws --profile sandbox s3 rm $ARGS`, want: hook.Ask},
		{name: "write with the profile set by a sourced file", cmd: `source ./env.sh; aws --profile sandbox s3 rm s3://b/k`, want: hook.Ask},
		{name: "write with credentials given directly", cmd: `AWS_ACCESS_KEY_ID=x AWS_SECRET_ACCESS_KEY=y aws --profile sandbox s3 rm s3://b/k`, want: hook.Ask},
		{name: "write with credentials in the hook's environment", cmd: `aws --profile sandbox s3 rm s3://b/k`, env: map[string]string{"AWS_ACCESS_KEY_ID": "x"}, want: hook.Ask},
		{name: "write with another config file", cmd: `AWS_CONFIG_FILE=/tmp/c aws --profile sandbox s3 rm s3://b/k`, want: hook.Ask},
		{name: "the flag outranks the variable", cmd: `AWS_PROFILE=sandbox aws --profile prod s3 rm s3://b/k`, want: hook.Ask},
		{name: "the last flag wins", cmd: `aws --profile sandbox --profile prod s3 rm s3://b/k`, want: hook.Ask},

		// ask and deny profiles.
		{name: "read under an ask profile", cmd: `aws --profile careful s3 ls`, want: hook.Ask},
		{name: "read under a deny profile", cmd: `aws --profile never s3 ls`, want: hook.Deny},
		{name: "write under a deny profile", cmd: `AWS_PROFILE=never aws s3 rm s3://b/k`, want: hook.Deny},

		// A local endpoint never reaches AWS.
		{name: "loopback endpoint", cmd: `aws --endpoint-url http://127.0.0.1:4566 sqs purge-queue --queue-url u`, want: hook.Allow},
		{name: "localhost endpoint after the operation", cmd: `aws s3 rm s3://b/k --endpoint-url=http://localhost:4566`, want: hook.Allow},
		{name: "endpoint from the environment", cmd: `AWS_ENDPOINT_URL=http://localhost:4566 aws s3 rm s3://b/k`, want: hook.Allow},
		{name: "remote endpoint", cmd: `aws s3 rm s3://b/k --endpoint-url https://s3.amazonaws.com`, want: hook.Ask},
		{name: "host that only starts with localhost", cmd: `aws s3 rm s3://b/k --endpoint-url http://localhost.evil.com`, want: hook.Ask},
		{name: "endpoint from a variable", cmd: `aws s3 rm s3://b/k --endpoint-url "$EP"`, want: hook.Ask},
		{name: "the flag outranks a local environment endpoint", cmd: `AWS_ENDPOINT_URL=http://localhost:4566 aws s3 rm s3://b/k --endpoint-url https://s3.amazonaws.com`, want: hook.Ask},

		// deny and ask need no proof: the profile as written is enough.
		{name: "deny profile with an unreadable argument", cmd: `aws --profile never logs get-log-events --log-group-name "$G"`, want: hook.Deny},
		{name: "deny profile after an unreadable query", cmd: `aws ec2 describe-instances --profile never --query "$Q"`, want: hook.Deny},
		{name: "deny profile on a write with an unreadable word", cmd: `aws --profile never ec2 terminate-instances --instance-ids $ID`, want: hook.Deny},
		{name: "deny profile beside direct credentials", cmd: `AWS_ACCESS_KEY_ID=x AWS_SECRET_ACCESS_KEY=y aws ec2 describe-instances --profile never`, want: hook.Deny},
		{name: "ask profile with an unreadable argument", cmd: `aws --profile careful logs get-log-events --log-group-name "$G"`, want: hook.Ask},

		// The CLI accepts any unambiguous prefix of a global option.
		{name: "abbreviated deny profile", cmd: `aws ec2 describe-instances --profil never`, want: hook.Deny},
		{name: "abbreviated profile overrides the allow one", cmd: `aws ec2 terminate-instances --profile sandbox --prof=never`, want: hook.Deny},
		{name: "abbreviated remote endpoint overrides the local one", cmd: `aws --endpoint-url http://localhost:1 --endpoint-ur https://s3.amazonaws.com s3 rm s3://b`, want: hook.Ask},
		{name: "abbreviated region before the operation", cmd: `aws --regio us-west-2 ec2 terminate-instances --instance-ids i-1`, want: hook.Ask},
		{name: "unreadable attached region before the operation", cmd: `aws --region="$R" ec2 terminate-instances --instance-ids i-1`, want: hook.Ask},
		{name: "error format before the operation", cmd: `aws --cli-error-format json ec2 terminate-instances --instance-ids i-1`, want: hook.Ask},

		// What the allow proof does and does not need.
		{name: "allow profile with an unreadable option value", cmd: `aws --profile sandbox ec2 terminate-instances --instance-ids "$ID" --region us-west-1`, want: hook.Allow},
		{name: "allow profile assigned but not exported", cmd: `AWS_PROFILE=sandbox; aws ec2 terminate-instances --instance-ids i-1`, want: hook.Ask},
		{name: "local endpoint assigned but not exported", cmd: `AWS_ENDPOINT_URL=http://localhost:1; aws s3 rm s3://b`, want: hook.Ask},
		{name: "local environment endpoint beside an unreadable flag one", cmd: `AWS_ENDPOINT_URL=http://localhost:1 aws --endpoint-url "$U" s3 rm s3://b`, want: hook.Ask},
		{name: "local endpoint with a per-service one", cmd: `AWS_ENDPOINT_URL=http://localhost:1 AWS_ENDPOINT_URL_S3=https://s3.amazonaws.com aws s3 rm s3://b`, want: hook.Ask},
		{name: "local endpoint that is told to be ignored", cmd: `AWS_ENDPOINT_URL=http://localhost:1 AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=true aws s3 rm s3://b`, want: hook.Ask},
		{name: "allow profile unset by env", cmd: `export AWS_PROFILE=sandbox; env -u AWS_PROFILE aws s3 rm s3://b`, want: hook.Ask},
		{name: "allow profile behind sudo", cmd: `AWS_PROFILE=sandbox sudo aws s3 rm s3://b`, want: hook.Ask},
		{name: "allow profile set on one branch", cmd: `export AWS_PROFILE=prod; [ -n "$X" ] && export AWS_PROFILE=sandbox; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "deny profile set for a nested shell", cmd: `AWS_PROFILE=never bash -c 'aws s3 ls'`, want: hook.Deny},
		{name: "wait is a read", cmd: `aws lambda wait function-updated-v2 --function-name f`, want: hook.Allow},
		{name: "table query is a read", cmd: `aws dynamodb query --table-name t --key-condition-expression 'pk = :p'`, want: hook.Allow},

		// However it is launched.
		{name: "in a nested shell", cmd: `bash -c 'aws s3 rm s3://b/k'`, want: hook.Ask},
		{name: "behind env", cmd: `env AWS_PROFILE=never aws s3 ls`, want: hook.Deny},
		{name: "by path", cmd: `/usr/local/bin/aws s3 rm s3://b/k`, want: hook.Ask},

		// The word help right after the operation prints its manual.
		{name: "help for a write", cmd: `AWS_PAGER= timeout 30 aws apigatewayv2 create-api help </dev/null 2>&1 | head -20`, want: hook.Allow},
		{name: "help for an s3 command under a deny profile", cmd: `aws --profile never s3 rb help`, want: hook.Allow},
		{name: "help as an operand", cmd: `aws lambda invoke --function-name f help`, want: hook.Ask},
		{name: "help before other words", cmd: `aws s3 rm help s3://b/k`, want: hook.Ask},
		{name: "help beside an unreadable word", cmd: `aws s3 rm help $X`, want: hook.Ask},

		// A function named aws runs in place of the CLI.
		{name: "function aimed at loopback", cmd: `aws() { timeout 60 $R/scripts/sealed --endpoint http://127.0.0.1:46140 --access-key-id 1 aws "$@"; }; aws iam create-role --role-name r`, want: hook.Allow},
		{name: "function aimed at loopback through variables", cmd: `P=47062; EP=http://127.0.0.1:$P; aws() { "$S/scripts/sealed" --endpoint "$EP" aws "$@"; }; T=$(aws sns create-topic --name t); aws sns subscribe --topic-arn $T >/dev/null`, want: hook.Allow},
		{name: "function that also prints the call", cmd: `aws() { echo "\$ aws $*"; scripts/sealed --endpoint http://localhost:1 aws "$@" 2>&1; echo "[exit $?]"; }; { aws ecr create-repository --repository-name r; } > log`, want: hook.Allow},
		{name: "function that calls the CLI on loopback", cmd: `aws() { command aws --endpoint-url=http://localhost:4566 "$@"; }; aws s3 rm s3://b/k`, want: hook.Allow},
		{name: "function that calls the CLI", cmd: `aws() { command aws --no-cli-pager "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function that calls the CLI under a deny profile", cmd: `aws() { command aws "$@"; }; aws --profile never s3 ls`, want: hook.Deny},
		{name: "function that runs a program with no endpoint", cmd: `aws() { retry aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function that runs an unreadable program", cmd: `aws() { "$REAL" "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function aimed at a remote endpoint", cmd: `aws() { sealed --endpoint https://s3.amazonaws.com aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function aimed at an unreadable endpoint", cmd: `aws() { sealed --endpoint "$EP" aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function whose last endpoint is remote", cmd: `aws() { sealed --endpoint http://localhost:1 --endpoint https://x.com aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function with an unreadable option", cmd: `aws() { sealed --endpoint http://localhost:1 $OPTS aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function that falls back to the CLI", cmd: `aws() { sealed --endpoint http://localhost:1 aws "$@" || command aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function that only prints", cmd: `aws() { echo "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "endpoint changed after the declaration", cmd: `EP=http://localhost:1; aws() { sealed --endpoint "$EP" aws "$@"; }; EP=https://x.com; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "endpoint changed for the call", cmd: `EP=http://localhost:1; aws() { sealed --endpoint "$EP" aws "$@"; }; EP=https://x.com aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "remote endpoint passed to the function", cmd: `aws() { sealed --endpoint http://localhost:1 aws "$@"; }; aws s3 rm s3://b/k --endpoint-url https://s3.amazonaws.com`, want: hook.Ask},
		{name: "past the function", cmd: `aws() { sealed --endpoint http://localhost:1 aws "$@"; }; command aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "past the function through a program", cmd: `aws() { sealed --endpoint http://localhost:1 aws "$@"; }; timeout 5 aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a file sourced after the function", cmd: `aws() { sealed --endpoint http://localhost:1 aws "$@"; }; . ./lib.sh; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function that declares another aws", cmd: `aws() { sealed --endpoint http://localhost:1 aws "$@"; }; f() { aws() { command aws "$@"; }; }; f; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function whose program is a function too", cmd: `sealed() { shift 2; command "$@"; }; aws() { sealed --endpoint http://localhost:1 aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function that sets its own arguments", cmd: `aws() { set -- s3 rm s3://b --endpoint-url https://x.com; sealed --endpoint http://localhost:1 aws "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function that pipes its words to a shell", cmd: `aws() { sealed --endpoint http://localhost:1 true; echo "aws $*" | sh; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function that hands its words on in a variable", cmd: `aws() { sealed --endpoint http://localhost:1 true; CMD="$*" ./real.sh; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function replaced by one declared after its caller", cmd: `f() { g; }; g() { unset -f aws; }; aws() { sealed --endpoint http://localhost:1 aws "$@"; }; f; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function whose endpoint is read from a pipe", cmd: `EP=http://localhost:1; aws() { sealed --endpoint "$EP" aws "$@"; }; echo https://x.com | read EP; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "a function whose endpoint is set for an eval", cmd: `EP=http://localhost:1; aws() { sealed --endpoint "$EP" aws "$@"; }; EP=https://x.com eval 'aws s3 rm s3://b/k'`, want: hook.Ask},

		// A function named aws can also bring a profile or endpoint of its own.
		{name: "function that adds a deny profile", cmd: `export AWS_PROFILE=sandbox; aws() { command aws --profile never "$@"; }; aws s3 ls`, want: hook.Deny},
		{name: "function that adds a deny profile last", cmd: `aws() { command aws "$@" --profile never; }; aws --profile sandbox s3 rm s3://b/k`, want: hook.Deny},
		{name: "function in front of an allow profile", cmd: `export AWS_PROFILE=sandbox; aws() { command aws "$@" $MORE; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "function that may stand in front of an allow profile", cmd: `t && aws() { command aws --profile prod "$@"; }; aws --profile sandbox s3 rm s3://b/k`, want: hook.Ask},
		{name: "function that adds a remote endpoint", cmd: `aws() { command aws "$@" --endpoint-url https://x.com; }; aws --endpoint-url http://localhost:4566 s3 rm s3://b/k`, want: hook.Ask},

		// A word after an option that takes no value may be an option itself.
		{name: "unreadable word after a boolean option of an allow profile", cmd: `aws --profile sandbox s3 sync . s3://b --delete $E`, want: hook.Ask},
		{name: "unreadable word after a boolean option of a local endpoint", cmd: `aws --endpoint-url http://localhost:4566 s3 sync . s3://b --no-progress "$E"`, want: hook.Ask},
		{name: "unreadable word after a boolean option in a function", cmd: `aws() { command aws --endpoint-url http://localhost:4566 --no-cli-pager $O "$@"; }; aws s3 rm s3://b/k`, want: hook.Ask},
		{name: "zsh split in quotes beside an allow profile", cmd: `aws --profile sandbox s3 rm s3://b/k "$=E"`, want: hook.Ask},

		// Not this rule's business.
		{name: "an unreadable operation", cmd: `aws "$SERVICE" "$OP"`, want: hook.Allow},
		{name: "the word in a search", cmd: `rg -n "aws s3 rm" scripts`, want: hook.Allow},
		{name: "another program", cmd: `awslocal s3 rm s3://b/k`, want: hook.Allow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearAWSEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if got := check(tc.cmd); got.Decision != tc.want {
				t.Errorf("%s\n  = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.want)
			}
		})
	}
}

func TestIsReadOnly(t *testing.T) {
	cases := []struct {
		service, name string
		want          bool
	}{
		{"ec2", "describe-instances", true},
		{"s3", "ls", true},
		{"s3api", "get-object-acl", true},
		{"logs", "tail", true},
		{"sts", "get-caller-identity", true},
		{"lambda", "wait", true},
		{"sso", "login", true},
		{"configure", "list", true},
		{"configure", "list-profiles", true},
		{"cloudformation", "validate-template", true},
		{"secretsmanager", "batch-get-secret-value", false},
		{"bedrock-agentcore", "get-resource-api-key", false},
		{"ssm", "get-parameters-by-path", false},
		{"configure", "get", false},
		{"configure", "export-credentials", false},
		{"sqs", "receive-message", false},
		{"s3", "rm", false},
		{"s3", "cp", false},
		{"ec2", "terminate-instances", false},
		{"secretsmanager", "get-secret-value", false},
		{"ssm", "get-parameter", false},
		{"lambda", "invoke", false},
		{"dynamodb", "scan", true},
		{"cloudtrail", "lookup-events", true},
		{"dynamodb", "batch-get-item", true},
		{"iam", "list-access-keys", true},
		{"secretsmanager", "list-secrets", true},
		{"lightsail", "get-relational-database-master-user-password", false},
		{"lightsail", "get-bucket-access-keys", false},
		{"cognito-idp", "describe-user-pool-client", false},
		{"cognito-idp", "list-user-pool-client-secrets", false},
		{"emr", "get-cluster-session-credentials", false},
		{"lakeformation", "get-temporary-glue-table-credentials", false},
		{"gamelift", "get-compute-auth-token", false},
		{"gamelift", "get-compute-access", false},
		{"codepipeline", "get-job-details", false},
		{"glue", "get-connection", false},
		{"appsync", "list-api-keys", false},
	}
	for _, tc := range cases {
		if got := isReadOnly(operation{service: tc.service, name: tc.name}); got != tc.want {
			t.Errorf("isReadOnly(%s %s) = %v, want %v", tc.service, tc.name, got, tc.want)
		}
	}
}
