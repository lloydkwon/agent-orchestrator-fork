package review

// LADO fork (#101): a LADO worker's reviewer closed after its verdict stays
// closed when the daemon starts again and when its worker is restored.

import (
	"context"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// seedChatReviewer records a Chat reviewer of the fixture's worker with no
// handle, as the closing leaves it, and one pass of it.
func (f *ladoRetireFixture) seedChatReviewer(t *testing.T, status domain.ReviewRunStatus, verdict domain.ReviewVerdict) domain.Review {
	t.Helper()
	ctx := context.Background()
	now := *f.now
	review := domain.Review{
		ID: "rev-chat", SessionID: f.worker.ID, ProjectID: f.worker.ProjectID, Harness: domain.ReviewerClaudeCode,
		InterfaceMode: domain.ReviewerInterfaceChat, ProviderConversationID: "conv-1", AgentSessionID: "agent-1",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := f.store.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	run := domain.ReviewRun{
		ID: "run-chat", ReviewID: review.ID, SessionID: f.worker.ID, BatchID: "batch-chat", Harness: domain.ReviewerClaudeCode,
		TriggerSource: domain.ReviewTriggerAgent, PRURL: ladoRetirePRURL, TargetSHA: "sha1",
		Status: status, Verdict: verdict, CreatedAt: now,
	}
	if !status.IsActive() {
		run.EndedAt = &now
	}
	if err := f.store.InsertReviewRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	f.launcher.interfaceMode = domain.ReviewerInterfaceChat
	f.launcher.handle = "review-chat:" + review.ID
	return review
}

func TestLadoClosedChatReviewerStaysClosedWhenTheDaemonStartsAgain(t *testing.T) {
	lado := domain.LadoClientRequestID("entry-1", 1)
	for name, tc := range map[string]struct {
		clientRequestID string
		status          domain.ReviewRunStatus
		verdict         domain.ReviewVerdict
		wantRestored    bool
	}{
		"LADO worker after its verdict":   {lado, domain.ReviewRunCompleted, domain.VerdictApproved, false},
		"LADO worker with a running pass": {lado, domain.ReviewRunRunning, domain.VerdictNone, true},
		"LADO worker after a failed pass": {lado, domain.ReviewRunFailed, domain.VerdictNone, true},
		"ordinary worker after a verdict": {"", domain.ReviewRunCompleted, domain.VerdictApproved, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadoRetireFixture(t, ladoRetireWorker(tc.clientRequestID))
			seeded := f.seedChatReviewer(t, tc.status, tc.verdict)

			if err := f.eng.RecoverChatReviewers(context.Background()); err != nil {
				t.Fatalf("RecoverChatReviewers: %v", err)
			}

			after := f.reviewRow(t)
			if f.launcher.restored != tc.wantRestored {
				t.Fatalf("reviewer relaunched = %v, want %v", f.launcher.restored, tc.wantRestored)
			}
			wantHandle := ""
			if tc.wantRestored {
				wantHandle = f.launcher.handle
			}
			if after.ReviewerHandleID != wantHandle || after.AgentSessionID != seeded.AgentSessionID ||
				after.ProviderConversationID != seeded.ProviderConversationID || after.IsArchived {
				t.Fatalf("reviewer = %+v, want handle %q with its agent session and conversation kept", after, wantHandle)
			}
		})
	}
}

func TestLadoKeepsReviewerClosedOnlyWhileTheClosedReviewerHasNoPass(t *testing.T) {
	lado := domain.LadoClientRequestID("entry-1", 1)
	for name, tc := range map[string]struct {
		clientRequestID string
		close           bool
		queueAfter      bool
		want            bool
	}{
		"closed after its verdict":       {lado, true, false, true},
		"still open":                     {lado, false, false, false},
		"a pass asked for after closing": {lado, true, true, false},
		"ordinary worker":                {"", false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadoRetireFixture(t, ladoRetireWorker(tc.clientRequestID))
			f.review(t, domain.VerdictApproved)
			if tc.close {
				if closed, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID); err != nil || len(closed) != 1 {
					t.Fatalf("closing = %v, %v", closed, err)
				}
			}
			if tc.queueAfter {
				later := f.now.Add(1)
				if err := f.store.InsertReviewRun(context.Background(), domain.ReviewRun{
					ID: "queued", ReviewID: f.reviewRow(t).ID, SessionID: f.worker.ID, BatchID: "batch-queued", Harness: domain.ReviewerClaudeCode,
					TriggerSource: domain.ReviewTriggerAgent, PRURL: ladoRetirePRURL, TargetSHA: "sha2", Status: domain.ReviewRunQueued, CreatedAt: later,
				}); err != nil {
					t.Fatal(err)
				}
			}

			got, err := f.eng.LadoKeepsReviewerClosed(context.Background(), f.worker.ID)
			if err != nil || got != tc.want {
				t.Fatalf("LadoKeepsReviewerClosed = %v, %v; want %v", got, err, tc.want)
			}
		})
	}

	var none *Engine
	if got, err := none.LadoKeepsReviewerClosed(context.Background(), "mer-1"); got || err != nil {
		t.Fatalf("nil engine = %v, %v; want false", got, err)
	}
}

// A person's own Resume of the reviewer is not the worker's restore: it
// launches the closed reviewer again, with its agent session.
func TestLadoClosedReviewerStillResumesOnAPersonsRestore(t *testing.T) {
	f := newLadoRetireFixture(t, ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1)))
	f.review(t, domain.VerdictApproved)
	if closed, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID); err != nil || len(closed) != 1 {
		t.Fatalf("closing = %v, %v", closed, err)
	}

	res, err := f.eng.RestoreReviewer(context.Background(), f.worker.ID)
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !f.launcher.restored || !res.Restored || f.launcher.gotSpec.AgentSessionID != "agent-1" {
		t.Fatalf("restore = %+v relaunched=%v agent session %q, want the reviewer relaunched with agent-1", res, f.launcher.restored, f.launcher.gotSpec.AgentSessionID)
	}
	if got := f.reviewRow(t).ReviewerHandleID; got != f.launcher.handle {
		t.Fatalf("handle = %q, want %q", got, f.launcher.handle)
	}
}
