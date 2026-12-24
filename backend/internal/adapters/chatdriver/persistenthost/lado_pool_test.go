package persistenthost

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// LADO (LADO fork, #108) changes a session through its launch env: its config
// home, the read-only and trimmed-tools marks, its display and its compact
// window. Upstream's shared Claude host runs every chat of one pool in one
// process, so chats that differ in any of them must not share one.
func TestLadoSessionsShareAClaudeHostOnlyWithTheSameLaunch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir, work, home := t.TempDir(), t.TempDir(), t.TempDir()
	base := map[string]string{"CLAUDE_CONFIG_DIR": home, "DISPLAY": ":91", "XAUTHORITY": "/x/a", "CLAUDE_CODE_AUTO_COMPACT_WINDOW": "400000"}
	open := func(id, key, value string) int {
		t.Helper()
		env := append(os.Environ(), "AO_TEST_CLAUDE_POOL=1", "AO_SESSION_ID="+id, "AO_BROWSER_CAPABILITY=test-"+id)
		for name, preset := range base {
			if name != key {
				env = append(env, name+"="+preset)
			}
		}
		if key != "" {
			env = append(env, key+"="+value)
		}
		slices.Sort(env)
		tr, err := ConnectOrStart(ctx, Config{
			DataDir: dir, Workdir: work, SessionID: id, Protocol: ProtocolACP, OwnershipFingerprint: "workspace-" + id,
			Prepare: func(context.Context) (PreparedProvider, error) {
				return PreparedProvider{ShareClaude: true, Argv: []string{os.Args[0], "-test.run=TestClaudePoolHelper"}, Env: env}, nil
			},
		})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		t.Cleanup(func() { _ = tr.Stdin.Close(); _ = Shutdown(context.Background(), dir, id) })
		return awaitDescriptor(t, dir, id).PID
	}

	hosts := map[int]string{open("base", "", ""): "base"}
	if pid := open("same", "", ""); hosts[pid] != "base" {
		t.Fatal("chats with the same launch used separate hosts, so this test proves nothing")
	}
	for _, change := range []struct{ name, key, value string }{
		{"config home", "CLAUDE_CONFIG_DIR", t.TempDir()},
		{"display", "DISPLAY", ":92"},
		{"display authority", "XAUTHORITY", "/x/b"},
		{"compact window", "CLAUDE_CODE_AUTO_COMPACT_WINDOW", "600000"},
		{"read-only mark", domain.LadoPlanWorkerEnv, "1"},
		{"trimmed tools mark", domain.LadoWorkerToolTrimEnv, "1"},
		{"allowed servers file", domain.LadoWorkerMCPConfigEnv, "/prompts/w-1/lado-mcp.json"},
		{"claude.ai connectors", domain.ClaudeAIConnectorsEnv, "false"},
		{"Claude in Chrome", domain.LadoClaudeChromeEnv, "0"},
	} {
		pid := open("changed-"+change.key, change.key, change.value)
		if other, shared := hosts[pid]; shared {
			t.Errorf("a chat with another %s shares the host of %s", change.name, other)
		}
		hosts[pid] = change.name
	}
}
