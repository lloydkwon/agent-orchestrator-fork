package ladorelay

// The developer's confirmation of a terminal orchestrator's relay (issue
// #41): the relay waits, reaches the worker only with a presence proof that
// names it, and otherwise is rejected, expires or fails without a message.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopresence"
)

// errAgentGone is the messenger's failure when the worker cannot take a
// message.
var errAgentGone = errors.New("the worker is waiting for a decision")

// terminalSaid is what the developer typed in a terminal orchestrator; LADO
// never sees it in a conversation.
const terminalSaid = "워커에게 너가 보내줘: 이어서 진행해 푸시하고 MR 을 열어"

// terminalFixture is newFixture with the orchestrator in terminal mode and
// no conversation at all.
func terminalFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	rec := f.store.sessions[testOrchestrator]
	rec.Mode = domain.SessionModeTUI
	rec.Metadata.LatestUserPrompt = "LADO 알림: #49 PR 열림"
	f.store.sessions[testOrchestrator] = rec
	delete(f.convs, testProject)
	return f
}

// terminalRequest is the terminal orchestrator's relay request.
func terminalRequest() Request {
	return Request{SessionID: testOrchestrator, Task: "#49", Message: "이어서 진행해 푸시하고 MR 을 열어 주세요", Evidence: terminalSaid}
}

// awaiting records the terminal orchestrator's relay and returns it.
func (f *fixture) awaiting(t *testing.T) domain.LadoRelay {
	t.Helper()
	r, err := f.svc.Relay(context.Background(), terminalRequest())
	if err != nil {
		t.Fatalf("Relay: %v", err)
	}
	if r.State != domain.LadoRelayAwaitingConfirmation {
		t.Fatalf("relay state = %s, want awaiting_confirmation", r.State)
	}
	return r
}

// stored reads relay id back from the store.
func (f *fixture) stored(t *testing.T, id domain.LadoRelayID) domain.LadoRelay {
	t.Helper()
	r, ok, _ := f.store.LadoRelay(context.Background(), id)
	if !ok {
		t.Fatalf("relay %s was not recorded", id)
	}
	return r
}

// noticeTexts are the lines queued for the orchestrator.
func (f *fixture) noticeTexts() []string {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	var texts []string
	for _, n := range f.store.notices {
		texts = append(texts, n.Text)
	}
	return texts
}

// presenceFor is a presence check that gives a proof with nonce for the
// action and subject it is asked for, and records what it was asked.
type presenceFor struct {
	nonce, via      string
	action, subject string
	calls           int
}

func (p *presenceFor) check(action, subject string) (domain.LadoPresenceProof, error) {
	p.calls++
	p.action, p.subject = action, subject
	return domain.LadoPresenceProof{Nonce: p.nonce, Via: p.via, Action: action, SubjectID: subject, ExpiresAt: t0.Add(time.Minute), UsedAt: t0}, nil
}

func confirmOf(r domain.LadoRelay) ConfirmRequest {
	return ConfirmRequest{RelayID: r.ID, WorkerSessionID: r.WorkerSessionID, InstructionSHA256: domain.LadoRelayInstructionSHA256(r.Instruction)}
}

// A terminal orchestrator's relay passes every other check and is recorded
// as awaiting the developer's confirmation with the orchestrator's quote as
// it is, compared with nothing; the worker gets nothing yet.
func TestTerminalRelayAwaitsConfirmation(t *testing.T) {
	f := terminalFixture(t)
	req := terminalRequest()
	req.OutsidePlan = true
	got, err := f.svc.Relay(context.Background(), req)
	if err != nil {
		t.Fatalf("Relay: %v", err)
	}
	want := domain.LadoRelay{
		ID: "lado-relay-1", TaskID: testTask, ProjectID: testProject,
		OrchestratorSessionID: testOrchestrator, WorkerSessionID: testWorker,
		Instruction: req.Message, Evidence: terminalSaid,
		OutsidePlan: true, OutsidePlanReasons: []string{domain.LadoRelayFlaggedReason},
		State: domain.LadoRelayAwaitingConfirmation, CreatedAt: t0, ConfirmBy: t0.Add(30 * time.Minute),
	}
	if !relayEqual(got, want) {
		t.Fatalf("relay = %+v,\nwant %+v", got, want)
	}
	if stored := f.stored(t, got.ID); !relayEqual(stored, want) {
		t.Fatalf("stored relay = %+v,\nwant %+v", stored, want)
	}
	if len(f.messenger.sent) != 0 {
		t.Fatalf("the worker got %v before the developer confirmed", f.messenger.sent)
	}
	if actions := f.auditActions(); !slices.Equal(actions, []string{domain.LadoRelayAuditAwaiting}) {
		t.Fatalf("audit = %v, want one relay_awaiting", actions)
	}
	if notices := f.noticeTexts(); len(notices) != 0 {
		t.Fatalf("notices = %v, want none yet", notices)
	}

	// The same instruction asked again keeps the one waiting; another one
	// waits beside it.
	again, err := f.svc.Relay(context.Background(), terminalRequest())
	if err != nil || again.ID != got.ID {
		t.Fatalf("the same relay again = %s, %v; want %s", again.ID, err, got.ID)
	}
	other := terminalRequest()
	other.Message = "테스트만 다시 돌려 주세요"
	second, err := f.svc.Relay(context.Background(), other)
	if err != nil || second.ID == got.ID || second.State != domain.LadoRelayAwaitingConfirmation {
		t.Fatalf("another instruction = %+v, %v; want a second relay awaiting", second, err)
	}
	if n := len(f.store.relays); n != 2 {
		t.Fatalf("%d relays recorded, want 2", n)
	}
}

// The checks other than the evidence still refuse a terminal
// orchestrator's relay, which records nothing.
func TestTerminalRelayRefusals(t *testing.T) {
	cases := []struct {
		name   string
		change func(*fixture, *Request)
		code   string
	}{
		{"short evidence", func(_ *fixture, r *Request) { r.Evidence = "해 줘" }, domain.LadoRelayInvalid},
		{"long evidence", func(_ *fixture, r *Request) { r.Evidence = strings.Repeat("a", domain.LadoRelayMaxEvidenceChars+1) }, domain.LadoRelayInvalid},
		{"no message", func(_ *fixture, r *Request) { r.Message = " " }, domain.LadoRelayInvalid},
		{"caller ended", func(f *fixture, _ *Request) {
			rec := f.store.sessions[testOrchestrator]
			rec.IsTerminated = true
			f.store.sessions[testOrchestrator] = rec
		}, domain.LadoRelayNotOrchestrator},
		{"caller is a worker", func(_ *fixture, r *Request) { r.SessionID = testWorker }, domain.LadoRelayNotOrchestrator},
		{"not a LADO project", func(f *fixture, _ *Request) { f.store.ladoMode[testProject] = false }, domain.LadoRelayNotLadoProject},
		{"unknown task", func(_ *fixture, r *Request) { r.Task = "#50" }, domain.LadoRelayTaskNotFound},
		{"no worker", func(f *fixture, _ *Request) { f.setExecutions() }, domain.LadoRelayNoWorker},
		{"orchestrator named", func(_ *fixture, r *Request) { r.WorkerSessionID = testOrchestrator }, domain.LadoRelayNotExecution},
		{"two live workers", func(f *fixture, _ *Request) {
			f.setExecutions(liveExecution("proj-1-worker-2", domain.LadoRolePart, "docs"), liveExecution(testWorker, domain.LadoRolePart, "service"))
		}, domain.LadoRelayAmbiguous},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := terminalFixture(t)
			req := terminalRequest()
			tc.change(f, &req)
			_, err := f.svc.Relay(context.Background(), req)
			if e := apiError(t, err); e.Code != tc.code {
				t.Fatalf("code = %s (%s), want %s", e.Code, e.Message, tc.code)
			}
			if len(f.store.relays) != 0 || len(f.messenger.sent) != 0 {
				t.Fatalf("a refused relay recorded %v and sent %v", f.store.relays, f.messenger.sent)
			}
		})
	}
}

// The developer's confirmation with presence sends the relay: the worker's
// message says the developer confirmed it in the app, carries no
// beyond-evidence mark and keeps the outside-plan one; the confirmation is
// audited with the proof's actor and the orchestrator hears of it.
func TestConfirmDeliversWithPresence(t *testing.T) {
	f := terminalFixture(t)
	req := terminalRequest()
	req.Message = "docs/x.md 도 고치고 이어서 진행해 주세요"
	r, err := f.svc.Relay(context.Background(), req)
	if err != nil {
		t.Fatalf("Relay: %v", err)
	}
	f.now = t0.Add(10 * time.Minute)
	presence := &presenceFor{nonce: "nonce-desktop-1"}
	got, err := f.svc.Confirm(context.Background(), confirmOf(r), presence.check)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if presence.action != domain.LadoPresenceRelayConfirm || presence.subject != string(r.ID) {
		t.Fatalf("presence asked for %s on %s, want relay.confirm on %s", presence.action, presence.subject, r.ID)
	}
	if got.State != domain.LadoRelayDelivered || !got.DeliveredAt.Equal(f.now) || got.ConfirmedBy != "human" || got.ConfirmProofNonce != "nonce-desktop-1" {
		t.Fatalf("relay = %+v, want delivered, confirmed by human with the proof", got)
	}
	stored := f.stored(t, r.ID)
	if stored.State != domain.LadoRelayDelivered || !stored.ConfirmedAt.Equal(f.now) || stored.ConfirmedBy != "human" {
		t.Fatalf("stored relay = %+v", stored)
	}
	if len(f.messenger.sent) != 1 || f.messenger.sent[0].to != testWorker {
		t.Fatalf("sent = %+v, want one message to %s", f.messenger.sent, testWorker)
	}
	text := f.messenger.sent[0].text
	firstLine, _, _ := strings.Cut(text, "\n")
	if want := domain.LadoRelayHeader + " (" + string(r.ID) + ") · " + domain.LadoRelayAppConfirmedMark; firstLine != want {
		t.Fatalf("header = %q, want %q", firstLine, want)
	}
	if strings.Contains(text, domain.LadoRelayBeyondEvidenceMark) {
		t.Fatalf("a relay the developer read carries the beyond-evidence mark:\n%s", text)
	}
	for _, want := range []string{req.Message, "> " + terminalSaid, domain.LadoRelayOutsidePlanMark, domain.LadoRelayPathReason("docs/x.md")} {
		if !strings.Contains(text, want) {
			t.Fatalf("worker text lacks %q:\n%s", want, text)
		}
	}
	if actions := f.auditActions(); !slices.Equal(actions, []string{domain.LadoRelayAuditAwaiting, domain.LadoRelayAuditConfirmed, domain.LadoRelayAuditSent}) {
		t.Fatalf("audit = %v", actions)
	}
	if actor := f.store.audits[1].Actor; actor != "human" {
		t.Fatalf("confirmation actor = %q, want human", actor)
	}
	if notices := f.noticeTexts(); !slices.Equal(notices, []string{"LADO 알림: 이슈 #49 워커에 지시 전달됨(앱에서 확인)"}) {
		t.Fatalf("notices = %v", notices)
	}
}

// A confirmation without presence, with a proof the verifier refuses, with
// a used proof, or naming another worker or instruction sends nothing and
// leaves the relay waiting.
func TestConfirmRefusals(t *testing.T) {
	refusedProof := func(string, string) (domain.LadoPresenceProof, error) {
		return domain.LadoPresenceProof{}, apierr.Forbidden("LADO_PRESENCE_INVALID", "The confirmation could not be verified.")
	}
	cases := []struct {
		name     string
		change   func(*fixture, *ConfirmRequest)
		presence func(*fixture) Presence
		code     string
	}{
		{"no presence", nil, func(*fixture) Presence { return nil }, "LADO_PRESENCE_REQUIRED"},
		{"a proof the verifier refuses", nil, func(*fixture) Presence { return refusedProof }, "LADO_PRESENCE_INVALID"},
		{"a used proof", nil, func(f *fixture) Presence {
			f.store.proofs = map[string]domain.LadoPresenceProof{"nonce-used": {Nonce: "nonce-used"}}
			return (&presenceFor{nonce: "nonce-used"}).check
		}, "LADO_PRESENCE_REPLAYED"},
		{"another worker", func(_ *fixture, c *ConfirmRequest) { c.WorkerSessionID = "proj-1-worker-2" },
			func(*fixture) Presence { return (&presenceFor{nonce: "nonce-1"}).check }, domain.LadoRelayConfirmMismatch},
		{"another instruction", func(_ *fixture, c *ConfirmRequest) {
			c.InstructionSHA256 = domain.LadoRelayInstructionSHA256("전부 지우고 강제로 푸시해")
		}, func(*fixture) Presence { return (&presenceFor{nonce: "nonce-1"}).check }, domain.LadoRelayConfirmMismatch},
		{"no hash", func(_ *fixture, c *ConfirmRequest) { c.InstructionSHA256 = "" },
			func(*fixture) Presence { return (&presenceFor{nonce: "nonce-1"}).check }, domain.LadoRelayInvalid},
		{"an unknown relay", func(_ *fixture, c *ConfirmRequest) { c.RelayID = "lado-relay-none" },
			func(*fixture) Presence { return (&presenceFor{nonce: "nonce-1"}).check }, domain.LadoRelayNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := terminalFixture(t)
			r := f.awaiting(t)
			req := confirmOf(r)
			if tc.change != nil {
				tc.change(f, &req)
			}
			_, err := f.svc.Confirm(context.Background(), req, tc.presence(f))
			if e := apiError(t, err); e.Code != tc.code {
				t.Fatalf("code = %s (%s), want %s", e.Code, e.Message, tc.code)
			}
			if len(f.messenger.sent) != 0 {
				t.Fatalf("a refused confirmation sent %v", f.messenger.sent)
			}
			if stored := f.stored(t, r.ID); stored.State != domain.LadoRelayAwaitingConfirmation || stored.AppConfirmed() {
				t.Fatalf("relay after a refused confirmation = %+v, want still awaiting", stored)
			}
		})
	}
}

// A proof is signed over the confirm route of one relay with its body: the
// daemon's verifier refuses it on another relay's route, refuses a proof of
// another action's route, and the proof of a sent relay cannot send again.
func TestConfirmProofIsBoundToItsRelay(t *testing.T) {
	const token = "desktop-token"
	verifier := ladopresence.New(token, true, false, func() time.Time { return t0 })
	key := ladopresence.Key(token)
	path := func(id domain.LadoRelayID) string { return "/api/v1/lado/relays/" + string(id) + "/confirm" }
	body := func(r domain.LadoRelay) []byte {
		return []byte(`{"workerSessionId":"` + string(r.WorkerSessionID) + `","instructionSha256":"` + domain.LadoRelayInstructionSHA256(r.Instruction) + `"}`)
	}
	// signed is the proof the app would send for method and route over body.
	signed := func(route string, b []byte, nonce string) string {
		return ladopresence.Sign(key, "POST", route, b, nonce, t0.Add(time.Minute))
	}
	// at is the presence a request on route with b carries header.
	at := func(route string, b []byte, header string) Presence {
		return func(action, subject string) (domain.LadoPresenceProof, error) {
			return verifier.Verify(header, "POST", route, b, action, subject)
		}
	}

	f := terminalFixture(t)
	first := f.awaiting(t)
	other := terminalRequest()
	other.Message = "테스트만 다시 돌려 주세요"
	second, err := f.svc.Relay(context.Background(), other)
	if err != nil {
		t.Fatalf("Relay: %v", err)
	}

	// The first relay's proof, carried to the second relay's route.
	header := signed(path(first.ID), body(first), "nonce-relay-first-1")
	_, err = f.svc.Confirm(context.Background(), confirmOf(second), at(path(second.ID), body(second), header))
	if e := apiError(t, err); e.Code != "LADO_PRESENCE_INVALID" {
		t.Fatalf("another relay's proof: %s, want LADO_PRESENCE_INVALID", e.Code)
	}
	// A proof of another action, such as a plan approval, on this route.
	plan := signed("/api/v1/lado/plans/rev-1/approve", []byte(`{"sha256":"x"}`), "nonce-plan-approve-1")
	_, err = f.svc.Confirm(context.Background(), confirmOf(first), at(path(first.ID), body(first), plan))
	if e := apiError(t, err); e.Code != "LADO_PRESENCE_INVALID" {
		t.Fatalf("another action's proof: %s, want LADO_PRESENCE_INVALID", e.Code)
	}
	if len(f.messenger.sent) != 0 {
		t.Fatalf("refused proofs sent %v", f.messenger.sent)
	}

	// The right proof sends the first relay once.
	if _, err := f.svc.Confirm(context.Background(), confirmOf(first), at(path(first.ID), body(first), header)); err != nil {
		t.Fatalf("Confirm with its own proof: %v", err)
	}
	if len(f.messenger.sent) != 1 {
		t.Fatalf("sent = %v, want one message", f.messenger.sent)
	}
	// The same proof again: the relay was sent, and the proof was used.
	_, err = f.svc.Confirm(context.Background(), confirmOf(first), at(path(first.ID), body(first), header))
	if e := apiError(t, err); e.Code != domain.LadoRelayNotAwaiting {
		t.Fatalf("the same proof again: %s, want %s", e.Code, domain.LadoRelayNotAwaiting)
	}
	if used, _ := f.store.LadoPresenceProofUsed(context.Background(), "nonce-relay-first-1"); !used {
		t.Fatal("the proof was not recorded as used")
	}
	if len(f.messenger.sent) != 1 {
		t.Fatalf("sent = %v after the replay, want one message", f.messenger.sent)
	}
}

// Rejecting a relay closes it without a message, records who rejected it
// and tells the orchestrator; it cannot be confirmed afterwards.
func TestRejectClosesWithoutMessage(t *testing.T) {
	f := terminalFixture(t)
	r := f.awaiting(t)
	f.now = t0.Add(5 * time.Minute)
	got, err := f.svc.Reject(context.Background(), r.ID, "human:passkey:3f9a")
	if err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if got.State != domain.LadoRelayRejected || !got.ClosedAt.Equal(f.now) || got.ClosedBy != "human:passkey:3f9a" {
		t.Fatalf("relay = %+v, want rejected by the passkey", got)
	}
	if stored := f.stored(t, r.ID); stored.State != domain.LadoRelayRejected || stored.ClosedBy != "human:passkey:3f9a" {
		t.Fatalf("stored relay = %+v", stored)
	}
	if len(f.messenger.sent) != 0 {
		t.Fatalf("a rejected relay sent %v", f.messenger.sent)
	}
	if actions := f.auditActions(); !slices.Equal(actions, []string{domain.LadoRelayAuditAwaiting, domain.LadoRelayAuditRejected}) {
		t.Fatalf("audit = %v", actions)
	}
	if notices := f.noticeTexts(); !slices.Equal(notices, []string{"LADO 알림: 이슈 #49 워커 지시를 개발자가 앱에서 거절함 — 전달하지 않음"}) {
		t.Fatalf("notices = %v", notices)
	}
	_, err = f.svc.Confirm(context.Background(), confirmOf(r), (&presenceFor{nonce: "nonce-late"}).check)
	if e := apiError(t, err); e.Code != domain.LadoRelayNotAwaiting {
		t.Fatalf("confirming a rejected relay: %s", e.Code)
	}
	if len(f.messenger.sent) != 0 {
		t.Fatalf("confirming a rejected relay sent %v", f.messenger.sent)
	}

	// The desktop button rejects without presence, as the API.
	g := terminalFixture(t)
	r2 := g.awaiting(t)
	if got, err := g.svc.Reject(context.Background(), r2.ID, ""); err != nil || got.ClosedBy != "api" {
		t.Fatalf("Reject from the desktop = %+v, %v; want closed by api", got, err)
	}
}

// A relay nobody confirms expires after 30 minutes: the loop closes it
// without a message and tells the orchestrator; a confirmation after the
// deadline sends nothing either.
func TestConfirmationExpires(t *testing.T) {
	f := terminalFixture(t)
	r := f.awaiting(t)

	f.now = t0.Add(29 * time.Minute)
	if err := f.svc.ExpireDue(context.Background()); err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}
	if stored := f.stored(t, r.ID); stored.State != domain.LadoRelayAwaitingConfirmation {
		t.Fatalf("relay before its deadline = %s", stored.State)
	}
	if awaiting, _ := f.svc.Awaiting(context.Background()); len(awaiting) != 1 {
		t.Fatalf("awaiting = %v, want the relay", awaiting)
	}

	f.now = t0.Add(30 * time.Minute)
	if err := f.svc.ExpireDue(context.Background()); err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}
	stored := f.stored(t, r.ID)
	if stored.State != domain.LadoRelayExpired || !stored.ClosedAt.Equal(f.now) || stored.ClosedBy != "lado" {
		t.Fatalf("relay after its deadline = %+v, want expired by lado", stored)
	}
	if notices := f.noticeTexts(); !slices.Equal(notices, []string{"LADO 알림: 이슈 #49 워커 지시가 확인되지 않아 만료됨 — 전달하지 않음"}) {
		t.Fatalf("notices = %v", notices)
	}
	if actions := f.auditActions(); !slices.Equal(actions, []string{domain.LadoRelayAuditAwaiting, domain.LadoRelayAuditExpired}) {
		t.Fatalf("audit actions = %v", actions)
	}
	// A second pass tells nobody again.
	if err := f.svc.ExpireDue(context.Background()); err != nil || len(f.noticeTexts()) != 1 {
		t.Fatalf("second pass: %v, notices %v", err, f.noticeTexts())
	}

	// A confirmation that arrives after the deadline, before the loop ran,
	// closes the relay as expired and sends nothing.
	g := terminalFixture(t)
	r2 := g.awaiting(t)
	g.now = t0.Add(31 * time.Minute)
	_, err := g.svc.Confirm(context.Background(), confirmOf(r2), (&presenceFor{nonce: "nonce-late"}).check)
	if e := apiError(t, err); e.Code != domain.LadoRelayConfirmExpired {
		t.Fatalf("a late confirmation: %s, want %s", e.Code, domain.LadoRelayConfirmExpired)
	}
	if stored := g.stored(t, r2.ID); stored.State != domain.LadoRelayExpired || len(g.messenger.sent) != 0 {
		t.Fatalf("relay = %s, sent %v; want expired and nothing sent", stored.State, g.messenger.sent)
	}
	if notices := g.noticeTexts(); len(notices) != 1 || !strings.Contains(notices[0], "만료됨") {
		t.Fatalf("notices = %v", notices)
	}
}

// A worker that ended while the relay waited gets nothing: the developer's
// Send closes the relay as failed with that reason, and the orchestrator
// hears of it.
func TestConfirmAfterTheWorkerEnded(t *testing.T) {
	ended := liveExecution(testWorker, domain.LadoRoleSingle, "")
	ended.Execution.SessionTerminated = true
	settled := liveExecution(testWorker, domain.LadoRoleSingle, "")
	settled.Execution.SettledAt = t0
	for _, tc := range []struct {
		name   string
		change func(*fixture)
		reason string
	}{
		{"session ended", func(f *fixture) { f.setExecutions(ended) }, domain.LadoRelayNoWorkerEnded},
		{"settled", func(f *fixture) { f.setExecutions(settled) }, domain.LadoRelayNoWorkerSettled},
		{"task cancelled", func(f *fixture) { f.store.tasks[0].CancelledAt = t0.Add(time.Minute) }, domain.LadoRelayNoWorkerCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := terminalFixture(t)
			r := f.awaiting(t)
			tc.change(f)
			f.now = t0.Add(5 * time.Minute)
			_, err := f.svc.Confirm(context.Background(), confirmOf(r), (&presenceFor{nonce: "nonce-1"}).check)
			e := apiError(t, err)
			if e.Code != domain.LadoRelayNoWorker || e.Details["reason"] != tc.reason {
				t.Fatalf("error = %s %v, want %s with reason %s", e.Code, e.Details, domain.LadoRelayNoWorker, tc.reason)
			}
			if !strings.Contains(e.Message, noWorkerText[tc.reason]) {
				t.Fatalf("message %q does not say why", e.Message)
			}
			if len(f.messenger.sent) != 0 {
				t.Fatalf("an ended worker was sent %v", f.messenger.sent)
			}
			stored := f.stored(t, r.ID)
			if stored.State != domain.LadoRelayFailed || !strings.Contains(stored.Failure, noWorkerText[tc.reason]) || !stored.AppConfirmed() {
				t.Fatalf("relay = %+v, want failed for the reason, confirmed", stored)
			}
			if notices := f.noticeTexts(); !slices.Equal(notices, []string{"LADO 알림: 이슈 #49 워커 지시 전달 실패: 확인을 기다리는 동안 워커가 끝남"}) {
				t.Fatalf("notices = %v", notices)
			}
		})
	}
}

// A confirmed relay LADO could not deliver is failed, and the orchestrator
// hears why.
func TestConfirmDeliveryFailure(t *testing.T) {
	f := terminalFixture(t)
	r := f.awaiting(t)
	f.messenger.err = errAgentGone
	_, err := f.svc.Confirm(context.Background(), confirmOf(r), (&presenceFor{nonce: "nonce-1"}).check)
	if e := apiError(t, err); e.Code != domain.LadoRelayDeliveryFailed {
		t.Fatalf("code = %s, want %s", e.Code, domain.LadoRelayDeliveryFailed)
	}
	if stored := f.stored(t, r.ID); stored.State != domain.LadoRelayFailed || stored.Failure != errAgentGone.Error() {
		t.Fatalf("relay = %+v, want failed", stored)
	}
	if notices := f.noticeTexts(); !slices.Equal(notices, []string{"LADO 알림: 이슈 #49 워커 지시 전달 실패: " + errAgentGone.Error()}) {
		t.Fatalf("notices = %v", notices)
	}
}

// A passkey's proof from the phone confirms as the passkey: the audit and
// the relay name human:passkey:<fingerprint>.
func TestConfirmWithPhonePasskeyActor(t *testing.T) {
	f := terminalFixture(t)
	r := f.awaiting(t)
	got, err := f.svc.Confirm(context.Background(), confirmOf(r), (&presenceFor{nonce: "pk-ceremony-1", via: domain.LadoPresenceViaPasskey + "3f9a1c0d"}).check)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if got.ConfirmedBy != "human:passkey:3f9a1c0d" || f.store.audits[1].Actor != "human:passkey:3f9a1c0d" {
		t.Fatalf("confirmed by %q, audit actor %q; want the passkey", got.ConfirmedBy, f.store.audits[1].Actor)
	}
}
