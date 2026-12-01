package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// mustApprovedLadoMerge approves the head of a new record of exec's PR with
// a merge in mode (#31) and returns the approval.
func mustApprovedLadoMerge(t *testing.T, s *sqlite.Store, exec domain.LadoExecution, id, prURL string, head byte, mode domain.LadoMergeMode, at time.Time) domain.LadoIntegrationApproval {
	t.Helper()
	record := ladoVerification(t, exec.SessionID, prURL, ladoHead(head), at)
	mustUpsertLadoVerification(t, s, record)
	a := ladoIntegrationApproval(t, id, record, domain.LadoIntegrationStatusPosted, at.Add(time.Minute))
	a.Merge = &domain.LadoIntegrationMerge{
		Mode: mode, Recommended: domain.LadoMergeApproveOnly, State: domain.LadoInitialMergeState(mode, false),
		Reasons: []domain.LadoMergeReason{{Code: domain.LadoMergeReasonEarlierOverlap, TaskID: "lado-task-26", Issue: 26, PRURL: "https://github.com/acme/demo/pull/27", PRNumber: 27, Paths: []string{"src/a.go"}}},
	}
	mustApproveLadoIntegration(t, s, a)
	return a
}

func TestLadoIntegrationMergeIsRecordedWithItsApproval(t *testing.T) {
	s := openLadoVerifyStore(t)
	ctx := context.Background()
	at := ladoVerifyAt
	exec := mustLadoExecution(t, s, "1", at, false)
	prURL := mustWriteLadoHeadPR(t, s, exec.SessionID, 7, domain.PRStateOpen, ladoHead('a'), at).URL
	a := mustApprovedLadoMerge(t, s, exec, "lado-integration-1", prURL, 'a', domain.LadoMergeNow, at)

	want := domain.LadoIntegrationMerge{
		ApprovalID: a.ID, ExecutionSessionID: exec.SessionID, PRURL: prURL, HeadSHA: a.HeadSHA,
		Mode: domain.LadoMergeNow, Recommended: domain.LadoMergeApproveOnly, Reasons: a.Merge.Reasons,
		State: domain.LadoMergeQueued, UpdatedAt: a.ApprovedAt.UTC(),
	}
	got, ok, err := s.LadoIntegrationMerge(ctx, a.ID)
	if err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("merge = %+v (%v, %v)\nwant %+v", got, ok, err, want)
	}
	// The approval reads carry it, and so do the execution's facts.
	if approval, ok := ladoApprovalOf(t, s, exec.SessionID, prURL, a.HeadSHA); !ok || approval.Merge == nil || !reflect.DeepEqual(*approval.Merge, want) {
		t.Fatalf("approval = %+v, want its merge", approval)
	}
	queued, err := s.ListLadoIntegrationMergesByState(ctx, []domain.LadoMergeState{domain.LadoMergeQueued, domain.LadoMergeMerging}, 10)
	if err != nil || len(queued) != 1 || queued[0].ApprovalID != a.ID {
		t.Fatalf("queued merges = %+v, %v", queued, err)
	}

	// A transition moves from the states named only.
	if moved, err := s.TransitionLadoIntegrationMerge(ctx, a.ID, []domain.LadoMergeState{domain.LadoMergeWaiting}, domain.LadoMergeMerging, 0, "", at, at.Add(time.Hour)); err != nil || moved {
		t.Fatalf("transition from waiting = (%v, %v), want not moved", moved, err)
	}
	started := at.Add(2 * time.Hour)
	if moved, err := s.TransitionLadoIntegrationMerge(ctx, a.ID, []domain.LadoMergeState{domain.LadoMergeQueued}, domain.LadoMergeMerging, 0, "", started, started); err != nil || !moved {
		t.Fatalf("transition to merging = (%v, %v)", moved, err)
	}
	if moved, err := s.TransitionLadoIntegrationMerge(ctx, a.ID, []domain.LadoMergeState{domain.LadoMergeMerging}, domain.LadoMergeMerging, 2, "refused", time.Time{}, started.Add(time.Minute)); err != nil || !moved {
		t.Fatalf("count an attempt = (%v, %v)", moved, err)
	}
	got, _, _ = s.LadoIntegrationMerge(ctx, a.ID)
	if got.State != domain.LadoMergeMerging || got.Attempts != 2 || got.Error != "refused" || !got.StartedAt.Equal(started) || !got.UpdatedAt.Equal(started.Add(time.Minute)) {
		t.Fatalf("merge = %+v, want merging since %v after 2 attempts", got, started)
	}
	exec, _, _ = s.LadoExecution(ctx, exec.SessionID)
	if exec.PR.URL != prURL || !exec.Integration.HeadApproved || exec.Integration.MergeMode != domain.LadoMergeNow || exec.Integration.MergeState != domain.LadoMergeMerging || exec.Integration.MergeError != "refused" {
		t.Fatalf("execution PR %s integration = %+v, want merging after a refusal", exec.PR.URL, exec.Integration)
	}
}

func TestRequestLadoIntegrationMergeStoresProofAndAuditTogether(t *testing.T) {
	s := openLadoVerifyStore(t)
	ctx := context.Background()
	at := ladoVerifyAt
	exec := mustLadoExecution(t, s, "1", at, false)
	a := mustApprovedLadoMerge(t, s, exec, "lado-integration-1", "https://github.com/acme/demo/pull/7", 'a', domain.LadoMergeApproveOnly, at)
	requestable := []domain.LadoMergeState{domain.LadoMergeWaiting, domain.LadoMergeBlocked, domain.LadoMergeFailed}
	proof := domain.LadoPresenceProof{Nonce: "nonce-merge-1", Action: domain.LadoPresenceIntegrationMerge, SubjectID: string(exec.SessionID) + "@" + a.HeadSHA,
		ExpiresAt: at.Add(3 * time.Hour), UsedAt: at.Add(2 * time.Hour)}
	audit := domain.LadoAuditEvent{At: at.Add(2 * time.Hour), Actor: "human", Action: domain.LadoAuditIntegrationMergeRequested,
		SubjectKind: "execution", SubjectID: string(exec.SessionID), Payload: json.RawMessage(`{"approval":"lado-integration-1"}`)}

	before := ladoAuditProbe(t, s)
	if moved, err := s.RequestLadoIntegrationMerge(ctx, a.ID, requestable, proof, audit); err != nil || !moved {
		t.Fatalf("RequestLadoIntegrationMerge = (%v, %v)", moved, err)
	}
	if after := ladoAuditProbe(t, s); after != before+2 {
		t.Fatalf("the request appended %d audit events, want 1", after-before-1)
	}
	got, _, _ := s.LadoIntegrationMerge(ctx, a.ID)
	if got.State != domain.LadoMergeQueued || got.RequestedBy != "human" || got.ProofNonce != proof.Nonce {
		t.Fatalf("merge = %+v, want queued by the request", got)
	}
	if used, err := s.LadoPresenceProofUsed(ctx, proof.Nonce); err != nil || !used {
		t.Fatalf("proof used = (%v, %v)", used, err)
	}

	// A merge no longer requestable keeps neither the proof nor an event.
	other := proof
	other.Nonce = "nonce-merge-2"
	before = ladoAuditProbe(t, s)
	if moved, err := s.RequestLadoIntegrationMerge(ctx, a.ID, requestable, other, audit); err != nil || moved {
		t.Fatalf("request of a queued merge = (%v, %v), want not moved", moved, err)
	}
	if after := ladoAuditProbe(t, s); after != before+1 {
		t.Fatalf("a refused request appended %d audit events", after-before-1)
	}
	if used, _ := s.LadoPresenceProofUsed(ctx, other.Nonce); used {
		t.Fatal("a refused request kept its proof")
	}
	// A proof used before is refused.
	if _, err := s.TransitionLadoIntegrationMerge(ctx, a.ID, []domain.LadoMergeState{domain.LadoMergeQueued}, domain.LadoMergeFailed, 0, "x", time.Time{}, at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestLadoIntegrationMerge(ctx, a.ID, requestable, proof, audit); !errors.Is(err, domain.ErrLadoPresenceReplayed) {
		t.Fatalf("replayed proof = %v, want ErrLadoPresenceReplayed", err)
	}
}

func TestLadoIntegrationMergesOfRevokedApprovalsAreNotListed(t *testing.T) {
	s := openLadoVerifyStore(t)
	ctx := context.Background()
	at := ladoVerifyAt
	exec := mustLadoExecution(t, s, "1", at, false)
	a := mustApprovedLadoMerge(t, s, exec, "lado-integration-1", "https://github.com/acme/demo/pull/7", 'a', domain.LadoMergeNow, at)
	event := domain.LadoAuditEvent{At: at.Add(time.Hour), Actor: "lado", Action: "integration.revoked", SubjectKind: "execution", SubjectID: string(exec.SessionID)}
	if revoked, err := s.RevokeLadoIntegrationApproval(ctx, a.ID, domain.LadoCodeBaseOverlap, at.Add(time.Hour), event); err != nil || !revoked {
		t.Fatalf("revoke = (%v, %v)", revoked, err)
	}
	if queued, err := s.ListLadoIntegrationMergesByState(ctx, []domain.LadoMergeState{domain.LadoMergeQueued}, 10); err != nil || len(queued) != 0 {
		t.Fatalf("queued merges after the revocation = %+v, %v; want none", queued, err)
	}
}

func TestLadoProjectMergeDeploys(t *testing.T) {
	s := openLadoVerifyStore(t)
	ctx := context.Background()
	if settings, err := s.LadoProjectSettings(ctx, "mer"); err != nil || settings.MergeDeploys {
		t.Fatalf("settings = %+v, %v; want merge deploys off", settings, err)
	}
	before := ladoAuditProbe(t, s)
	event := domain.LadoAuditEvent{At: ladoVerifyAt, Actor: "api", Action: "project.merge_deploys_changed", SubjectKind: "project", SubjectID: "mer"}
	if err := s.SetLadoProjectMergeDeploys(ctx, "mer", true, event); err != nil {
		t.Fatalf("SetLadoProjectMergeDeploys: %v", err)
	}
	if after := ladoAuditProbe(t, s); after != before+2 {
		t.Fatalf("the change appended %d audit events, want 1", after-before-1)
	}
	if settings, err := s.LadoProjectSettings(ctx, "mer"); err != nil || !settings.MergeDeploys || !settings.LadoMode {
		t.Fatalf("settings = %+v, %v; want merge deploys on and LADO mode kept", settings, err)
	}
}
