package lifecycle

import (
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// MarkTerminated tells the LADO callback the session ended (issue #249), also
// when it was already terminated, and with no container reaper wired.
func TestMarkTerminatedNotifiesLadoSessionEnded(t *testing.T) {
	m, st, _ := newManager()
	st.sessions["mer-1"] = working("mer-1")
	heard := make(chan domain.SessionID, 4)
	m.SetLadoSessionEnded(func(id domain.SessionID) { heard <- id })
	if err := m.MarkTerminated(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkTerminated(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case id := <-heard:
			if id != "mer-1" {
				t.Fatalf("heard %q", id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the callback never heard the termination")
		}
	}
}

// A blocked callback, a panicking one or none at all never holds up
// MarkTerminated or makes it fail.
func TestMarkTerminatedDoesNotWaitForLadoSessionEnded(t *testing.T) {
	m, st, _ := newManager()
	st.sessions["mer-1"] = working("mer-1")
	st.sessions["mer-2"] = working("mer-2")
	st.sessions["mer-3"] = working("mer-3")
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	m.SetLadoSessionEnded(func(domain.SessionID) { <-block })
	done := make(chan error, 1)
	go func() { done <- m.MarkTerminated(ctx, "mer-1") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("MarkTerminated waited for a blocked callback")
	}
	m.SetLadoSessionEnded(func(domain.SessionID) { panic("boom") })
	if err := m.MarkTerminated(ctx, "mer-2"); err != nil {
		t.Fatal(err)
	}
	m.SetLadoSessionEnded(nil)
	if err := m.MarkTerminated(ctx, "mer-3"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.SessionID{"mer-1", "mer-2", "mer-3"} {
		if !st.sessions[id].IsTerminated {
			t.Fatalf("%s not terminated", id)
		}
	}
	// Give the panicking goroutine time to run and be recovered.
	time.Sleep(50 * time.Millisecond)
}
