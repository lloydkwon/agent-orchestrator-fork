package ladogate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

func TestAuthorizeTransferKeepsLadoSessionsOnThisComputer(t *testing.T) {
	gate := newGate(ladoProject(), fakeSessions{records: map[domain.SessionID]domain.SessionRecord{
		"lado-worker":       {ID: "lado-worker", ProjectID: "lado", Kind: domain.KindWorker, ClientRequestID: "lado:entry-1/1"},
		"lado-orchestrator": {ID: "lado-orchestrator", ProjectID: "lado", Kind: domain.KindOrchestrator},
		"lado-direct":       {ID: "lado-direct", ProjectID: "lado", Kind: domain.KindWorker},
		// LADO mode was turned off after LADO started this worker.
		"off-worker":  {ID: "off-worker", ProjectID: "plain", Kind: domain.KindWorker, ClientRequestID: "lado:entry-2/1"},
		"plain-1":     {ID: "plain-1", ProjectID: "plain", Kind: domain.KindWorker},
		"standalone1": {ID: "standalone1", Kind: domain.KindWorker},
	}})
	for _, id := range []domain.SessionID{"lado-worker", "lado-orchestrator", "lado-direct", "off-worker"} {
		t.Run("refused "+string(id), func(t *testing.T) {
			requireRefusal(t, gate.AuthorizeTransfer(context.Background(), id), "LADO_SESSION_NOT_MOVABLE")
		})
	}
	for _, id := range []domain.SessionID{"plain-1", "standalone1", "missing"} {
		t.Run("allowed "+string(id), func(t *testing.T) {
			if err := gate.AuthorizeTransfer(context.Background(), id); err != nil {
				t.Fatalf("AuthorizeTransfer = %v, want nil", err)
			}
		})
	}
}

func TestAuthorizeTransferFailsClosed(t *testing.T) {
	readErr := errors.New("database is locked")
	session := fakeSessions{records: map[domain.SessionID]domain.SessionRecord{"lado-1": {ID: "lado-1", ProjectID: "lado"}}}
	for name, gate := range map[string]*ladogate.Gate{
		"session":  newGate(ladoProject(), fakeSessions{err: readErr}),
		"settings": newGate(fakeSettings{err: readErr}, session),
	} {
		if err := gate.AuthorizeTransfer(context.Background(), "lado-1"); !errors.Is(err, readErr) {
			t.Errorf("%s: AuthorizeTransfer = %v, want the read error", name, err)
		}
	}
}

func TestAuthorizeProjectTransferRefusesOnlyALadoProject(t *testing.T) {
	gate := newGate(ladoProject(), fakeSessions{})
	requireRefusal(t, gate.AuthorizeProjectTransfer(context.Background(), "lado"), "LADO_SESSION_NOT_MOVABLE")
	if err := gate.AuthorizeProjectTransfer(context.Background(), "plain"); err != nil {
		t.Fatalf("AuthorizeProjectTransfer outside LADO = %v, want nil", err)
	}
	readErr := errors.New("database is locked")
	if err := newGate(fakeSettings{err: readErr}, fakeSessions{}).AuthorizeProjectTransfer(context.Background(), "plain"); !errors.Is(err, readErr) {
		t.Fatalf("AuthorizeProjectTransfer = %v, want the read error", err)
	}
}
