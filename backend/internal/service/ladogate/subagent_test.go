package ladogate_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// subagentOf is a subagent start as the API and the agent tool build it: it
// names its parent and leaves the project empty (#108).
func subagentOf(parent domain.SessionID) ports.SpawnConfig {
	return ports.SpawnConfig{Kind: domain.KindSubagent, ParentSessionID: parent, SenderSessionID: parent, Prompt: "review it", Async: true}
}

func TestAuthorizeSpawnRefusesSubagentsByTheirParentsProject(t *testing.T) {
	gate := newGate(ladoProject(), fakeSessions{records: map[domain.SessionID]domain.SessionRecord{
		"lado-worker":       {ID: "lado-worker", ProjectID: "lado", Kind: domain.KindWorker, ClientRequestID: "lado:entry-1/1"},
		"lado-orchestrator": {ID: "lado-orchestrator", ProjectID: "lado", Kind: domain.KindOrchestrator},
		"lado-direct":       {ID: "lado-direct", ProjectID: "lado", Kind: domain.KindWorker},
		// LADO mode was turned off after LADO started this worker.
		"off-worker":  {ID: "off-worker", ProjectID: "plain", Kind: domain.KindWorker, ClientRequestID: "lado:entry-2/1"},
		"plain-1":     {ID: "plain-1", ProjectID: "plain", Kind: domain.KindWorker},
		"standalone1": {ID: "standalone1", Kind: domain.KindWorker},
	}})
	for _, parent := range []domain.SessionID{"lado-worker", "lado-orchestrator", "lado-direct", "off-worker"} {
		t.Run("refused "+string(parent), func(t *testing.T) {
			requireRefusal(t, gate.AuthorizeSpawn(context.Background(), subagentOf(parent)), "LADO_TASK_REQUIRED")
		})
	}
	// A project named beside the parent does not decide.
	named := subagentOf("lado-direct")
	named.ProjectID = "plain"
	requireRefusal(t, gate.AuthorizeSpawn(context.Background(), named), "LADO_TASK_REQUIRED")

	// AO itself refuses a parent that does not exist.
	for _, parent := range []domain.SessionID{"plain-1", "standalone1", "missing"} {
		t.Run("allowed "+string(parent), func(t *testing.T) {
			if err := gate.AuthorizeSpawn(context.Background(), subagentOf(parent)); err != nil {
				t.Fatalf("AuthorizeSpawn = %v, want nil", err)
			}
		})
	}
}

func TestAuthorizeSpawnOfASubagentFailsClosed(t *testing.T) {
	readErr := errors.New("database is locked")
	parent := fakeSessions{records: map[domain.SessionID]domain.SessionRecord{"lado-1": {ID: "lado-1", ProjectID: "lado"}}}
	for name, gate := range map[string]*ladogate.Gate{
		"parent":   newGate(ladoProject(), fakeSessions{err: readErr}),
		"settings": newGate(fakeSettings{err: readErr}, parent),
	} {
		if err := gate.AuthorizeSpawn(context.Background(), subagentOf("lado-1")); !errors.Is(err, readErr) {
			t.Errorf("%s: AuthorizeSpawn = %v, want the read error", name, err)
		}
	}
}

// The orchestrator V2 starts a routine's worker with this id
// (daemon/routine_workers.go). V2 stays off in this fork, and a call that
// reaches the spawn path anyway is refused in a LADO project (#108).
func TestAuthorizeSpawnRefusesRoutineWorkersInALadoProject(t *testing.T) {
	cfg := ports.SpawnConfig{
		ProjectID: "lado", Kind: domain.KindWorker, ParentSessionID: "lado-orchestrator",
		Prompt: "Routine 'nightly'", RequestedOutput: domain.RequestedOutputRoutine, RequestedMode: domain.SessionModeChat,
		ClientRequestID:   "routine:r1@" + time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		ClientRequestHash: "h", Async: true,
	}
	gate := newGate(ladoProject(), fakeSessions{})
	requireRefusal(t, gate.AuthorizeSpawn(context.Background(), cfg), "LADO_TASK_REQUIRED")
	cfg.ProjectID = "plain"
	if err := gate.AuthorizeSpawn(context.Background(), cfg); err != nil {
		t.Fatalf("AuthorizeSpawn outside LADO = %v, want nil", err)
	}
}
