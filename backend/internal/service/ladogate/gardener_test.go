package ladogate_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// fakeGardens grants the gardener attempts it holds, by project/run/attempt.
type fakeGardens struct {
	granted map[string]bool
	err     error
	asked   *[]string
}

func (f fakeGardens) GardenSpawnGranted(_ context.Context, projectID, runID string, attempt int) (bool, error) {
	key := projectID + "/" + runID + "/" + strconv.Itoa(attempt)
	if f.asked != nil {
		*f.asked = append(*f.asked, key)
	}
	if f.err != nil {
		return false, f.err
	}
	return f.granted[key], nil
}

func gardenerSpawn(project domain.ProjectID, run string, attempt int) ports.SpawnConfig {
	id := domain.LadoGardenerClientRequestID(project, run, attempt)
	return ports.SpawnConfig{ProjectID: project, Kind: domain.KindWorker, ClientRequestID: id, ClientRequestHash: domain.LadoGardenerHash(id)}
}

// A gardener's client request id is LADO's: it starts a worker only while
// LADO's gardener loop starts that very attempt of the project's active run,
// in LADO mode or not, and never otherwise.
func TestAuthorizeSpawnGrantsGardenersOnlyToLADO(t *testing.T) {
	ctx := context.Background()
	grants := fakeGardens{granted: map[string]bool{"lado/run-1/1": true, "plain/run-9/2": true}}
	gate := func(gardens ladogate.Gardens) *ladogate.Gate {
		g := ladogate.New(ladoProject(), fakeSessions{}, fakeGrants{}, fakePolicies{}, fakeExecutions{})
		if gardens != nil {
			g.SetGardens(gardens)
		}
		return g
	}
	var asked []string
	withAsk := grants
	withAsk.asked = &asked
	if err := gate(withAsk).AuthorizeSpawn(ctx, gardenerSpawn("lado", "run-1", 1)); err != nil {
		t.Fatalf("the gardener LADO starts = %v", err)
	}
	if len(asked) != 1 || asked[0] != "lado/run-1/1" {
		t.Fatalf("asked %v, want lado/run-1/1", asked)
	}
	if err := gate(grants).AuthorizeSpawn(ctx, gardenerSpawn("plain", "run-9", 2)); err != nil {
		t.Fatalf("a gardener outside LADO mode = %v", err)
	}

	wrongHash := gardenerSpawn("lado", "run-1", 1)
	wrongHash.ClientRequestHash = "x"
	planHash := gardenerSpawn("lado", "run-1", 1)
	planHash.ClientRequestHash = domain.LadoPlanWorkerHash(planHash.ClientRequestID)
	orchestrator := gardenerSpawn("lado", "run-1", 1)
	orchestrator.Kind = domain.KindOrchestrator
	otherProject := gardenerSpawn("lado", "run-1", 1)
	otherProject.ProjectID = "plain"
	noProject := gardenerSpawn("lado", "run-1", 1)
	noProject.ProjectID = ""
	malformed := ports.SpawnConfig{ProjectID: "lado", Kind: domain.KindWorker, ClientRequestID: "lado:garden/lado/run-1", ClientRequestHash: domain.LadoGardenerHash("lado:garden/lado/run-1")}
	refused := map[string]struct {
		gate *ladogate.Gate
		cfg  ports.SpawnConfig
	}{
		"no gardener reads": {gate(nil), gardenerSpawn("lado", "run-1", 1)},
		"no grant":          {gate(grants), gardenerSpawn("lado", "run-2", 1)},
		"another attempt":   {gate(grants), gardenerSpawn("lado", "run-1", 2)},
		"wrong hash":        {gate(grants), wrongHash},
		"plan worker hash":  {gate(grants), planHash},
		"orchestrator kind": {gate(grants), orchestrator},
		"another project":   {gate(grants), otherProject},
		"no project":        {gate(grants), noProject},
		"malformed id":      {gate(grants), malformed},
	}
	for name, tc := range refused {
		var apiErr *apierr.Error
		if err := tc.gate.AuthorizeSpawn(ctx, tc.cfg); !errors.As(err, &apiErr) || apiErr.Code != "LADO_GARDENER_REQUIRED" {
			t.Errorf("%s = %v, want LADO_GARDENER_REQUIRED", name, err)
		}
	}
	readErr := errors.New("disk")
	if err := gate(fakeGardens{err: readErr}).AuthorizeSpawn(ctx, gardenerSpawn("lado", "run-1", 1)); !errors.Is(err, readErr) {
		t.Fatalf("a failed read = %v, want it refused with the error", err)
	}
}

// A gardener runs read-only in auto at most, as a plan worker does: its turns
// and config cannot ask for bypass and it keeps its agent and interface.
func TestGardenersStayBelowBypassAndReadOnly(t *testing.T) {
	ctx := context.Background()
	sessions := fakeSessions{records: map[domain.SessionID]domain.SessionRecord{
		"garden-1": {ID: "garden-1", ProjectID: "lado", Kind: domain.KindWorker, ClientRequestID: domain.LadoGardenerClientRequestID("lado", "run-1", 1)},
		"fake-1":   {ID: "fake-1", ProjectID: "lado", Kind: domain.KindWorker, ClientRequestID: "lado:garden/lado/run-1"},
	}}
	g := ladogate.New(ladoProject(), sessions, fakeGrants{}, fakePolicies{}, fakeExecutions{})
	if !g.ReadOnlySession(ctx, "garden-1") {
		t.Fatal("a gardener is not read-only")
	}
	if g.ReadOnlySession(ctx, "fake-1") {
		t.Fatal("a malformed gardener id is read-only")
	}
	turn, err := g.ClampTurnSettings(ctx, "garden-1", ports.ChatTurnSettings{Approval: domain.PermissionModeBypassPermissions})
	if err != nil || turn.Approval != domain.PermissionModeAuto {
		t.Fatalf("a gardener's bypass turn = %+v, %v; want auto", turn, err)
	}
	var apiErr *apierr.Error
	if err := g.AuthorizeConfigMode(ctx, "garden-1", domain.PermissionModeBypassPermissions); !errors.As(err, &apiErr) || apiErr.Code != "LADO_APPROVAL_ABOVE_CEILING" {
		t.Fatalf("switching a gardener to bypass = %v", err)
	}
	if err := g.AuthorizeExecutionChange(ctx, "garden-1"); !errors.As(err, &apiErr) || apiErr.Code != "LADO_EXECUTION_FIXED" {
		t.Fatalf("switching a gardener's agent = %v", err)
	}
}
