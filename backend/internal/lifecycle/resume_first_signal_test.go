package lifecycle

// LADO fork (#48): a terminal session resumed in its own conversation waits
// at an empty prompt, so no activity-bearing hook arrives until the next
// turn. Its SessionStart hook, confirming the conversation the launch was
// bound to resume, is its first signal; a session whose hooks never arrive
// still reads «no signal» after the grace period.

import (
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/pkg/contract"
)

// noSignalGrace is the display's grace period (service/session/status.go).
const noSignalGrace = 90 * time.Second

// resumedTerminal seeds a terminal session as a native resume leaves it:
// MarkSpawned set it idle and cleared its first signal, and the resume bound
// the stored conversation to the new launch.
func resumedTerminal(st *fakeStore, spawnedAt time.Time) domain.SessionRecord {
	rec := domain.SessionRecord{
		ID: "orch-1", ProjectID: "fork", Kind: domain.KindOrchestrator,
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: spawnedAt},
		Metadata: domain.SessionMetadata{
			RuntimeLaunchID:        "launch-2",
			AgentSessionID:         "native-1",
			AgentSessionIDLaunchID: "launch-2",
		},
	}
	st.sessions[rec.ID] = rec
	return rec
}

// displayedStatus derives the status the app shows, as service/session does
// for a terminal session whose adapter reports hooks.
func displayedStatus(rec domain.SessionRecord, now time.Time) contract.SessionStatus {
	return contract.DeriveStatus(contract.SessionFacts{
		Activity:       contract.ActivityState(rec.Activity.State),
		LastActivityAt: rec.Activity.LastActivityAt,
		HasSignal:      !rec.FirstSignalAt.IsZero(),
		SignalExpected: true,
		IsTerminated:   rec.IsTerminated,
	}, nil, now, noSignalGrace)
}

func TestResumedTerminalSessionStartIsItsFirstSignal(t *testing.T) {
	m, st, _ := newManager()
	spawnedAt := time.Now().Add(-10 * time.Minute)
	rec := resumedTerminal(st, spawnedAt)
	hookAt := spawnedAt.Add(time.Second)

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Event: "session-start", LaunchID: "launch-2", AgentSessionID: "native-1", Timestamp: hookAt,
	}); err != nil {
		t.Fatal(err)
	}
	got := st.sessions[rec.ID]
	if !got.FirstSignalAt.Equal(hookAt) {
		t.Fatalf("FirstSignalAt = %v, want the SessionStart hook's time %v", got.FirstSignalAt, hookAt)
	}
	if got.Activity != rec.Activity {
		t.Fatalf("activity = %+v, want it left as the resume set it (%+v)", got.Activity, rec.Activity)
	}
	if status := displayedStatus(got, time.Now()); status == contract.StatusNoSignal {
		t.Fatalf("status = %q seven minutes after a healthy resume, want it not «no signal»", status)
	}
}

func TestResumedTerminalWithoutItsHookStillReadsNoSignal(t *testing.T) {
	for name, signal := range map[string]*ports.ActivitySignal{
		"no hook at all": nil,
		// A hook from the launch the resume replaced proves nothing about this one.
		"hook of an earlier launch": {Event: "session-start", LaunchID: "launch-1", AgentSessionID: "native-1"},
		// Another conversation than the one the launch was bound to resume.
		"another conversation": {Event: "session-start", LaunchID: "launch-2", AgentSessionID: "native-2"},
		// Only SessionStart confirms the resume; another hook without a state
		// keeps the upstream rule.
		"another hook without state": {Event: "notification", LaunchID: "launch-2", AgentSessionID: "native-1"},
	} {
		t.Run(name, func(t *testing.T) {
			m, st, _ := newManager()
			spawnedAt := time.Now().Add(-10 * time.Minute)
			rec := resumedTerminal(st, spawnedAt)
			if signal != nil {
				signal.Timestamp = spawnedAt.Add(time.Second)
				if err := m.ApplyActivitySignal(ctx, rec.ID, *signal); err != nil {
					t.Fatal(err)
				}
			}
			got := st.sessions[rec.ID]
			if !got.FirstSignalAt.IsZero() {
				t.Fatalf("FirstSignalAt = %v, want none", got.FirstSignalAt)
			}
			if status := displayedStatus(got, spawnedAt.Add(noSignalGrace-time.Second)); status == contract.StatusNoSignal {
				t.Fatalf("status = %q inside the grace period, want not yet «no signal»", status)
			}
			if status := displayedStatus(got, spawnedAt.Add(noSignalGrace+time.Second)); status != contract.StatusNoSignal {
				t.Fatalf("status = %q after the grace period, want «no signal»", status)
			}
		})
	}
}

// A fresh launch's SessionStart names a conversation nothing bound to it; the
// upstream rule stands (TestActivity_MetadataOnlyConfirmsIdentityWithoutCreatingActivityReceipt).
func TestFreshTerminalSessionStartIsNotItsFirstSignal(t *testing.T) {
	m, st, _ := newManager()
	spawnedAt := time.Now().Add(-10 * time.Minute)
	rec := resumedTerminal(st, spawnedAt)
	rec.Metadata.AgentSessionID = ""
	rec.Metadata.AgentSessionIDLaunchID = ""
	st.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Event: "session-start", LaunchID: "launch-2", AgentSessionID: "native-1", Timestamp: spawnedAt.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[rec.ID]; !got.FirstSignalAt.IsZero() {
		t.Fatalf("FirstSignalAt = %v after a fresh launch's SessionStart, want none", got.FirstSignalAt)
	}
}
