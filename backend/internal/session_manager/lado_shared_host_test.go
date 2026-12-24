package sessionmanager

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/processenv"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// Upstream's shared Claude host keys its pool by the environment left after
// processenv.SplitSession and gives the rest to each chat (LADO fork, #108).
// What LADO sets for a launch must stay in the first part: a process the host
// starts then runs with it.
func TestLadoLaunchEnvStaysInTheSharedHostKey(t *testing.T) {
	home := t.TempDir()
	w := newTerminalWorkerTools(t, planWorkerCase, home, &fakeWorkerTools{settings: domain.LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin"}}})
	env := map[string]string{"PATH": "/bin", EnvSessionID: string(w.id)}
	if err := w.m.applyLadoSetupHome(context.Background(), w.claude, w.id, env); err != nil {
		t.Fatalf("applyLadoSetupHome: %v", err)
	}
	entries := make([]string, 0, len(env))
	for _, key := range slices.Sorted(maps.Keys(env)) {
		entries = append(entries, key+"="+env[key])
	}
	shared, session := processenv.SplitSession(entries)
	if !maps.Equal(session, map[string]string{EnvSessionID: string(w.id)}) {
		t.Errorf("%v left the pool key, want only the session id", session)
	}
	for _, want := range []string{
		"CLAUDE_CONFIG_DIR=" + home,
		domain.LadoPlanWorkerEnv + "=1",
		domain.LadoWorkerToolTrimEnv + "=1",
		domain.LadoWorkerMCPConfigEnv + "=" + filepath.Join(w.dataDir, "prompts", string(w.id), domain.LadoWorkerMCPFileName),
		domain.ClaudeAIConnectorsEnv + "=false",
		domain.LadoClaudeChromeEnv + "=0",
	} {
		if !slices.Contains(shared, want) {
			t.Errorf("the pool key %v misses %s", shared, want)
		}
	}
}
