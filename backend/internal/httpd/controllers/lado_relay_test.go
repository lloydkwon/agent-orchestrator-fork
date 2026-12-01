package controllers_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladorelay"
)

type fakeLadoRelayService struct {
	relay      domain.LadoRelay
	relays     []domain.LadoRelay
	task       domain.LadoTask
	err        error
	gotReq     ladorelay.Request
	gotTask    domain.LadoTaskID
	gotID      domain.LadoRelayID
	gotConfirm ladorelay.ConfirmRequest
	gotActor   string
	proof      domain.LadoPresenceProof
	proofErr   error
	calls      int
}

func (f *fakeLadoRelayService) Relay(_ context.Context, req ladorelay.Request) (domain.LadoRelay, error) {
	f.calls++
	f.gotReq = req
	return f.relay, f.err
}

func (f *fakeLadoRelayService) List(_ context.Context, taskID domain.LadoTaskID) ([]domain.LadoRelay, error) {
	f.calls++
	f.gotTask = taskID
	return f.relays, f.err
}

func (f *fakeLadoRelayService) Get(_ context.Context, id domain.LadoRelayID) (domain.LadoRelay, domain.LadoTask, error) {
	f.calls++
	f.gotID = id
	return f.relay, f.task, f.err
}

// Confirm asks presence as the service does, for relay.confirm on the relay.
func (f *fakeLadoRelayService) Confirm(_ context.Context, req ladorelay.ConfirmRequest, presence ladorelay.Presence) (domain.LadoRelay, error) {
	f.calls++
	f.gotConfirm = req
	if f.err != nil {
		return domain.LadoRelay{}, f.err
	}
	f.proof, f.proofErr = presence(domain.LadoPresenceRelayConfirm, string(req.RelayID))
	if f.proofErr != nil {
		return domain.LadoRelay{}, f.proofErr
	}
	return f.relay, nil
}

func (f *fakeLadoRelayService) Reject(_ context.Context, id domain.LadoRelayID, actor string) (domain.LadoRelay, error) {
	f.calls++
	f.gotID, f.gotActor = id, actor
	return f.relay, f.err
}

var ladoRelayTime = time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)

func sampleLadoRelay() domain.LadoRelay {
	return domain.LadoRelay{
		ID: "lado-relay-1", TaskID: "lado-task-1", ProjectID: "mer",
		OrchestratorSessionID: "mer-orchestrator-1", WorkerSessionID: "mer-7",
		WorkerRole:  domain.LadoRoleIntegration,
		Instruction: "후속 2건도 이어서 해", Evidence: "그 워커에게 후속 2건도 이어서 해",
		EvidenceMessageID: "msg-9", EvidenceAt: ladoRelayTime.Add(-time.Minute),
		BeyondEvidence: false, OutsidePlan: true,
		OutsidePlanReasons: []string{domain.LadoRelayFlaggedReason},
		State:              domain.LadoRelayDelivered,
		CreatedAt:          ladoRelayTime, DeliveredAt: ladoRelayTime.Add(time.Second),
	}
}

func TestLadoAPI_CreateRelay(t *testing.T) {
	svc := &fakeLadoRelayService{relay: sampleLadoRelay()}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})

	body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/relays",
		`{"sessionId":"mer-orchestrator-1","task":"#49","workerSessionId":"mer-7","message":"후속 2건도 이어서 해","evidence":"그 워커에게 후속 2건도 이어서 해","outsidePlan":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST = %d %s", status, body)
	}
	want := ladorelay.Request{
		SessionID: "mer-orchestrator-1", Task: "#49", WorkerSessionID: "mer-7",
		Message: "후속 2건도 이어서 해", Evidence: "그 워커에게 후속 2건도 이어서 해", OutsidePlan: true,
	}
	if !reflect.DeepEqual(svc.gotReq, want) {
		t.Fatalf("request = %+v, want %+v", svc.gotReq, want)
	}
	got := decodeLadoJSON[controllers.LadoRelayResponse](t, body)
	delivered, evidenceAt := ladoRelayTime.Add(time.Second), ladoRelayTime.Add(-time.Minute)
	wantResp := controllers.LadoRelayResponse{
		ID: "lado-relay-1", TaskID: "lado-task-1", ProjectID: "mer",
		OrchestratorSessionID: "mer-orchestrator-1", WorkerSessionID: "mer-7", WorkerRole: "integration",
		Instruction: "후속 2건도 이어서 해", Evidence: "그 워커에게 후속 2건도 이어서 해",
		EvidenceMessageID: "msg-9", EvidenceAt: &evidenceAt,
		OutsidePlan: true, OutsidePlanReasons: []string{domain.LadoRelayFlaggedReason},
		State: "delivered", CreatedAt: ladoRelayTime, DeliveredAt: &delivered,
	}
	if !reflect.DeepEqual(got, wantResp) {
		t.Fatalf("response = %+v\nwant %+v", got, wantResp)
	}
}

func TestLadoAPI_CreateRelayShapeOfASingleWorker(t *testing.T) {
	relay := sampleLadoRelay()
	relay.WorkerRole, relay.OutsidePlan, relay.OutsidePlanReasons = domain.LadoRoleSingle, false, nil
	relay.BeyondEvidence = true
	svc := &fakeLadoRelayService{relay: relay}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})

	body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/relays",
		`{"sessionId":"mer-orchestrator-1","task":"lado-task-1","message":"a","evidence":"abcd"}`)
	if status != http.StatusCreated {
		t.Fatalf("POST = %d %s", status, body)
	}
	text := string(body)
	for _, want := range []string{`"outsidePlanReasons":[]`, `"beyondEvidence":true`, `"outsidePlan":false`} {
		if !strings.Contains(text, want) {
			t.Fatalf("body %s lacks %s", text, want)
		}
	}
	for _, absent := range []string{`"workerRole"`, `"partId"`, `"failure"`} {
		if strings.Contains(text, absent) {
			t.Fatalf("body %s has %s", text, absent)
		}
	}
	if svc.gotReq.WorkerSessionID != "" || svc.gotReq.OutsidePlan {
		t.Fatalf("request = %+v", svc.gotReq)
	}
}

func TestLadoAPI_CreateRelayRejectsUnknownFields(t *testing.T) {
	svc := &fakeLadoRelayService{relay: sampleLadoRelay()}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})

	// The sender display name is not an API field: nothing outside the
	// daemon can label a message as LADO's.
	body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/relays",
		`{"sessionId":"o","task":"#1","message":"m","evidence":"abcd","senderDisplayName":"x"}`)
	if status != http.StatusBadRequest || svc.calls != 0 {
		t.Fatalf("POST = %d %s, calls %d", status, body, svc.calls)
	}
}

func TestLadoAPI_CreateRelayErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
	}{
		{"invalid", apierr.Invalid(domain.LadoRelayInvalid, "The instruction is required.", map[string]any{"field": "message"}), http.StatusBadRequest},
		{"not orchestrator", apierr.New(apierr.KindForbidden, domain.LadoRelayNotOrchestrator, "Only a live orchestrator…", nil), http.StatusForbidden},
		{"evidence not found", apierr.New(apierr.KindForbidden, domain.LadoRelayEvidenceUnverified, "not found",
			map[string]any{"reason": domain.LadoRelayEvidenceNotFound}), http.StatusForbidden},
		{"wrong project", apierr.New(apierr.KindForbidden, domain.LadoRelayWrongProject, "another project", nil), http.StatusForbidden},
		{"not lado", apierr.Conflict(domain.LadoRelayNotLadoProject, "not LADO", nil), http.StatusConflict},
		{"task not found", apierr.NotFound(domain.LadoRelayTaskNotFound, "No task"), http.StatusNotFound},
		{"no worker", apierr.Conflict(domain.LadoRelayNoWorker, "ended", map[string]any{"reason": domain.LadoRelayNoWorkerEnded}), http.StatusConflict},
		{"not execution", apierr.Conflict(domain.LadoRelayNotExecution, "plan worker", nil), http.StatusConflict},
		{"ambiguous", apierr.Conflict(domain.LadoRelayAmbiguous, "two workers", map[string]any{
			"candidates": []map[string]any{{"sessionId": "mer-7", "role": "part", "partId": "api"}},
		}), http.StatusConflict},
		{"delivery failed", apierr.Conflict(domain.LadoRelayDeliveryFailed, "exited", map[string]any{"relayId": "lado-relay-2"}), http.StatusConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeLadoRelayService{err: tc.err}
			srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})
			body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/relays",
				`{"sessionId":"o","task":"#1","message":"m","evidence":"abcd"}`)
			if status != tc.status {
				t.Fatalf("status = %d %s, want %d", status, body, tc.status)
			}
			got := decodeLadoJSON[envelope.APIError](t, body)
			var e *apierr.Error
			if !errors.As(tc.err, &e) {
				t.Fatalf("case error %v is no API error", tc.err)
			}
			if got.Code != e.Code {
				t.Fatalf("code = %q, want %q", got.Code, e.Code)
			}
			if len(e.Details) > 0 && len(got.Details) == 0 {
				t.Fatalf("details dropped: %s", body)
			}
		})
	}
}

func TestLadoAPI_ListTaskRelays(t *testing.T) {
	older := sampleLadoRelay()
	older.ID, older.CreatedAt = "lado-relay-0", ladoRelayTime.Add(-time.Hour)
	older.State, older.Failure, older.DeliveredAt = domain.LadoRelayFailed, "agent exited", time.Time{}
	svc := &fakeLadoRelayService{relays: []domain.LadoRelay{sampleLadoRelay(), older}}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})

	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/tasks/lado-task-1/relays", "")
	if status != http.StatusOK || svc.gotTask != "lado-task-1" {
		t.Fatalf("GET = %d %s, task %q", status, body, svc.gotTask)
	}
	got := decodeLadoJSON[controllers.LadoRelayListResponse](t, body)
	if len(got.Relays) != 2 || got.Relays[0].ID != "lado-relay-1" || got.Relays[1].ID != "lado-relay-0" {
		t.Fatalf("relays = %+v", got.Relays)
	}
	if r := got.Relays[1]; r.State != "failed" || r.Failure != "agent exited" || r.DeliveredAt != nil {
		t.Fatalf("failed relay = %+v", r)
	}
}

func TestLadoAPI_ListTaskRelaysEmptyAndMissing(t *testing.T) {
	svc := &fakeLadoRelayService{}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})
	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/tasks/lado-task-1/relays", "")
	if status != http.StatusOK || !strings.Contains(string(body), `"relays":[]`) {
		t.Fatalf("GET = %d %s", status, body)
	}

	svc.err = apierr.NotFound(domain.LadoRelayTaskNotFound, "No LADO task lado-task-x.")
	body, status, _ = doRequest(t, srv, "GET", "/api/v1/lado/tasks/lado-task-x/relays", "")
	if status != http.StatusNotFound || decodeLadoJSON[envelope.APIError](t, body).Code != domain.LadoRelayTaskNotFound {
		t.Fatalf("GET missing = %d %s", status, body)
	}
}

func TestLadoAPI_RelayRoutesWithoutServiceAre501(t *testing.T) {
	srv := newLadoTestServer(t, httpd.APIDeps{})
	for _, route := range []struct{ method, path, body string }{
		{"POST", "/api/v1/lado/relays", `{}`},
		{"GET", "/api/v1/lado/tasks/lado-task-1/relays", ""},
		{"GET", "/api/v1/lado/relays/lado-relay-1", ""},
		{"POST", "/api/v1/lado/relays/lado-relay-1/confirm", `{}`},
		{"POST", "/api/v1/lado/relays/lado-relay-1/reject", ""},
	} {
		if _, status, _ := doRequest(t, srv, route.method, route.path, route.body); status != http.StatusNotImplemented {
			t.Fatalf("%s %s = %d", route.method, route.path, status)
		}
	}
}

// awaitingLadoRelay is a terminal orchestrator's relay waiting for the
// developer's confirmation (issue #41).
func awaitingLadoRelay() domain.LadoRelay {
	r := sampleLadoRelay()
	r.EvidenceMessageID, r.EvidenceAt, r.DeliveredAt = "", time.Time{}, time.Time{}
	r.State, r.ConfirmBy = domain.LadoRelayAwaitingConfirmation, ladoRelayTime.Add(30*time.Minute)
	return r
}

// A terminal orchestrator's relay is accepted, not created: it waits.
func TestLadoAPI_CreateRelayAwaitingConfirmation(t *testing.T) {
	svc := &fakeLadoRelayService{relay: awaitingLadoRelay()}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})
	body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/relays",
		`{"sessionId":"mer-orchestrator-1","task":"#49","message":"후속 2건도 이어서 해","evidence":"그 워커에게 후속 2건도 이어서 해"}`)
	if status != http.StatusAccepted {
		t.Fatalf("POST = %d %s, want 202", status, body)
	}
	got := decodeLadoJSON[controllers.LadoRelayResponse](t, body)
	if got.State != "awaiting_confirmation" || got.ConfirmBy == nil || !got.ConfirmBy.Equal(ladoRelayTime.Add(30*time.Minute)) ||
		got.EvidenceAt != nil || got.EvidenceMessageID != "" || got.DeliveredAt != nil {
		t.Fatalf("response = %+v", got)
	}
	for _, absent := range []string{`"evidenceAt"`, `"confirmedAt"`, `"confirmedBy"`, `"closedAt"`, `"closedBy"`} {
		if strings.Contains(string(body), absent) {
			t.Fatalf("body %s has %s", body, absent)
		}
	}
}

// The confirmation window reads a relay with its task's issue.
func TestLadoAPI_GetRelay(t *testing.T) {
	svc := &fakeLadoRelayService{relay: awaitingLadoRelay(), task: domain.LadoTask{
		ID: "lado-task-1", IssueRef: "github:acme/app#49", Issue: domain.LadoObservedIssue{Title: "워커 지시 전달"},
	}}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})
	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/relays/lado-relay-1", "")
	if status != http.StatusOK || svc.gotID != "lado-relay-1" {
		t.Fatalf("GET = %d %s, id %q", status, body, svc.gotID)
	}
	got := decodeLadoJSON[controllers.LadoRelayDetailResponse](t, body)
	if got.IssueRef != "github:acme/app#49" || got.IssueTitle != "워커 지시 전달" || got.Relay.ID != "lado-relay-1" ||
		got.Relay.State != "awaiting_confirmation" || got.Relay.Instruction != "후속 2건도 이어서 해" {
		t.Fatalf("detail = %+v", got)
	}

	svc.err = apierr.NotFound(domain.LadoRelayNotFound, "No LADO relay lado-relay-x.")
	body, status, _ = doRequest(t, srv, "GET", "/api/v1/lado/relays/lado-relay-x", "")
	if status != http.StatusNotFound || decodeLadoJSON[envelope.APIError](t, body).Code != domain.LadoRelayNotFound {
		t.Fatalf("GET missing = %d %s", status, body)
	}
}

// The developer's Send passes the presence check over the exact body to the
// service, which asks it for relay.confirm on the relay.
func TestLadoAPI_ConfirmRelay(t *testing.T) {
	const path = "/api/v1/lado/relays/lado-relay-1/confirm"
	hash := domain.LadoRelayInstructionSHA256("후속 2건도 이어서 해")
	sent := `{"workerSessionId":"mer-7","instructionSha256":"` + hash + `"}`

	t.Run("a proof over the exact body sends it", func(t *testing.T) {
		delivered := awaitingLadoRelay()
		delivered.State, delivered.DeliveredAt = domain.LadoRelayDelivered, ladoRelayTime.Add(time.Minute)
		delivered.ConfirmedAt, delivered.ConfirmedBy, delivered.ConfirmProofNonce = ladoRelayTime.Add(time.Minute), "human", "BBBBBBBBBBBBBBBBBBBBBB"
		presence := &recordingPresence{}
		svc := &fakeLadoRelayService{relay: delivered}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc, LadoPresence: presence})
		body, status := ladoHeaderRequest(t, srv, "POST", path, sent, map[string]string{"X-LADO-Presence": "v1.proof-from-the-app"})
		if status != http.StatusOK {
			t.Fatalf("status = %d, body %s", status, body)
		}
		want := ladorelay.ConfirmRequest{RelayID: "lado-relay-1", WorkerSessionID: "mer-7", InstructionSHA256: hash}
		if svc.gotConfirm != want {
			t.Fatalf("service got %+v, want %+v", svc.gotConfirm, want)
		}
		if presence.header != "v1.proof-from-the-app" || presence.method != "POST" || presence.path != path || string(presence.body) != sent ||
			presence.action != domain.LadoPresenceRelayConfirm || presence.subject != "lado-relay-1" {
			t.Fatalf("verifier got %q %s %s body %q for %s %s", presence.header, presence.method, presence.path, presence.body, presence.action, presence.subject)
		}
		got := decodeLadoJSON[controllers.LadoRelayResponse](t, body)
		if got.State != "delivered" || got.ConfirmedBy != "human" || got.ConfirmedAt == nil {
			t.Fatalf("relay = %+v", got)
		}
	})

	t.Run("without the desktop's verifier it is refused", func(t *testing.T) {
		svc := &fakeLadoRelayService{relay: awaitingLadoRelay()}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})
		body, status := ladoHeaderRequest(t, srv, "POST", path, sent, nil)
		if status != http.StatusForbidden || decodeLadoJSON[envelope.APIError](t, body).Code != "LADO_PRESENCE_UNAVAILABLE" {
			t.Fatalf("status = %d, body %s", status, body)
		}
	})

	t.Run("an unknown field is refused before the service", func(t *testing.T) {
		svc := &fakeLadoRelayService{relay: awaitingLadoRelay()}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc, LadoPresence: &recordingPresence{}})
		body, status := ladoHeaderRequest(t, srv, "POST", path, `{"workerSessionId":"mer-7","instructionSha256":"`+hash+`","instruction":"다른 지시"}`, nil)
		if status != http.StatusBadRequest || svc.calls != 0 {
			t.Fatalf("status = %d, body %s, calls %d", status, body, svc.calls)
		}
	})

	t.Run("refusals reach the app as they are", func(t *testing.T) {
		for _, err := range []error{
			apierr.Conflict(domain.LadoRelayConfirmMismatch, "another instruction", map[string]any{"relayId": "lado-relay-1"}),
			apierr.Conflict(domain.LadoRelayConfirmExpired, "expired", map[string]any{"relayId": "lado-relay-1"}),
			apierr.Conflict(domain.LadoRelayNotAwaiting, "rejected", map[string]any{"relayId": "lado-relay-1"}),
			apierr.Conflict(domain.LadoRelayNoWorker, "ended", map[string]any{"reason": domain.LadoRelayNoWorkerEnded}),
		} {
			svc := &fakeLadoRelayService{err: err}
			srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc, LadoPresence: &recordingPresence{}})
			body, status := ladoHeaderRequest(t, srv, "POST", path, sent, nil)
			var e *apierr.Error
			_ = errors.As(err, &e)
			if status != http.StatusConflict || decodeLadoJSON[envelope.APIError](t, body).Code != e.Code {
				t.Fatalf("%s: status = %d, body %s", e.Code, status, body)
			}
		}
	})
}

// The desktop's Reject needs no presence: it sends nothing. The service
// records it as the API's.
func TestLadoAPI_RejectRelay(t *testing.T) {
	rejected := awaitingLadoRelay()
	rejected.State, rejected.ClosedAt, rejected.ClosedBy = domain.LadoRelayRejected, ladoRelayTime.Add(time.Minute), "api"
	svc := &fakeLadoRelayService{relay: rejected}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoRelay: svc})
	body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/relays/lado-relay-1/reject", "")
	if status != http.StatusOK || svc.gotID != "lado-relay-1" || svc.gotActor != "" {
		t.Fatalf("POST = %d %s, id %q, actor %q", status, body, svc.gotID, svc.gotActor)
	}
	got := decodeLadoJSON[controllers.LadoRelayResponse](t, body)
	if got.State != "rejected" || got.ClosedBy != "api" || got.ClosedAt == nil {
		t.Fatalf("relay = %+v", got)
	}
}
