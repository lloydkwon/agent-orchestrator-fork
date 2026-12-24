package sessionmanager

import (
	"context"
	"errors"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// ladoModeOff reads every project as outside LADO mode.
type ladoModeOff struct{}

func (ladoModeOff) LadoProjectSettings(context.Context, domain.ProjectID) (domain.LadoProjectSettings, error) {
	return domain.LadoProjectSettings{}, nil
}

// A subagent names only its parent, and AO fills its project in after the
// gate (#108): LADO's real gate must still refuse it, before a row exists.
func TestSubagentOfALadoSessionIsRefusedBeforeARowExists(t *testing.T) {
	m, st, _ := newChatManager(t, &recordingLauncher{})
	deferred := deferredBackground(m)
	parent := subagentParent(t, st, ports.PermissionModeAuto)
	m.SetWorkGate(ladogate.New(ladoModeOn{}, st, nil, nil, nil))
	cfg := subagentConfig(parent.ID)
	if cfg.ProjectID != "" {
		t.Fatalf("the test's subagent names project %q, want none", cfg.ProjectID)
	}

	_, _, _, err := m.Spawn(ctx, cfg)
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_TASK_REQUIRED" {
		t.Fatalf("Spawn = %v, want LADO_TASK_REQUIRED", err)
	}
	if len(st.sessions) != 1 || len(*deferred) != 0 {
		t.Fatalf("after the refusal: %d sessions and %d background starts, want the parent only", len(st.sessions), len(*deferred))
	}
}

func TestSubagentOutsideLadoStartsAsUpstream(t *testing.T) {
	m, st, _ := newChatManager(t, &recordingLauncher{})
	deferredBackground(m)
	parent := subagentParent(t, st, ports.PermissionModeAuto)
	m.SetWorkGate(ladogate.New(ladoModeOff{}, st, nil, nil, nil))

	rec, _, _, err := m.Spawn(ctx, subagentConfig(parent.ID))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got := st.sessions[rec.ID]; got.Kind != domain.KindSubagent || got.ProjectID != parent.ProjectID {
		t.Fatalf("stored subagent = %+v, want kind subagent in %s", got, parent.ProjectID)
	}
}
