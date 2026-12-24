package ladoproject_test

import (
	"context"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoproject"
)

// A project whose root AddRepo moved into the data folder cannot turn LADO on
// (#108): LADO finds a project's repositories under its folder.
func TestLadoModeIsRefusedOnceTheRootMoved(t *testing.T) {
	store := &fakeStore{}
	records := projects()
	records.records["moved"] = domain.ProjectRecord{ID: "moved", Kind: domain.ProjectKindWorkspace, Path: "/data/projects/moved", RootManaged: true}
	svc := ladoproject.New(ladoproject.Deps{Store: store, Projects: records})
	_, err := svc.UpdateSettings(context.Background(), "moved", ladoproject.UpdateInput{LadoMode: boolPtr(true)})
	requireAPIError(t, err, apierr.KindConflict, "LADO_PROJECT_ROOT_MOVED")
	if store.writes != 0 {
		t.Fatalf("writes = %d, want none", store.writes)
	}
}
