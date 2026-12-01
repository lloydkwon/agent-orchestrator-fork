package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoAwaitingRelayFixture is a terminal orchestrator's relay waiting for
// the developer's confirmation until at plus 30 minutes.
func ladoAwaitingRelayFixture(id domain.LadoRelayID, task domain.LadoTaskID, worker domain.SessionID, at time.Time) domain.LadoRelay {
	r := ladoRelayFixture(id, task, worker, at)
	r.EvidenceMessageID, r.EvidenceAt = "", time.Time{}
	r.ConfirmBy = at.Add(domain.LadoRelayConfirmTTL)
	return r
}

func ladoRelayProof(nonce string, id domain.LadoRelayID, at time.Time) domain.LadoPresenceProof {
	return domain.LadoPresenceProof{Nonce: nonce, Action: domain.LadoPresenceRelayConfirm, SubjectID: string(id), ExpiresAt: at.Add(time.Minute), UsedAt: at}
}

func ladoRelayEvent(action string, id domain.LadoRelayID, actor string, at time.Time) domain.LadoAuditEvent {
	return domain.LadoAuditEvent{At: at, Actor: actor, Action: action, SubjectKind: "lado_relay", SubjectID: string(id), Payload: json.RawMessage(`{}`)}
}

// A relay waiting for the developer's confirmation (issue #41) is recorded
// with no developer message, listed until it closes, confirmed once with a
// proof that cannot be used again, and otherwise rejected or expired, each
// with its audit event in the same transaction.
func TestLadoRelayConfirmationInTheStore(t *testing.T) {
	s, raw := openLadoAuditStore(t)
	seedProject(t, s, "mer")
	mustLadoMode(t, s, "mer", true)
	ctx := context.Background()
	exec := mustLadoExecution(t, s, "1", ladoVerifyAt, false)
	at := ladoVerifyAt.Add(time.Hour)

	waiting := ladoAwaitingRelayFixture("lado-relay-1", exec.TaskID, exec.SessionID, at)
	if err := s.InsertLadoRelay(ctx, waiting); err != nil {
		t.Fatalf("InsertLadoRelay: %v", err)
	}
	got, ok, err := s.LadoRelay(ctx, waiting.ID)
	if err != nil || !ok {
		t.Fatalf("LadoRelay = (%v, %v)", ok, err)
	}
	if got.State != domain.LadoRelayAwaitingConfirmation || !got.ConfirmBy.Equal(waiting.ConfirmBy) ||
		got.EvidenceMessageID != "" || !got.EvidenceAt.IsZero() || !got.NeedsConfirmation() || got.AppConfirmed() {
		t.Fatalf("waiting relay = %+v", got)
	}
	// A waiting relay names no developer message, and a Chat one needs it.
	withMessage := ladoAwaitingRelayFixture("lado-relay-x", exec.TaskID, exec.SessionID, at)
	withMessage.EvidenceMessageID = "msg-1"
	if err := s.InsertLadoRelay(ctx, withMessage); err == nil {
		t.Fatal("a waiting relay with a developer message was recorded")
	}
	for _, id := range []domain.LadoRelayID{"lado-relay-2", "lado-relay-3", "lado-relay-4"} {
		if err := s.InsertLadoRelay(ctx, ladoAwaitingRelayFixture(id, exec.TaskID, exec.SessionID, at.Add(time.Minute))); err != nil {
			t.Fatalf("InsertLadoRelay %s: %v", id, err)
		}
	}
	if err := s.InsertLadoRelay(ctx, ladoRelayFixture("lado-relay-chat", exec.TaskID, exec.SessionID, at)); err != nil {
		t.Fatalf("InsertLadoRelay chat: %v", err)
	}
	ids := func() []domain.LadoRelayID {
		t.Helper()
		relays, err := s.LadoRelaysAwaiting(ctx)
		if err != nil {
			t.Fatalf("LadoRelaysAwaiting: %v", err)
		}
		var out []domain.LadoRelayID
		for _, r := range relays {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(); len(got) != 4 || got[0] != "lado-relay-1" {
		t.Fatalf("awaiting = %v, want the four waiting relays, the first deadline first", got)
	}

	// The confirmation stores the proof, the actor and its event.
	confirmedAt := at.Add(5 * time.Minute)
	if ok, err := s.ConfirmLadoRelay(ctx, waiting.ID, ladoRelayProof("relay-nonce-1", waiting.ID, confirmedAt),
		ladoRelayEvent(domain.LadoRelayAuditConfirmed, waiting.ID, "human:passkey:3f9a", confirmedAt)); !ok || err != nil {
		t.Fatalf("ConfirmLadoRelay = (%v, %v)", ok, err)
	}
	got, _, _ = s.LadoRelay(ctx, waiting.ID)
	if got.State != domain.LadoRelaySending || !got.ConfirmedAt.Equal(confirmedAt) || got.ConfirmedBy != "human:passkey:3f9a" ||
		got.ConfirmProofNonce != "relay-nonce-1" || !got.AppConfirmed() {
		t.Fatalf("confirmed relay = %+v", got)
	}
	if used, err := s.LadoPresenceProofUsed(ctx, "relay-nonce-1"); !used || err != nil {
		t.Fatalf("the proof is not recorded as used: %v, %v", used, err)
	}
	if actors := ladoPhoneAudits(t, raw, domain.LadoRelayAuditConfirmed); len(actors) != 1 || actors[0] != "human:passkey:3f9a" {
		t.Fatalf("confirmation events = %v", actors)
	}
	if ok, err := s.MarkLadoRelayDelivered(ctx, waiting.ID, confirmedAt); !ok || err != nil {
		t.Fatalf("MarkLadoRelayDelivered = (%v, %v)", ok, err)
	}

	// Nothing is written for a relay no longer waiting, an unknown one, a
	// used proof or a relay past its deadline.
	proofs, audits := countLadoRows(t, raw, "lado_presence_proofs"), countLadoRows(t, raw, "lado_audit_events")
	if ok, err := s.ConfirmLadoRelay(ctx, waiting.ID, ladoRelayProof("relay-nonce-2", waiting.ID, confirmedAt),
		ladoRelayEvent(domain.LadoRelayAuditConfirmed, waiting.ID, "human", confirmedAt)); ok || err != nil {
		t.Fatalf("confirming a delivered relay = (%v, %v), want nothing written", ok, err)
	}
	if ok, err := s.ConfirmLadoRelay(ctx, "lado-relay-missing", ladoRelayProof("relay-nonce-3", "lado-relay-missing", confirmedAt),
		ladoRelayEvent(domain.LadoRelayAuditConfirmed, "lado-relay-missing", "human", confirmedAt)); ok || err != nil {
		t.Fatalf("confirming an unknown relay = (%v, %v)", ok, err)
	}
	if _, err := s.ConfirmLadoRelay(ctx, "lado-relay-2", ladoRelayProof("relay-nonce-1", "lado-relay-2", confirmedAt),
		ladoRelayEvent(domain.LadoRelayAuditConfirmed, "lado-relay-2", "human", confirmedAt)); !errors.Is(err, domain.ErrLadoPresenceReplayed) {
		t.Fatalf("a used proof = %v, want ErrLadoPresenceReplayed", err)
	}
	late := at.Add(time.Minute + domain.LadoRelayConfirmTTL)
	if ok, err := s.ConfirmLadoRelay(ctx, "lado-relay-2", ladoRelayProof("relay-nonce-4", "lado-relay-2", late),
		ladoRelayEvent(domain.LadoRelayAuditConfirmed, "lado-relay-2", "human", late)); ok || err != nil {
		t.Fatalf("confirming at the deadline = (%v, %v), want nothing written", ok, err)
	}
	if p, a := countLadoRows(t, raw, "lado_presence_proofs"), countLadoRows(t, raw, "lado_audit_events"); p != proofs || a != audits {
		t.Fatalf("refused confirmations left %d proofs and %d events, want %d and %d", p, a, proofs, audits)
	}

	// Rejection and expiry close a waiting relay once, with who closed it.
	closedAt := at.Add(10 * time.Minute)
	if ok, err := s.CloseLadoRelay(ctx, "lado-relay-2", domain.LadoRelayRejected,
		ladoRelayEvent(domain.LadoRelayAuditRejected, "lado-relay-2", "api", closedAt)); !ok || err != nil {
		t.Fatalf("CloseLadoRelay rejected = (%v, %v)", ok, err)
	}
	if ok, err := s.CloseLadoRelay(ctx, "lado-relay-3", domain.LadoRelayExpired,
		ladoRelayEvent(domain.LadoRelayAuditExpired, "lado-relay-3", "lado", closedAt)); !ok || err != nil {
		t.Fatalf("CloseLadoRelay expired = (%v, %v)", ok, err)
	}
	for id, want := range map[domain.LadoRelayID]domain.LadoRelayState{"lado-relay-2": domain.LadoRelayRejected, "lado-relay-3": domain.LadoRelayExpired} {
		r, _, _ := s.LadoRelay(ctx, id)
		if r.State != want || !r.ClosedAt.Equal(closedAt) || r.ClosedBy == "" || r.AppConfirmed() {
			t.Fatalf("closed relay %s = %+v", id, r)
		}
	}
	if ok, err := s.CloseLadoRelay(ctx, "lado-relay-2", domain.LadoRelayExpired,
		ladoRelayEvent(domain.LadoRelayAuditExpired, "lado-relay-2", "lado", closedAt)); ok || err != nil {
		t.Fatalf("closing a rejected relay again = (%v, %v)", ok, err)
	}
	if ok, err := s.CloseLadoRelay(ctx, "lado-relay-chat", domain.LadoRelayRejected,
		ladoRelayEvent(domain.LadoRelayAuditRejected, "lado-relay-chat", "api", closedAt)); ok || err != nil {
		t.Fatalf("closing a Chat orchestrator's relay = (%v, %v)", ok, err)
	}
	if _, err := s.CloseLadoRelay(ctx, "lado-relay-4", domain.LadoRelayDelivered,
		ladoRelayEvent(domain.LadoRelayAuditRejected, "lado-relay-4", "api", closedAt)); err == nil {
		t.Fatal("a relay was closed as delivered")
	}
	if actors := ladoPhoneAudits(t, raw, domain.LadoRelayAuditRejected); len(actors) != 1 || actors[0] != "api" {
		t.Fatalf("rejection events = %v", actors)
	}
	if actors := ladoPhoneAudits(t, raw, domain.LadoRelayAuditExpired); len(actors) != 1 || actors[0] != "lado" {
		t.Fatalf("expiry events = %v", actors)
	}
	if got := ids(); len(got) != 1 || got[0] != "lado-relay-4" {
		t.Fatalf("awaiting after the closes = %v, want lado-relay-4", got)
	}
}
