package sessionmanager

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// A move the LADO gate refuses leaves the session as it was (#108): no pending
// move, no stopped agent and no folder.
func TestPrepareTransferAsksTheLadoGateFirst(t *testing.T) {
	m, store, _, rt := newMoveManager(t)
	refused := errors.New("LADO keeps it")
	gate := &recordingWorkGate{transferErr: refused}
	m.SetWorkGate(gate)
	if _, err := m.PrepareTransfer(ctx, "mer-1", "trlado001", toB, true); !errors.Is(err, refused) {
		t.Fatalf("PrepareTransfer = %v, want the gate's refusal", err)
	}
	if !slices.Equal(gate.transfers, []domain.SessionID{"mer-1"}) {
		t.Fatalf("gate asked about %v, want mer-1 once", gate.transfers)
	}
	if len(store.moves) != 0 || len(rt.destroyedIDs) != 0 || transferLeft(t, m, "trlado001") {
		t.Fatalf("a refused move left moves %v, stopped %v", store.moves, rt.destroyedIDs)
	}

	gate.transferErr = nil
	if _, err := m.PrepareTransfer(ctx, "mer-1", "trlado001", toB, true); err != nil {
		t.Fatalf("PrepareTransfer after the gate allowed it = %v", err)
	}
	if store.moves["mer-1"].TransferID != "trlado001" {
		t.Fatalf("moves = %v, want the pending move", store.moves)
	}
}

// A session moved here starts through Spawn, so LADO's real gate refuses it in
// a LADO project (#108). AuthorizeMoveHere gives a move from Orchestrator Cloud
// that answer before it places a branch (#114).
func TestReceiveTransferIntoALadoProjectIsRefused(t *testing.T) {
	origin := "https://github.com/o/r"
	receive := func(settings ladogate.Settings) (*moveStore, error) {
		m, store, ws, _ := newMoveManager(t)
		ws.head = strings.Repeat("a", 40)
		m.agents = singleAgent{agent: &recordingAgent{}}
		store.projects["web"] = domain.ProjectRecord{ID: "web", Path: "/repo/web", RepoOriginURL: origin}
		m.SetWorkGate(ladogate.New(settings, store, nil, nil, nil))
		_, err := m.ReceiveTransfer(ctx, "web", domain.SessionTransfer{
			TransferID: "trrecv001", RepoKey: domain.RepositoryKey(origin), Branch: "feat/x", HeadSHA: ws.head,
			Harness: domain.HarnessCodex, HandoffNote: "NOTE",
		}, "")
		var ahead, atSpawn *apierr.Error
		if errors.As(m.AuthorizeMoveHere(ctx, "web", "move-1"), &ahead) != errors.As(err, &atSpawn) || ahead != nil && ahead.Code != atSpawn.Code {
			t.Fatalf("ahead of a move here the gate answered %v, at its spawn %v", ahead, atSpawn)
		}
		return store, err
	}
	store, err := receive(ladoModeOn{})
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_TASK_REQUIRED" {
		t.Fatalf("ReceiveTransfer = %v, want LADO_TASK_REQUIRED", err)
	}
	for id, rec := range store.sessions {
		if rec.ProjectID == "web" {
			t.Fatalf("a refused receive left session %s", id)
		}
	}
	if _, err := receive(ladoModeOff{}); err != nil {
		t.Fatalf("ReceiveTransfer outside LADO = %v", err)
	}
}
