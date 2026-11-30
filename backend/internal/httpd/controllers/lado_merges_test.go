package controllers_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
)

// fakeLadoMergeService answers a merge request and, like the real service,
// checks the request's presence before it queues anything.
type fakeLadoMergeService struct {
	err      error
	got      domain.LadoMergeRequest
	calls    int
	proof    domain.LadoPresenceProof
	presence bool
}

func (f *fakeLadoMergeService) RequestMerge(_ context.Context, req domain.LadoMergeRequest, presence func(action, subject string) (domain.LadoPresenceProof, error)) (domain.LadoIntegrationMerge, error) {
	f.calls++
	f.got = req
	f.presence = presence != nil
	m := domain.LadoIntegrationMerge{
		ApprovalID: "ap1", ExecutionSessionID: req.SessionID, PRURL: req.PRURL, HeadSHA: strings.ToLower(req.HeadSHA),
		Mode: domain.LadoMergeApproveOnly, Recommended: domain.LadoMergeApproveOnly, State: domain.LadoMergeWaiting,
		Reasons: []domain.LadoMergeReason{{Code: domain.LadoMergeReasonMergeDeploys}}, UpdatedAt: presenceNow,
	}
	if f.err != nil {
		return domain.LadoIntegrationMerge{}, f.err
	}
	if req.DryRun {
		return m, nil
	}
	if presence == nil {
		return domain.LadoIntegrationMerge{}, apierr.Forbidden("LADO_PRESENCE_REQUIRED", "Merge in the AO desktop app.")
	}
	proof, err := presence(domain.LadoPresenceIntegrationMerge, domain.LadoIntegrationMergeSubject(req.SessionID, req.HeadSHA))
	if err != nil {
		return domain.LadoIntegrationMerge{}, err
	}
	f.proof = proof
	m.State = domain.LadoMergeQueued
	return m, nil
}

func TestLadoAPI_IntegrationApprovePassesTheMergeMode(t *testing.T) {
	presence := &recordingPresence{}
	result := ladoApproveResult(t, presenceNow)
	result.Recommendation = domain.LadoMergeRecommendation{Mode: domain.LadoMergeApproveOnly, Reasons: []domain.LadoMergeReason{{
		Code: domain.LadoMergeReasonEarlierOverlap, TaskID: "t26", Issue: 26, PRURL: "https://github.com/acme/demo/pull/27", PRNumber: 27, Paths: []string{"a.go"},
	}}}
	svc := &fakeLadoVerifyService{result: result}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoVerify: svc, LadoPresence: presence})
	path := "/api/v1/lado/executions/mer-1/integration-approve"

	// The dry run carries the recommendation the window selects first.
	body, status, _ := doRequest(t, srv, "POST", path, `{"prUrl":"https://github.com/acme/demo/pull/7","headSha":"`+ladoVerifyHead+`","dryRun":true}`)
	if status != http.StatusOK {
		t.Fatalf("dry run status = %d, body %s", status, body)
	}
	got := decodeLadoJSON[controllers.LadoIntegrationApproveResponse](t, body)
	if rec := got.Recommendation; rec.Mode != "approve_only" || len(rec.Reasons) != 1 || rec.Reasons[0].Code != "earlier_overlap" ||
		rec.Reasons[0].Issue != 26 || rec.Reasons[0].PRNumber != 27 || rec.Fixed {
		t.Fatalf("recommendation = %+v", rec)
	}

	sent := `{"prUrl":"https://github.com/acme/demo/pull/7","headSha":"` + ladoVerifyHead + `","verificationSha256":"` + result.SHA256 +
		`","acknowledge":["outside_plan","unprotected"],"mergeMode":"merge_now"}`
	body, status = ladoHeaderRequest(t, srv, "POST", path, sent, map[string]string{"X-LADO-Presence": "v1.proof-from-the-app"})
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, body)
	}
	if svc.gotApprove.MergeMode != domain.LadoMergeNow || string(presence.body) != sent {
		t.Fatalf("service got mode %q, verifier body %q; want merge_now over the exact body", svc.gotApprove.MergeMode, presence.body)
	}
}

func TestLadoAPI_IntegrationMerge(t *testing.T) {
	path := "/api/v1/lado/executions/mer-1/integration-merge"
	sent := `{"prUrl":"https://github.com/acme/demo/pull/7","headSha":"` + strings.ToUpper(ladoVerifyHead) + `"}`

	t.Run("not wired", func(t *testing.T) {
		srv := newLadoTestServer(t, httpd.APIDeps{})
		body, status, _ := doRequest(t, srv, "POST", path, sent)
		if status != http.StatusNotImplemented {
			t.Fatalf("status = %d, body %s; want 501", status, body)
		}
	})

	t.Run("a dry run checks without presence", func(t *testing.T) {
		svc := &fakeLadoMergeService{}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoMerges: svc, LadoPresence: &recordingPresence{}})
		body, status, _ := doRequest(t, srv, "POST", path, `{"prUrl":"https://github.com/acme/demo/pull/7","headSha":"`+ladoVerifyHead+`","dryRun":true}`)
		if status != http.StatusOK || !svc.got.DryRun || svc.presence {
			t.Fatalf("status = %d, body %s, dry run %v, presence %v", status, body, svc.got.DryRun, svc.presence)
		}
		got := decodeLadoJSON[controllers.LadoIntegrationMergeResponse](t, body)
		if got.State != "waiting" || got.Mode != "approve_only" || len(got.Reasons) != 1 || got.Reasons[0].Code != "merge_deploys" {
			t.Fatalf("merge = %+v", got)
		}
	})

	t.Run("a request queues with a proof over the exact body", func(t *testing.T) {
		presence := &recordingPresence{}
		svc := &fakeLadoMergeService{}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoMerges: svc, LadoPresence: presence})
		body, status := ladoHeaderRequest(t, srv, "POST", path, sent, map[string]string{"X-LADO-Presence": "v1.proof-from-the-app"})
		if status != http.StatusAccepted {
			t.Fatalf("status = %d, body %s; want 202", status, body)
		}
		if presence.method != "POST" || presence.path != path || string(presence.body) != sent ||
			presence.action != domain.LadoPresenceIntegrationMerge || presence.subject != "mer-1@"+ladoVerifyHead {
			t.Fatalf("verifier got %s %s body %q for %s %s", presence.method, presence.path, presence.body, presence.action, presence.subject)
		}
		if svc.got.SessionID != "mer-1" || svc.got.PRURL != "https://github.com/acme/demo/pull/7" || svc.got.DryRun {
			t.Fatalf("service got %+v", svc.got)
		}
		if got := decodeLadoJSON[controllers.LadoIntegrationMergeResponse](t, body); got.State != "queued" {
			t.Fatalf("merge = %+v, want queued", got)
		}
	})

	t.Run("refusals reach the app as they are", func(t *testing.T) {
		svc := &fakeLadoMergeService{err: apierr.Conflict("LADO_MERGE_PREFLIGHT_BLOCKED", "LADO did not merge: head_changed.", map[string]any{"reasons": []string{"head_changed"}})}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoMerges: svc, LadoPresence: &recordingPresence{}})
		body, status := ladoHeaderRequest(t, srv, "POST", path, sent, map[string]string{"X-LADO-Presence": "v1.proof-from-the-app"})
		wantLadoErrorCode(t, body, status, http.StatusConflict, "LADO_MERGE_PREFLIGHT_BLOCKED")
	})

	t.Run("an unknown field never reaches the service", func(t *testing.T) {
		svc := &fakeLadoMergeService{}
		srv := newLadoTestServer(t, httpd.APIDeps{LadoMerges: svc, LadoPresence: &recordingPresence{}})
		body, status, _ := doRequest(t, srv, "POST", path, `{"prUrl":"x","headSha":"y","mergeMode":"merge_now"}`)
		wantLadoErrorCode(t, body, status, http.StatusBadRequest, "INVALID_JSON")
		if svc.calls != 0 {
			t.Fatalf("the service was called for a body with an unknown field")
		}
	})
}
