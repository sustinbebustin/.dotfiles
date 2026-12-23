package supabaseremote

import (
	"strings"
	"testing"

	"agent-hooks/internal/hook"
)

func check(cmd string) hook.Verdict {
	req := hook.NewRequest("Bash", "", "", cmd)
	req.Cwd, req.Home = "/repo", "/home/u"
	return Check(req)
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want hook.Decision
	}{
		// Local work.
		{"db reset locally", `supabase db reset`, hook.Allow},
		{"db reset with --local", `supabase db reset --local`, hook.Allow},
		{"migration up locally", `pnpm exec supabase migration up`, hook.Allow},
		{"db push to local", `supabase db push --local`, hook.Allow},
		{"db query locally", `supabase db query "select 1"`, hook.Allow},
		{"local db url", `supabase db reset --db-url postgresql://postgres:postgres@127.0.0.1:54322/postgres`, hook.Allow},
		{"migration repair locally", `supabase migration repair --local --status applied 20260101000000`, hook.Allow},
		{"start, status, new migration", `supabase start && supabase status && supabase migration new add_table`, hook.Allow},
		{"gen types from the linked project", `supabase gen types typescript --linked > types.ts`, hook.Allow},
		{"remote dump is a read", `supabase db dump --linked -f schema.sql`, hook.Allow},
		{"migration list of the linked project", `supabase migration list --linked`, hook.Allow},
		{"help", `supabase db reset --linked --help`, hook.Allow},
		{"db push to a local db url", `supabase db push --db-url postgresql://postgres:postgres@localhost:54322/postgres`, hook.Allow},

		// Remote writes that wipe or delete: denied.
		{"db reset linked", `supabase db reset --linked`, hook.Deny},
		{"db reset by project ref", `supabase db reset --project-ref abcdefgh`, hook.Deny},
		{"db reset by remote db url", `supabase db reset --db-url postgresql://u:p@db.abc.supabase.co:5432/postgres`, hook.Deny},
		{"db reset by unreadable db url", `supabase db reset --db-url "$DATABASE_URL"`, hook.Deny},
		{"migration down linked", `supabase migration down --linked --last 1`, hook.Deny},
		{"projects delete", `supabase projects delete abcdefgh`, hook.Deny},
		{"branches delete", `supabase branches delete preview-1`, hook.Deny},
		{"a remote flag beats --local", `supabase db reset --local --linked`, hook.Deny},
		{"db reset by an attached unreadable db url", `supabase db reset --db-url="$DATABASE_URL"`, hook.Deny},
		{"an attached unreadable workdir", `supabase --workdir="$D" db reset --linked`, hook.Deny},
		{"linked spelled as 1", `supabase db reset --linked=1`, hook.Deny},
		{"linked spelled as TRUE", `supabase db reset --linked=TRUE`, hook.Deny},
		{"the migrations alias", `supabase migrations down --linked`, hook.Deny},
		{"a schema between the command words", `supabase db --schema public reset --linked`, hook.Deny},
		{"singular spellings", `supabase project delete abcdefgh && supabase branch delete preview-1`, hook.Deny},
		{"through corepack", `corepack pnpm exec supabase db reset --linked`, hook.Deny},
		{"pnpm at the workspace root", `pnpm -w supabase db reset --linked`, hook.Deny},
		{"pnpm filtered by an attached scoped name", `pnpm --filter=@acme/supabase supabase db reset --linked`, hook.Deny},
		{"pnpm in an attached directory", `pnpm --dir=packages/supabase supabase db push`, hook.Ask},
		{"a yarn workspace named supabase", `yarn workspace @acme/supabase supabase db push`, hook.Ask},
		{"an npm workspace named supabase", `npm -w supabase exec supabase db push`, hook.Ask},
		{"behind an env loader", `dotenv -e .env.local -- supabase db reset --linked`, hook.Deny},
		{"behind a secret loader", `op run -- supabase db reset --linked`, hook.Deny},
		{"a password that looks like help", `supabase db reset --linked --password -h`, hook.Deny},

		// Other remote writes: asked.
		{"db push defaults to the linked project", `supabase db push`, hook.Ask},
		{"db push linked", `supabase db push --linked --include-all`, hook.Ask},
		{"migration up linked", `supabase migration up --linked`, hook.Ask},
		{"migration repair defaults to remote", `pnpm exec supabase migration repair --status reverted 20261221161749`, hook.Ask},
		{"db query linked", `supabase db query --linked "delete from t"`, hook.Ask},
		{"storage rm", `supabase storage rm ss:///bucket/file --experimental`, hook.Ask},
		{"migration squash linked", `supabase migration squash --linked`, hook.Ask},

		// However it is launched.
		{"npx", `npx supabase db reset --linked`, hook.Deny},
		{"npx with a version", `npx -y supabase@latest db reset --linked`, hook.Deny},
		{"pnpm dlx", `pnpm dlx supabase db push`, hook.Ask},
		{"bunx", `bunx supabase db reset --linked`, hook.Deny},
		{"by path", `./node_modules/.bin/supabase db reset --linked`, hook.Deny},
		{"in a subshell after cd", `(cd frontend && pnpm exec supabase db push)`, hook.Ask},
		{"in a nested shell", `bash -c 'supabase db reset --linked'`, hook.Deny},
		{"behind a global flag with a value", `supabase --workdir db db reset --linked`, hook.Deny},
		{"behind env", `SUPABASE_ACCESS_TOKEN=x supabase db reset --linked`, hook.Deny},
		{"npx naming the package", `npx -p supabase supabase db reset --linked`, hook.Deny},
		{"pnpm in a directory named supabase", `pnpm -C supabase exec supabase db push`, hook.Ask},
		{"pnpm filtered to a package named supabase", `pnpm --filter supabase exec supabase db reset --linked`, hook.Deny},
		{"npx by path", `npx ./node_modules/.bin/supabase db reset --linked`, hook.Deny},
		{"local turned off", `supabase db push --local=false`, hook.Ask},

		// Not this rule's business.
		{"an unreadable subcommand", `supabase "$CMD" --linked`, hook.Allow},
		{"a workdir named like a command", `supabase --workdir db status`, hook.Allow},
		{"the words in a search", `rg -n "supabase db reset --linked" docs`, hook.Allow},
		{"another package through a runner", `pnpm exec prisma db push`, hook.Allow},
		{"a runner without supabase", `pnpm db reset --linked`, hook.Allow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := check(tc.cmd); got.Decision != tc.want {
				t.Errorf("%s\n  = %s (%s), want %s", tc.cmd, got.Decision, got.Reason, tc.want)
			}
		})
	}
}

// TestReasonHidesTheDatabasePassword pins that a --db-url reaches the reason
// as its host alone.
func TestReasonHidesTheDatabasePassword(t *testing.T) {
	got := check(`supabase db push --db-url postgresql://postgres:hunter2@db.abc.supabase.co:5432/postgres`)
	if got.Decision != hook.Ask {
		t.Fatalf("decision = %s, want ask", got.Decision)
	}
	if strings.Contains(got.Reason, "hunter2") || !strings.Contains(got.Reason, "db.abc.supabase.co") {
		t.Errorf("reason = %q, want the host and not the password", got.Reason)
	}
}
