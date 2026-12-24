package hostupdate

import (
	"context"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func TestLadoServiceHostNeverUpdatesFromUpstream(t *testing.T) {
	if installerURL != "" {
		t.Fatalf("installerURL = %q, want blank in the fork", installerURL)
	}
	if serviceUpdatesFromFork() {
		t.Fatal("a service host may update itself, want never")
	}
	u := New("0.16.2", t.TempDir(), nil)
	if status := u.Status(context.Background()); status.Supported || status.Method != "" {
		t.Fatalf("status = %+v, want an unsupported update", status)
	}
	if err := u.Start(context.Background(), ""); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("start = %v, want ErrUnsupported", err)
	}
}
