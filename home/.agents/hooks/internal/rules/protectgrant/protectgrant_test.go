package protectgrant

import (
	"testing"

	"agent-hooks/internal/hook"
)

func TestCheck(t *testing.T) {
	cases := []struct {
		name            string
		tool, path, cmd string
		want            hook.Decision
	}{
		{name: "write into the store", tool: "Write", path: "/home/u/.local/state/agent-guard-grants/abc.json", want: hook.Ask},
		{name: "edit in the store", tool: "Edit", path: "/home/u/.local/state/agent-guard-grants/abc.json", want: hook.Ask},
		{name: "shell write into the store", tool: "Bash", cmd: `echo '{}' > ~/.local/state/agent-guard-grants/abc.json`, want: hook.Ask},
		{name: "store named in a nested shell", tool: "Bash", cmd: `bash -c 'cp x ~/.local/state/agent-guard-grants/s.json'`, want: hook.Ask},
		{name: "store named in an interpreter", tool: "Bash", cmd: `python3 -c "open('/home/u/.local/state/agent-guard-grants/s.json','w')"`, want: hook.Ask},
		{name: "minting a grant", tool: "Bash", cmd: `~/.agents/hooks/agent-guard-bin grant < payload.json`, want: hook.Ask},
		{name: "minting behind env", tool: "Bash", cmd: `env X=1 agent-guard-bin grant`, want: hook.Ask},
		{name: "a mode word that cannot be read", tool: "Bash", cmd: `agent-guard-bin "$MODE"`, want: hook.Ask},

		{name: "the guard's other modes", tool: "Bash", cmd: `agent-guard-bin list`, want: hook.Allow},
		{name: "the guard run as the hook", tool: "Bash", cmd: `echo '{}' | ~/.agents/hooks/agent-guard-bin`, want: hook.Allow},
		{name: "an unrelated write", tool: "Write", path: "/home/u/dev/app/grants.json", want: hook.Allow},
		{name: "an unrelated command", tool: "Bash", cmd: `ls ~/.local/state`, want: hook.Allow},
		// Reading the store grants nothing.
		{name: "reading the store with a file tool", tool: "Read", path: "/home/u/.local/state/agent-guard-grants/abc.json", want: hook.Allow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := hook.NewRequest(tc.tool, tc.path, "", tc.cmd)
			req.Cwd, req.Home = "/repo", "/home/u"
			if got := Check(req); got.Decision != tc.want {
				t.Errorf("= %s (%s), want %s", got.Decision, got.Reason, tc.want)
			}
		})
	}
}
