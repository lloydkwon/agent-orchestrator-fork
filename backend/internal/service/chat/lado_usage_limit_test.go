package chat_test

// LADO fork (v0.15.10 sync): LADO's watch resumes its executions after a usage limit, so
// AO's own auto-resume refuses them; ordinary sessions and plan workers resume
// as upstream resumes them, and a failed read of the gate keeps the consent.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// ladoUsageLimitSessions answers the gate's session read with one client
// request id for every session, or with err.
type ladoUsageLimitSessions struct {
	clientRequestID string
	err             error
}

func (s ladoUsageLimitSessions) GetSession(_ context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	if s.err != nil {
		return domain.SessionRecord{}, false, s.err
	}
	return domain.SessionRecord{ID: id, ClientRequestID: s.clientRequestID}, true, nil
}

type ladoUsageLimitPolicies map[string]domain.LadoEntryPolicy

func (p ladoUsageLimitPolicies) LadoEntryPolicyByClientRequest(_ context.Context, id string) (domain.LadoEntryPolicy, bool, error) {
	policy, ok := p[id]
	return policy, ok, nil
}

// ladoUsageLimitGate lets every send and setting through, and answers whether
// LADO resumes a session with LADO's real gate.
type ladoUsageLimitGate struct {
	ladoRecordingGate
	real *ladogate.Gate
}

func (g *ladoUsageLimitGate) ResumesUsageLimit(ctx context.Context, id domain.SessionID) (bool, error) {
	return g.real.ResumesUsageLimit(ctx, id)
}

var ladoUsageLimitExecution = domain.LadoClientRequestID("entry-1", 1)

func newLadoUsageLimitGate(sessions ladoUsageLimitSessions) *ladoUsageLimitGate {
	policies := ladoUsageLimitPolicies{ladoUsageLimitExecution: {Ceiling: domain.PermissionModeAuto}}
	return &ladoUsageLimitGate{real: ladogate.New(nil, sessions, nil, policies, nil)}
}

// A person cannot arm AO's auto-resume on a LADO execution; turning it off
// still works.
func TestLadoExecutionRefusesUsageLimitAutoResume(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	source := failUsageLimitedTurn(t, h, timedUsageLimit)
	h.svc.SetWorkGate(newLadoUsageLimitGate(ladoUsageLimitSessions{clientRequestID: ladoUsageLimitExecution}))

	if err := h.svc.SetTurnAutoResume(ctx, testSession, source.ID, true); !errors.Is(err, chatsvc.ErrUsageLimitAutoResumeInvalid) {
		t.Fatalf("arm on a LADO execution = %v, want ErrUsageLimitAutoResumeInvalid", err)
	}
	if err := h.svc.SetTurnAutoResume(ctx, testSession, source.ID, false); err != nil {
		t.Fatalf("turning auto-resume off on a LADO execution: %v", err)
	}
	after, err := h.st.TurnByID(ctx, source.ID)
	if err != nil || after.UsageLimit == nil || after.UsageLimit.AutoResume {
		t.Fatalf("source limit = %+v, %v; want no consent", after.UsageLimit, err)
	}
}

// Consent armed on a LADO execution before the v0.15.10 sync stops at the next scan: no
// retry turn, and the consent is turned off with the reason.
func TestLadoExecutionArmedBeforeTheGateIsNotResumedTwice(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	source := failUsageLimitedTurn(t, h, timedUsageLimit)
	if err := h.svc.SetTurnAutoResume(ctx, testSession, source.ID, true); err != nil {
		t.Fatal(err)
	}
	h.svc.SetWorkGate(newLadoUsageLimitGate(ladoUsageLimitSessions{clientRequestID: ladoUsageLimitExecution}))

	h.advance(time.Minute)
	if err := h.svc.ResumeUsageLimitedTurns(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := len(h.conv.sentMessages()); sent != 1 {
		t.Fatalf("provider received %d messages, want only the original prompt", sent)
	}
	after, err := h.st.TurnByID(ctx, source.ID)
	if err != nil || after.UsageLimit == nil || after.UsageLimit.AutoResume ||
		!strings.Contains(after.UsageLimit.ResumeError, "Auto-resume stopped") || !strings.Contains(after.UsageLimit.ResumeError, "LADO") {
		t.Fatalf("source limit = %+v, %v; want consent off with LADO's reason", after.UsageLimit, err)
	}
}

// Sessions LADO does not resume keep upstream's auto-resume: an ordinary
// session, and a plan worker, which LADO's watch does not look after.
func TestUsageLimitAutoResumeKeepsUpstreamOutsideLadoExecutions(t *testing.T) {
	cases := map[string]string{
		"ordinary session": "",
		"plan worker":      domain.LadoPlanWorkerClientRequestID("plan-1", domain.LadoPlanRoleDesigner, 1),
	}
	for name, clientRequestID := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			source := failUsageLimitedTurn(t, h, timedUsageLimit)
			h.svc.SetWorkGate(newLadoUsageLimitGate(ladoUsageLimitSessions{clientRequestID: clientRequestID}))
			if err := h.svc.SetTurnAutoResume(ctx, testSession, source.ID, true); err != nil {
				t.Fatalf("arm: %v", err)
			}
			h.advance(time.Minute)
			if err := h.svc.ResumeUsageLimitedTurns(ctx); err != nil {
				t.Fatal(err)
			}
			if sent := len(h.conv.sentMessages()); sent != 2 {
				t.Fatalf("provider received %d messages, want one retry", sent)
			}
		})
	}
}

// A failed read of the gate is not a refusal: arming answers the read error,
// and a scan keeps an ordinary session's consent for the next one.
func TestLadoGateReadErrorKeepsUsageLimitConsent(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	source := failUsageLimitedTurn(t, h, timedUsageLimit)
	if err := h.svc.SetTurnAutoResume(ctx, testSession, source.ID, true); err != nil {
		t.Fatal(err)
	}
	readErr := errors.New("database is locked")
	h.svc.SetWorkGate(newLadoUsageLimitGate(ladoUsageLimitSessions{err: readErr}))

	if err := h.svc.SetTurnAutoResume(ctx, testSession, source.ID, true); !errors.Is(err, readErr) || errors.Is(err, chatsvc.ErrUsageLimitAutoResumeInvalid) {
		t.Fatalf("arm with a failed gate read = %v, want the read error, not a refusal", err)
	}
	h.advance(time.Minute)
	if err := h.svc.ResumeUsageLimitedTurns(ctx); !errors.Is(err, readErr) {
		t.Fatalf("scan with a failed gate read = %v, want the read error", err)
	}
	if sent := len(h.conv.sentMessages()); sent != 1 {
		t.Fatalf("provider received %d messages, want no retry while the gate cannot answer", sent)
	}
	after, err := h.st.TurnByID(ctx, source.ID)
	if err != nil || after.UsageLimit == nil || !after.UsageLimit.AutoResume || after.UsageLimit.ResumeError != "" {
		t.Fatalf("source limit = %+v, %v; want the consent kept without an error", after.UsageLimit, err)
	}
}
