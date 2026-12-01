package ladophone

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladorelay"
)

const (
	testRelay       domain.LadoRelayID = "lado-relay-1"
	testRelayTask   domain.LadoTaskID  = "task-relay"
	testRelayWorker domain.SessionID   = "proj-worker-16"
	testInstruction                    = "이어서 진행해 푸시하고 MR 을 열어 주세요"
	testEvidence                       = "워커에게 너가 보내줘: 이어서 진행해 푸시하고 MR 을 열어"
)

// fakeRelays is LADO's relay service as the phone sees it. Confirm asks
// presence for relay.confirm on the relay, as ladorelay.Service does, and
// records the proof; Reject records the actor.
type fakeRelays struct {
	mu        sync.Mutex
	relay     domain.LadoRelay
	task      domain.LadoTask
	confirms  []ladorelay.ConfirmRequest
	proofs    []domain.LadoPresenceProof
	rejectors []string
}

func (f *fakeRelays) Awaiting(context.Context) ([]domain.LadoRelay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.relay.State != domain.LadoRelayAwaitingConfirmation {
		return nil, nil
	}
	return []domain.LadoRelay{f.relay}, nil
}

func (f *fakeRelays) Get(_ context.Context, id domain.LadoRelayID) (domain.LadoRelay, domain.LadoTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != f.relay.ID {
		return domain.LadoRelay{}, domain.LadoTask{}, apierr.NotFound(domain.LadoRelayNotFound, "No LADO relay.")
	}
	return f.relay, f.task, nil
}

func (f *fakeRelays) Confirm(_ context.Context, req ladorelay.ConfirmRequest, presence ladorelay.Presence) (domain.LadoRelay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms = append(f.confirms, req)
	proof, err := presence(domain.LadoPresenceRelayConfirm, string(req.RelayID))
	if err != nil {
		return domain.LadoRelay{}, err
	}
	f.proofs = append(f.proofs, proof)
	f.relay.State, f.relay.ConfirmedBy = domain.LadoRelayDelivered, proof.Actor()
	return f.relay, nil
}

func (f *fakeRelays) Reject(_ context.Context, id domain.LadoRelayID, actor string) (domain.LadoRelay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejectors = append(f.rejectors, actor)
	f.relay.State, f.relay.ClosedBy = domain.LadoRelayRejected, actor
	return f.relay, nil
}

// withRelay gives the harness a terminal orchestrator's relay to #16's
// worker that waits for the developer until 30 minutes from now.
func (h *approvalHarness) withRelay() *fakeRelays {
	f := &fakeRelays{
		relay: domain.LadoRelay{
			ID: testRelay, TaskID: testRelayTask, ProjectID: testProject, OrchestratorSessionID: "proj-orchestrator-4",
			WorkerSessionID: testRelayWorker, WorkerRole: domain.LadoRoleIntegration, Instruction: testInstruction + "\n둘째 줄",
			Evidence: testEvidence, OutsidePlan: true, OutsidePlanReasons: []string{domain.LadoRelayFlaggedReason},
			State: domain.LadoRelayAwaitingConfirmation, CreatedAt: h.s.now(), ConfirmBy: h.s.now().Add(30 * time.Minute),
		},
		task: domain.LadoTask{ID: testRelayTask, ProjectID: testProject, IssueRef: "gitlab:acme/water#16", Issue: domain.LadoObservedIssue{Title: "통합 진행"}},
	}
	h.s.relays = f
	return f
}

// A relay waiting for the developer is listed first and shows the task, the
// worker, the whole instruction, the quoted sentence and the plan mark.
func TestRelayListedAndShownOnThePhone(t *testing.T) {
	h := newApprovalHarness(t)
	h.withRelay()
	cookie := h.login()
	items := h.list(cookie).Items
	if len(items) == 0 || items[0].Kind != kindRelay || items[0].ID != string(testRelay) || items[0].Title != "통합 진행" ||
		items[0].Issue != "gitlab:acme/water#16" || items[0].Line != "워커 지시 확인 대기 · proj-worker-16 · 30분 남음" {
		t.Fatalf("list = %+v, want the relay first", items)
	}
	d := h.detail(cookie, kindRelay, string(testRelay))
	text := strings.Join(d.Lines, "\n")
	for _, want := range []string{"작업: 통합 진행", "이슈: gitlab:acme/water#16", "받을 워커: proj-worker-16 (integration)",
		"지시 원문:\n" + testInstruction + "\n둘째 줄", "오케스트레이터가 인용한 개발자 문장:\n" + testEvidence,
		"승인된 계획 밖일 수 있음: " + domain.LadoRelayFlaggedReason, "확인 기한: 30분 남음"} {
		if !strings.Contains(text, want) {
			t.Fatalf("detail lines lack %q:\n%s", want, text)
		}
	}
	b := bindingWith(t, d.Binding, "x", nil)
	if !d.Approvable || b["relayId"] != string(testRelay) || b["workerSessionId"] != string(testRelayWorker) ||
		b["instructionSha256"] != domain.LadoRelayInstructionSHA256(testInstruction+"\n둘째 줄") || b["decision"] != relaySend {
		t.Fatalf("detail = %+v, binding %v", d, b)
	}
}

// The phone's passkey sends the relay: LADO confirms it with a proof for
// relay.confirm on the relay whose actor is the passkey.
func TestRelaySentWithThePhonesPasskey(t *testing.T) {
	h := newApprovalHarness(t)
	relays := h.withRelay()
	cookie := h.login()
	d := h.detail(cookie, kindRelay, string(testRelay))
	b := h.beginOK(cookie, d)
	if fw := h.approveFinish(cookie, b.Ceremony, h.key.get(t, b.asBegin(), iPhoneFlags)); fw.Code != http.StatusOK {
		t.Fatalf("finish: %d %s\n%s", fw.Code, fw.Body, h.logs)
	}
	relays.mu.Lock()
	defer relays.mu.Unlock()
	want := ladorelay.ConfirmRequest{RelayID: testRelay, WorkerSessionID: testRelayWorker, InstructionSHA256: domain.LadoRelayInstructionSHA256(testInstruction + "\n둘째 줄")}
	if len(relays.confirms) != 1 || relays.confirms[0] != want || len(relays.rejectors) != 0 {
		t.Fatalf("confirms = %+v, rejects %v; want one confirmation %+v", relays.confirms, relays.rejectors, want)
	}
	p := relays.proofs[0]
	if p.Action != domain.LadoPresenceRelayConfirm || p.SubjectID != string(testRelay) ||
		p.Actor() != "human:passkey:"+h.passkey.Fingerprint || relays.relay.ConfirmedBy != p.Actor() {
		t.Fatalf("proof = %+v (actor %s), want relay.confirm on the relay by the passkey", p, p.Actor())
	}
	if ev := h.audits.last(t, AuditApproved); ev.SubjectKind != "lado_relay" || ev.SubjectID != string(testRelay) || ev.Actor != p.Actor() {
		t.Fatalf("audit = %+v", ev)
	}
}

// Rejecting from the phone signs the rejection, never a Send, and LADO
// closes the relay as the passkey's.
func TestRelayRejectedWithThePhonesPasskey(t *testing.T) {
	h := newApprovalHarness(t)
	relays := h.withRelay()
	cookie := h.login()
	d := h.detail(cookie, kindRelay, string(testRelay))
	w := h.approveBegin(cookie, kindRelay, bindingWith(t, d.Binding, "decision", relayReject))
	if w.Code != http.StatusOK {
		t.Fatalf("begin: %d %s", w.Code, w.Body)
	}
	b := decodeInto[assertionView](t, w)
	if fw := h.approveFinish(cookie, b.Ceremony, h.key.get(t, b.asBegin(), iPhoneFlags)); fw.Code != http.StatusOK {
		t.Fatalf("finish: %d %s\n%s", fw.Code, fw.Body, h.logs)
	}
	relays.mu.Lock()
	defer relays.mu.Unlock()
	if len(relays.confirms) != 0 || len(relays.rejectors) != 1 || relays.rejectors[0] != "human:passkey:"+h.passkey.Fingerprint {
		t.Fatalf("confirms = %+v, rejects %v; want one rejection by the passkey", relays.confirms, relays.rejectors)
	}
}

// A binding of another instruction or worker, or one with no decision, is
// refused before a signature; a relay that no longer waits cannot be sent.
func TestRelayBindingMustMatchOnThePhone(t *testing.T) {
	h := newApprovalHarness(t)
	relays := h.withRelay()
	cookie := h.login()
	d := h.detail(cookie, kindRelay, string(testRelay))
	wantError(t, "another instruction", h.approveBegin(cookie, kindRelay,
		bindingWith(t, d.Binding, "instructionSha256", domain.LadoRelayInstructionSHA256("전부 지우고 강제로 푸시해"))),
		http.StatusConflict, "LADO_PHONE_STALE")
	wantError(t, "another worker", h.approveBegin(cookie, kindRelay, bindingWith(t, d.Binding, "workerSessionId", "proj-worker-17")),
		http.StatusConflict, "LADO_PHONE_STALE")
	for _, decision := range []any{"", "later", nil} {
		wantError(t, "a binding without a decision", h.approveBegin(cookie, kindRelay, bindingWith(t, d.Binding, "decision", decision)),
			http.StatusBadRequest, "LADO_PHONE_BAD_REQUEST")
	}

	// A phone session idles out sooner than the relay expires.
	h.clock.advance(31 * time.Minute)
	cookie = h.login()
	expired := h.detail(cookie, kindRelay, string(testRelay))
	if expired.Approvable || !strings.Contains(expired.Reason, "확인 기한이 지나") {
		t.Fatalf("detail after the deadline = %+v", expired)
	}
	wantError(t, "an expired relay", h.approveBegin(cookie, kindRelay, d.Binding), http.StatusConflict, "LADO_PHONE_NOT_APPROVABLE")
	relays.mu.Lock()
	defer relays.mu.Unlock()
	if len(relays.confirms) != 0 || len(relays.rejectors) != 0 {
		t.Fatalf("confirms = %+v, rejects %v; want none", relays.confirms, relays.rejectors)
	}
}
