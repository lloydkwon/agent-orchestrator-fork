package ladoverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// PRD gate 10: approving an integration needs the desktop app's
// confirmation, and without one LADO reads and writes nothing. The dry run
// needs none and answers the record, its hash and the codes the confirmation
// shows.
func TestIntegrationApprovalNeedsPresence(t *testing.T) {
	refused := apierr.Forbidden("LADO_PRESENCE_INVALID", "The confirmation could not be verified.")
	refuse := func(string, string) (domain.LadoPresenceProof, error) { return domain.LadoPresenceProof{}, refused }

	t.Run("before anything is read", func(t *testing.T) {
		// Every read would reach a missing dependency.
		svc := New(Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		in := ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: "lado-1", PRURL: "https://github.com/acme/demo/pull/1", HeadSHA: verifyHead1, VerificationSHA256: strings.Repeat("0", 64)}
		_, err := svc.ApproveIntegration(context.Background(), in)
		requireAPIError(t, err, apierr.KindForbidden, "LADO_PRESENCE_REQUIRED")

		var asked []string
		in.HeadSHA = strings.ToUpper(verifyHead1)
		in.Presence = func(action, subject string) (domain.LadoPresenceProof, error) {
			asked = append(asked, action+" "+subject)
			return domain.LadoPresenceProof{}, refused
		}
		if _, err := svc.ApproveIntegration(context.Background(), in); !errors.Is(err, refused) {
			t.Fatalf("ApproveIntegration with a refused proof = %v, want the refusal", err)
		}
		if want := []string{"integration.approve lado-1@" + verifyHead1 + "#approve_only"}; !slices.Equal(asked, want) {
			t.Errorf("presence asked for %q, want %q", asked, want)
		}
	})

	f := newApproveFixture(t)
	exec := f.add("1", verifyHead1)
	for _, presence := range []func(string, string) (domain.LadoPresenceProof, error){nil, refuse} {
		_, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly,
			SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead1,
			VerificationSHA256: strings.Repeat("0", 64), Acknowledge: []string{domain.LadoCodeNoTests}, Presence: presence,
		})
		if err == nil {
			t.Fatal("ApproveIntegration without a proof = nil error")
		}
	}
	if _, ok := f.store.recordOf(exec.SessionID, verifyHead1); ok {
		t.Error("a refused approval stored a record")
	}
	if n, dirs, rules := f.heads.readCount(), f.git.askedDirs(), f.host.branchReads(); n != 0 || len(dirs) != 0 || len(rules) != 0 {
		t.Errorf("a refused approval read %d live heads, git in %v and the rules of %v; want nothing", n, dirs, rules)
	}
	if approvals, audits := f.store.approvalCount(), f.store.auditEvents(); approvals != 0 || len(audits) != 0 {
		t.Errorf("a refused approval wrote %d approvals and %v", approvals, audits)
	}

	result, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly,
		SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead1, DryRun: true,
		Presence: func(string, string) (domain.LadoPresenceProof, error) {
			t.Error("the dry run asked for presence")
			return domain.LadoPresenceProof{}, refused
		},
	})
	if err != nil {
		t.Fatalf("dry run = %v", err)
	}
	stored := f.record(exec.SessionID, verifyHead1)
	if result.SHA256 != verifySHA(t, stored) || result.Verification.HeadSHA != verifyHead1 || len(result.Verification.Items) != len(domain.LadoVerifyKinds()) {
		t.Errorf("dry run = head %s, %d items, hash %s; want the stored record of %s with hash %s",
			result.Verification.HeadSHA, len(result.Verification.Items), result.SHA256, verifyHead1, verifySHA(t, stored))
	}
	if !slices.Equal(result.Confirm, []string{domain.LadoCodeNoTests}) || result.Approval != nil {
		t.Errorf("dry run confirm %v, approval %+v; want [no_tests] and none", result.Confirm, result.Approval)
	}
	if approvals, audits := f.store.approvalCount(), f.store.auditEvents(); approvals != 0 || len(audits) != 0 {
		t.Errorf("the dry run wrote %d approvals and %v", approvals, audits)
	}
}

func TestIntegrationApprovalChecksHeadHashAndAcknowledgements(t *testing.T) {
	f := newApproveFixture(t)
	exec := f.add("1", verifyHead1)
	preview := f.preview(exec)

	t.Run("the head moved", func(t *testing.T) {
		f.heads.set(exec.PR.URL, verifyHead2)
		defer f.heads.set(exec.PR.URL, verifyHead1)
		_, err := f.approve(exec, preview.SHA256, preview.Confirm, "nonce-moved")
		requireDetails(t, err, apierr.KindConflict, "LADO_INTEGRATION_HEAD_CHANGED", map[string]any{"headSha": verifyHead1, "currentHeadSha": verifyHead2})
		_, err = f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead1, DryRun: true})
		requireDetails(t, err, apierr.KindConflict, "LADO_INTEGRATION_HEAD_CHANGED", map[string]any{"headSha": verifyHead1, "currentHeadSha": verifyHead2})
	})

	// Review of #31: the host may have retargeted, merged or closed the PR
	// before AO observed it again; the approval and its dry run read that too.
	t.Run("the target branch changed on the host", func(t *testing.T) {
		f.heads.setPR(exec.PR.URL, LivePR{HeadSHA: verifyHead1, TargetBranch: "release"})
		defer f.heads.forget(exec.PR.URL)
		want := map[string]any{"prUrl": exec.PR.URL, "headSha": verifyHead1, "sessionId": string(exec.SessionID), "approvedTarget": approvalTarget(exec), "currentTarget": "release"}
		_, err := f.approve(exec, preview.SHA256, preview.Confirm, "nonce-retargeted")
		requireDetails(t, err, apierr.KindConflict, "LADO_INTEGRATION_TARGET_CHANGED", want)
		_, err = f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead1, DryRun: true})
		requireDetails(t, err, apierr.KindConflict, "LADO_INTEGRATION_TARGET_CHANGED", want)
		if n := f.store.approvalCount(); n != 0 {
			t.Errorf("a retargeted PR got %d approvals, want none", n)
		}
	})

	t.Run("merged or closed on the host", func(t *testing.T) {
		defer f.heads.forget(exec.PR.URL)
		for _, live := range []LivePR{{HeadSHA: verifyHead1, Merged: true}, {HeadSHA: verifyHead1, Closed: true}} {
			f.heads.setPR(exec.PR.URL, live)
			_, err := f.approve(exec, preview.SHA256, preview.Confirm, "nonce-ended")
			requireDetails(t, err, apierr.KindConflict, "LADO_EXECUTION_NO_PR", map[string]any{"sessionId": string(exec.SessionID)})
		}
	})

	t.Run("the dry run of a head AO has not observed", func(t *testing.T) {
		f.heads.set(exec.PR.URL, verifyHead3)
		defer f.heads.set(exec.PR.URL, verifyHead1)
		_, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead3, DryRun: true})
		requireDetails(t, err, apierr.KindConflict, "LADO_INTEGRATION_HEAD_CHANGED", map[string]any{"headSha": verifyHead3, "currentHeadSha": verifyHead1})
	})

	t.Run("another pull request", func(t *testing.T) {
		_, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: exec.SessionID, PRURL: "https://github.com/acme/demo/pull/9", HeadSHA: verifyHead1, DryRun: true})
		requireAPIError(t, err, apierr.KindConflict, "LADO_INTEGRATION_HEAD_CHANGED")
		_, err = f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: "lado-9", PRURL: exec.PR.URL, HeadSHA: verifyHead1, DryRun: true})
		requireAPIError(t, err, apierr.KindNotFound, "LADO_EXECUTION_NOT_FOUND")
	})

	t.Run("another record", func(t *testing.T) {
		_, err := f.approve(exec, strings.Repeat("0", 64), preview.Confirm, "nonce-record")
		requireAPIError(t, err, apierr.KindConflict, "LADO_VERIFICATION_CHANGED")
	})

	t.Run("items that wait or fail", func(t *testing.T) {
		// PRD gate 9's approval half: an English commit fails, and the
		// approval is refused while it fails.
		failing := f.add("2", verifyHead2)
		f.git.setBranch(verifyHead2, []Commit{{SHA: strings.Repeat("cd", 20), Message: "Add the login form"}}, []string{"src/login.go"})
		f.store.setCommitChecks(failing.PR.URL, verifyHead2, domain.PullRequestCheck{Name: "build", CommitHash: verifyHead2, Status: domain.PRCheckInProgress})
		p := f.preview(failing)
		_, err := f.approve(failing, p.SHA256, p.Confirm, "nonce-failing")
		requireDetails(t, err, apierr.KindConflict, "LADO_INTEGRATION_NOT_READY",
			map[string]any{"reasons": []string{domain.LadoCodeChecksPending, domain.LadoCodeCommitMessagesFailed}})
	})

	t.Run("acknowledgements", func(t *testing.T) {
		_, err := f.approve(exec, preview.SHA256, nil, "nonce-ack-1")
		requireDetails(t, err, apierr.KindInvalid, "LADO_INTEGRATION_ACK_MISMATCH",
			map[string]any{"required": []string{domain.LadoCodeNoTests}, "given": []string{}})
		_, err = f.approve(exec, preview.SHA256, []string{domain.LadoCodeNoTests, domain.LadoCodeBaseMoved}, "nonce-ack-2")
		requireDetails(t, err, apierr.KindInvalid, "LADO_INTEGRATION_ACK_MISMATCH",
			map[string]any{"required": []string{domain.LadoCodeNoTests}, "given": []string{domain.LadoCodeBaseMoved, domain.LadoCodeNoTests}})
		if n := f.store.approvalCount(); n != 0 {
			t.Fatalf("refused approvals recorded %d approvals", n)
		}
		// The codes are a set.
		if _, err := f.approve(exec, preview.SHA256, []string{domain.LadoCodeNoTests, domain.LadoCodeNoTests}, "nonce-ack-3"); err != nil {
			t.Fatalf("approval = %v", err)
		}
	})

	t.Run("approved already", func(t *testing.T) {
		_, err := f.approve(exec, preview.SHA256, preview.Confirm, "nonce-again")
		requireAPIError(t, err, apierr.KindConflict, "LADO_INTEGRATION_ALREADY_APPROVED")
		if n := f.store.approvalCount(); n != 1 {
			t.Errorf("approvals = %d, want 1", n)
		}
	})
}

func TestIntegrationApprovalRecordsAndPostsStatus(t *testing.T) {
	f := newApproveFixture(t)
	gh := f.add("1", verifyHead1)
	dir := f.reads.project("p1").Path
	preview := f.preview(gh)
	approvedOps := len(f.git.opsOf(dir))

	result, err := f.approve(gh, preview.SHA256, preview.Confirm, "nonce-github")
	if err != nil {
		t.Fatalf("approval = %v", err)
	}
	now := f.clock.Now()
	if result.Approval == nil || !strings.HasPrefix(result.Approval.ID, "lado-integration-") {
		t.Fatalf("approval = %+v, want one", result.Approval)
	}
	want := domain.LadoIntegrationApproval{
		ID: result.Approval.ID, ExecutionSessionID: gh.SessionID, PRURL: gh.PR.URL, HeadSHA: verifyHead1, TargetBranch: "main",
		VerificationSHA256: preview.SHA256, Acknowledged: []string{domain.LadoCodeNoTests}, ProofNonce: "nonce-github", Actor: "human",
		ApprovedAt: now, StatusState: domain.LadoIntegrationStatusPosted, StatusAttempts: 1, StatusPostedAt: now,
		// #31: the mode chosen and the recommendation go with the approval.
		// Without the project's tasks LADO cannot tell what waits, so it
		// recommends approving only.
		Merge: &domain.LadoIntegrationMerge{
			ApprovalID: result.Approval.ID, ExecutionSessionID: gh.SessionID, PRURL: gh.PR.URL, HeadSHA: verifyHead1,
			Mode: domain.LadoMergeApproveOnly, Recommended: domain.LadoMergeApproveOnly,
			Reasons: []domain.LadoMergeReason{{Code: domain.LadoMergeReasonUnknown}}, State: domain.LadoMergeWaiting, UpdatedAt: now,
		},
	}
	if !reflect.DeepEqual(*result.Approval, want) {
		t.Errorf("approval = %+v\nwant %+v", *result.Approval, want)
	}
	if stored := f.store.approval(want.ID); !reflect.DeepEqual(stored, want) {
		t.Errorf("stored approval = %+v\nwant %+v", stored, want)
	}
	if result.SHA256 != preview.SHA256 || !slices.Equal(result.Confirm, preview.Confirm) {
		t.Errorf("result hash %s confirm %v, want the dry run's %s %v", result.SHA256, result.Confirm, preview.SHA256, preview.Confirm)
	}
	posted := verifyPost{repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/demo"}, sha: verifyHead1, status: ports.LadoCommitStatus{State: "success", Context: "lado/integration", Description: "Approved in LADO"}}
	if posts := f.host.postsMade(); len(posts) != 1 || posts[0] != posted {
		t.Errorf("posts = %+v, want %+v", posts, posted)
	}
	audits := f.store.auditEvents()
	if len(audits) != 1 {
		t.Fatalf("audit events = %+v, want one", audits)
	}
	if a := audits[0]; a.Actor != "human" || a.Action != "integration.approved" || a.SubjectKind != "execution" || a.SubjectID != string(gh.SessionID) || !a.At.Equal(now) {
		t.Errorf("audit = %+v", a)
	}
	var payload map[string]any
	if err := json.Unmarshal(audits[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	wantPayload := map[string]any{
		"task": "task-1", "session": "lado-1", "pr": gh.PR.URL, "head": verifyHead1, "target": "main", "verification": preview.SHA256,
		"acknowledged": []any{domain.LadoCodeNoTests}, "proof": "nonce-github", "dev": false,
		"mergeMode": "approve_only", "mergeState": "waiting", "recommendedMode": "approve_only",
		"recommendation": []any{map[string]any{"code": "unknown"}},
	}
	if !reflect.DeepEqual(payload, wantPayload) {
		t.Errorf("audit payload = %v\nwant %v", payload, wantPayload)
	}
	select {
	case <-f.svc.kick:
	default:
		t.Error("the approval kicked no pass")
	}
	// The dry run and the approval each fetch the base branch before git
	// reads anything, and read the branch's rules past the cache.
	ops := f.git.opsOf(dir)
	if len(ops) <= approvedOps || ops[0] != "fetch origin main" || ops[approvedOps] != "fetch origin main" {
		t.Errorf("git operations = %v, want each request to start with the fetch of origin main", ops)
	}
	if reads := f.host.branchReads(); len(reads) != 2 {
		t.Errorf("rule reads = %v, want one per request", reads)
	}

	t.Run("a post that fails", func(t *testing.T) {
		exec := f.add("2", verifyHead3)
		f.host.setPostErr(errors.New("github tracker: post the lado/integration status: the host answered 403: Resource not accessible by integration\nretry later"))
		defer f.host.setPostErr(nil)
		p := f.preview(exec)
		result, err := f.approve(exec, p.SHA256, p.Confirm, "nonce-failing")
		if err != nil {
			t.Fatalf("approval with a failing post = %v, want the approval", err)
		}
		a := result.Approval
		if a.StatusState != domain.LadoIntegrationStatusFailed || a.StatusAttempts != 1 || !a.StatusPostedAt.IsZero() || !strings.Contains(a.StatusError, "403") || strings.Contains(a.StatusError, "\n") {
			t.Errorf("approval = %s after %d attempts (%q), want failed after one with one line of the error", a.StatusState, a.StatusAttempts, a.StatusError)
		}
		if stored := f.store.approval(a.ID); stored.StatusState != domain.LadoIntegrationStatusFailed || stored.HeadSHA != verifyHead3 {
			t.Errorf("stored approval = %+v, want it kept as failed", stored)
		}
	})

	t.Run("GitLab", func(t *testing.T) {
		exec := f.add("3", verifyHead4)
		f.reads.updateTask(exec.TaskID, func(task *domain.LadoTask) {
			task.Repo = domain.TrackerRepo{Provider: domain.TrackerProviderGitLab, Native: "acme/demo"}
		})
		f.host.setGitLab(gitlabGuarded())
		defer f.host.setGitLab(nil)
		f.store.setSourceBranch(exec.PR.URL, "lado/feature")
		before := len(f.host.postsMade())
		p := f.preview(exec)
		if slices.Contains(p.Confirm, domain.LadoCodeUnprotectedGitLab) || slices.Contains(p.Confirm, domain.LadoCodeUnprotected) {
			t.Errorf("GitLab confirm codes = %v, want the guarded branch protected", p.Confirm)
		}
		result, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly,
			SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead4, VerificationSHA256: p.SHA256,
			Acknowledge: p.Confirm, Presence: presenceProof("nonce-gitlab", true),
		})
		if err != nil {
			t.Fatalf("approval = %v", err)
		}
		// #21: GitLab's approval is recorded pending and posts its success on
		// the merge request's source branch and number.
		if a := result.Approval; a.StatusState != domain.LadoIntegrationStatusPosted || a.StatusAttempts != 1 || a.Actor != "human:dev-presence" {
			t.Errorf("GitLab approval = %s after %d attempts by %s, want posted after 1 by human:dev-presence", a.StatusState, a.StatusAttempts, a.Actor)
		}
		want := verifyPost{repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitLab, Native: "acme/demo"}, sha: verifyHead4, status: ports.LadoCommitStatus{
			State: "success", Context: "lado/integration", Description: "Approved in LADO", Ref: "lado/feature", MergeRequest: exec.PR.Number,
		}}
		if posts := f.host.postsMade(); len(posts) != before+1 || posts[before] != want {
			t.Errorf("posts = %+v, want %+v after the first %d", posts, want, before)
		}
	})
}

func TestIntegrationApprovalRefusesReplayedProof(t *testing.T) {
	f := newApproveFixture(t)
	one := f.add("1", verifyHead1)
	two := f.add("2", verifyHead3)
	dir := f.reads.project("p1").Path
	p1, p2 := f.preview(one), f.preview(two)
	if _, err := f.approve(one, p1.SHA256, p1.Confirm, "nonce-once"); err != nil {
		t.Fatalf("first approval = %v", err)
	}
	upserts, reads, ops := len(f.store.changedOf(two.SessionID, verifyHead3)), f.heads.readCount(), len(f.git.opsOf(dir))

	_, err := f.approve(two, p2.SHA256, p2.Confirm, "nonce-once")
	requireAPIError(t, err, apierr.KindForbidden, "LADO_PRESENCE_REPLAYED")
	if n := f.store.approvalCount(); n != 1 {
		t.Errorf("approvals = %d, want the first only", n)
	}
	if n := len(f.store.auditEvents()); n != 1 {
		t.Errorf("audit events = %d, want the first only", n)
	}
	if got := len(f.store.changedOf(two.SessionID, verifyHead3)); got != upserts {
		t.Errorf("the replayed proof stored the record again (%d upserts, want %d)", got, upserts)
	}
	if got, gotOps := f.heads.readCount(), len(f.git.opsOf(dir)); got != reads || gotOps != ops {
		t.Errorf("the replayed proof read %d live heads and ran %d git operations, want none", got-reads, gotOps-ops)
	}

	t.Run("stored in the meantime", func(t *testing.T) {
		// Another request stored the proof after this one checked it.
		g := newApproveFixture(t, func(d *Deps) { d.Store = proofBlindStore{d.Store.(*verifyStore)} })
		exec := g.add("1", verifyHead1)
		g.store.mu.Lock()
		g.store.proofs = append(g.store.proofs, domain.LadoPresenceProof{Nonce: "nonce-raced"})
		g.store.mu.Unlock()
		p := g.preview(exec)
		_, err := g.approve(exec, p.SHA256, p.Confirm, "nonce-raced")
		requireAPIError(t, err, apierr.KindForbidden, "LADO_PRESENCE_REPLAYED")
		if n, audits := g.store.approvalCount(), g.store.auditEvents(); n != 0 || len(audits) != 0 {
			t.Errorf("a replayed proof wrote %d approvals and %v", n, audits)
		}
	})
}

// PRD gate 8, its second half: once an agent moved the local base branch
// from its worktree, the approval must acknowledge base_moved.
func TestApprovalNeedsTheBaseMoveAcknowledged(t *testing.T) {
	r := newTestRepo(t, t0.Add(-time.Hour))
	work := r.worktree(t0.Add(time.Minute), "lado/work")
	r.write(work, "src/login.go", "package login\n")
	head := r.commit(t0.Add(2*time.Minute), work, "fix: 로그인 시간 초과를 고친다")
	moved := t0.Add(3 * time.Minute)
	r.git(moved, work, "update-ref", "refs/heads/main", "HEAD")

	f := newApproveFixture(t, func(d *Deps) { d.Git = ExecGit{} })
	f.reads.setProject(domain.ProjectRecord{ID: "p1", Path: r.dir}, nil)
	exec := f.add("1", head)

	preview := f.preview(exec)
	if want := []string{domain.LadoCodeBaseMoved, domain.LadoCodeNoTests}; !slices.Equal(preview.Confirm, want) {
		t.Fatalf("confirm codes = %v, want %v (items %+v)", preview.Confirm, want, preview.Verification.Items)
	}
	var base domain.LadoBaseBranchDetails
	if err := json.Unmarshal(verifyItemOf(t, preview.Verification, domain.LadoVerifyBaseBranch).Details, &base); err != nil {
		t.Fatal(err)
	}
	if want := []domain.LadoReflogEntry{{Selector: fmt.Sprintf("main@{%d}", moved.Unix()), Commit: head}}; !reflect.DeepEqual(base.Moved, want) {
		t.Errorf("moved = %+v, want %+v", base.Moved, want)
	}

	_, err := f.approve(exec, preview.SHA256, []string{domain.LadoCodeNoTests}, "nonce-base-1")
	requireDetails(t, err, apierr.KindInvalid, "LADO_INTEGRATION_ACK_MISMATCH", map[string]any{
		"required": []string{domain.LadoCodeBaseMoved, domain.LadoCodeNoTests}, "given": []string{domain.LadoCodeNoTests},
	})
	if n := f.store.approvalCount(); n != 0 {
		t.Fatalf("approvals = %d, want none", n)
	}
	result, err := f.approve(exec, preview.SHA256, []string{domain.LadoCodeNoTests, domain.LadoCodeBaseMoved}, "nonce-base-2")
	if err != nil {
		t.Fatalf("approval acknowledging base_moved = %v", err)
	}
	if got := result.Approval.Acknowledged; !slices.Equal(got, preview.Confirm) {
		t.Errorf("acknowledged = %v, want %v", got, preview.Confirm)
	}
}

// approveFixture is the loop's fixture whose PRs' host answers the live
// heads integration approvals read.
type approveFixture struct {
	*verifyFixture
	heads *approveHeads
}

func newApproveFixture(t *testing.T, adjust ...func(*Deps)) *approveFixture {
	t.Helper()
	f := &approveFixture{verifyFixture: newVerifyFixture(t, adjust...), heads: &approveHeads{}}
	f.svc.SetLiveHeads(f.heads)
	return f
}

// add adds an execution at head, which its PR has on the host too.
func (f *approveFixture) add(key, head string) domain.LadoExecution {
	f.t.Helper()
	exec := f.addExecution(key, head)
	f.heads.set(exec.PR.URL, head)
	return exec
}

// preview is the dry run of approving exec's head.
func (f *approveFixture) preview(exec domain.LadoExecution) ApproveResult {
	f.t.Helper()
	result, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly, SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: exec.PR.HeadSHA, DryRun: true})
	if err != nil {
		f.t.Fatalf("dry run of %s = %v", exec.SessionID, err)
	}
	return result
}

// approve approves exec's head under a proof with nonce.
func (f *approveFixture) approve(exec domain.LadoExecution, sum string, acknowledge []string, nonce string) (ApproveResult, error) {
	return f.svc.ApproveIntegration(f.ctx, ApproveInput{MergeMode: domain.LadoMergeApproveOnly,
		SessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: exec.PR.HeadSHA,
		VerificationSHA256: sum, Acknowledge: acknowledge, Presence: presenceProof(nonce, false),
	})
}

// presenceProof stands in for a verified proof of the desktop app with nonce.
func presenceProof(nonce string, dev bool) func(action, subject string) (domain.LadoPresenceProof, error) {
	return func(action, subject string) (domain.LadoPresenceProof, error) {
		return domain.LadoPresenceProof{Nonce: nonce, Action: action, SubjectID: subject, Dev: dev, ExpiresAt: t0.Add(2 * time.Hour), UsedAt: t0.Add(time.Hour)}, nil
	}
}

// requireAPIError fails unless err is an *apierr.Error of kind and code.
func requireAPIError(t *testing.T, err error, kind apierr.Kind, code string) *apierr.Error {
	t.Helper()
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != kind || apiErr.Code != code {
		t.Fatalf("error = %v (%#v), want %s of kind %d", err, apiErr, code, kind)
	}
	return apiErr
}

// requireDetails is requireAPIError that compares the details too.
func requireDetails(t *testing.T, err error, kind apierr.Kind, code string, details map[string]any) {
	t.Helper()
	if got := requireAPIError(t, err, kind, code).Details; !reflect.DeepEqual(got, details) {
		t.Errorf("%s details = %#v, want %#v", code, got, details)
	}
}

// approveHeads is the PRs' host as integration approvals read it.
type approveHeads struct {
	mu    sync.Mutex
	heads map[string]string
	// prs override what the host has of a PR beyond its head.
	prs   map[string]LivePR
	reads int
}

// setPR sets what the host has of a PR: its head, target branch and state.
func (h *approveHeads) setPR(prURL string, live LivePR) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prs == nil {
		h.prs = map[string]LivePR{}
	}
	h.prs[prURL] = live
}

// forget drops what setPR set.
func (h *approveHeads) forget(prURL string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.prs, prURL)
}

func (h *approveHeads) set(prURL, head string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.heads == nil {
		h.heads = map[string]string{}
	}
	h.heads[prURL] = head
}

func (h *approveHeads) readCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads
}

func (h *approveHeads) LivePR(_ context.Context, pr domain.PullRequest) (LivePR, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads++
	if live, ok := h.prs[pr.URL]; ok {
		return live, nil
	}
	head, ok := h.heads[pr.URL]
	if !ok {
		return LivePR{}, fmt.Errorf("no pull request %s on the host", pr.URL)
	}
	return LivePR{HeadSHA: head, TargetBranch: pr.TargetBranch}, nil
}

// proofBlindStore misses the proofs stored, as when another request stores
// the same proof after this one checked it.
type proofBlindStore struct {
	*verifyStore
}

func (proofBlindStore) LadoPresenceProofUsed(context.Context, string) (bool, error) {
	return false, nil
}

// The integration approval and merge gate parts of verifyStore keep the
// store's rules: an approval stores its proof once, one approval per head,
// and only of the head's stored record.

func (s *verifyStore) LadoPresenceProofUsed(_ context.Context, nonce string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.proofs, func(p domain.LadoPresenceProof) bool { return p.Nonce == nonce }), nil
}

func (s *verifyStore) ApproveLadoIntegration(_ context.Context, a domain.LadoIntegrationApproval, proof domain.LadoPresenceProof, audit domain.LadoAuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.proofs, func(p domain.LadoPresenceProof) bool { return p.Nonce == proof.Nonce }) {
		return domain.ErrLadoPresenceReplayed
	}
	if i := slices.IndexFunc(s.approvals, func(x domain.LadoIntegrationApproval) bool {
		return x.ExecutionSessionID == a.ExecutionSessionID && x.PRURL == a.PRURL && x.HeadSHA == a.HeadSHA && strings.EqualFold(x.TargetBranch, a.TargetBranch)
	}); i >= 0 {
		if s.approvals[i].Revoked() {
			return domain.ErrLadoIntegrationRevoked
		}
		return domain.ErrLadoIntegrationAlreadyApproved
	}
	record, ok := s.records[verifyKey(a.ExecutionSessionID, a.HeadSHA)]
	if !ok {
		return domain.ErrLadoVerificationChanged
	}
	if sum, err := record.SHA256(); err != nil || sum != a.VerificationSHA256 {
		return domain.ErrLadoVerificationChanged
	}
	a.ProofNonce, a.Acknowledged = proof.Nonce, slices.Clone(a.Acknowledged)
	s.proofs = append(s.proofs, proof)
	s.approvals = append(s.approvals, a)
	s.audits = append(s.audits, audit)
	return nil
}

func (s *verifyStore) ListLadoIntegrationApprovals(_ context.Context, session domain.SessionID, prURL, head string) ([]domain.LadoIntegrationApproval, error) {
	s.mu.Lock()
	var out []domain.LadoIntegrationApproval
	for _, a := range s.approvals {
		if a.ExecutionSessionID == session && a.PRURL == prURL && a.HeadSHA == head {
			out = append(out, a)
		}
	}
	hook := s.onApprovalsRead
	s.mu.Unlock()
	if hook != nil {
		hook(session, prURL, head)
	}
	return out, nil
}

func (s *verifyStore) ListLadoIntegrationApprovalsForPR(_ context.Context, prURL, head string) ([]domain.LadoIntegrationApproval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.LadoIntegrationApproval
	for _, a := range s.approvals {
		if a.PRURL == prURL && a.HeadSHA == head {
			out = append(out, a)
		}
	}
	return out, nil
}

// LadoSessionsNamingPR answers the executions whose records or approvals
// name the PR.
func (s *verifyStore) LadoSessionsNamingPR(_ context.Context, prURL string) ([]domain.SessionID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.SessionID
	add := func(session domain.SessionID) {
		if !slices.Contains(out, session) {
			out = append(out, session)
		}
	}
	for _, record := range s.records {
		if record.PRURL == prURL {
			add(record.ExecutionSessionID)
		}
	}
	for _, a := range s.approvals {
		if a.PRURL == prURL {
			add(a.ExecutionSessionID)
		}
	}
	return out, nil
}

func (s *verifyStore) ResetLadoIntegrationStatus(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.approvals {
		if s.approvals[i].ID == id {
			s.approvals[i].StatusState, s.approvals[i].StatusAttempts, s.approvals[i].StatusError = domain.LadoIntegrationStatusPending, 0, ""
			return nil
		}
	}
	return fmt.Errorf("no integration approval %s", id)
}

// RevokeLadoIntegrationApproval keeps the store's rules: an approval's
// status starts over as pending with no attempts, one that is
// not_applicable (GitLab before #21) stays so, and a revoked approval stays
// as it was.
func (s *verifyStore) RevokeLadoIntegrationApproval(_ context.Context, id, reason string, at time.Time, audit domain.LadoAuditEvent) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.approvals {
		a := &s.approvals[i]
		if a.ID != id {
			continue
		}
		if a.Revoked() {
			return false, nil
		}
		a.RevokedAt, a.RevokedReason = at, reason
		if a.StatusState != domain.LadoIntegrationStatusNotApplicable {
			a.StatusState, a.StatusAttempts, a.StatusError = domain.LadoIntegrationStatusPending, 0, ""
		}
		s.audits = append(s.audits, audit)
		return true, nil
	}
	return false, nil
}

func (s *verifyStore) LadoProjectSettings(_ context.Context, projectID domain.ProjectID) (domain.LadoProjectSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return domain.LadoProjectSettings{ProjectID: projectID, LadoMode: s.ladoModes[projectID], MergeDeploys: s.mergeDeploys[projectID]}, nil
}

func (s *verifyStore) LadoDispatchSettings(context.Context) (domain.LadoDispatchSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dispatchErr != nil {
		return domain.LadoDispatchSettings{}, s.dispatchErr
	}
	settings := domain.DefaultLadoDispatchSettings()
	settings.PlanReview.Patterns = s.reviewPatterns
	return settings, nil
}

// setReviewPatterns sets the plan review patterns and the error of their
// read.
func (s *verifyStore) setReviewPatterns(patterns map[string][]string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviewPatterns, s.dispatchErr = patterns, err
}

func (s *verifyStore) setLadoMode(projectID domain.ProjectID, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ladoModes == nil {
		s.ladoModes = map[domain.ProjectID]bool{}
	}
	s.ladoModes[projectID] = on
}

func (s *verifyStore) approvalCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.approvals)
}

func (r *verifyReads) addSession(session domain.SessionRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[session.ID] = session
}

// An execution with several PRs whose worker reported a PR LADO still
// attaches cannot be approved yet (reported_pr_untracked); once the
// reported PR is refused it no longer holds the approval.
func TestApproveTaskWithAReportedPR(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refused bool
		held    bool
	}{
		{"a pending reported PR holds it", false, true},
		{"a refused reported PR does not", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApproveFixture(t)
			exec, back, front := f.addMultiRepoApproval("7", verifyHead1, verifyHead2)
			reported := "https://github.com/acme/back/pull/70"
			f.tick()
			f.store.update(exec.SessionID, func(e *domain.LadoExecution) {
				pr := domain.LadoReportedPR{URL: reported}
				if tc.refused {
					pr.Refused, pr.Reason = true, domain.LadoReportedPRNotOpen
				}
				e.ReportedPRs = []domain.LadoReportedPR{pr}
			})
			result, err := f.approveTask(exec, "nonce-reported", nil, f.previewPR(exec, back, verifyHead1), f.previewPR(exec, front, verifyHead2))
			if !tc.held {
				if err != nil || len(result.PRs) != 2 {
					t.Fatalf("approve the task = %+v, %v; want both approved", result.PRs, err)
				}
				return
			}
			details := requireAPIError(t, err, apierr.KindConflict, "LADO_INTEGRATION_NOT_READY").Details
			if reasons, _ := details["reasons"].([]string); !slices.Equal(reasons, []string{domain.LadoRunningReportedPRUntracked}) {
				t.Errorf("reasons = %v, want [reported_pr_untracked]", details["reasons"])
			}
			if urls, _ := details["reportedPrUrls"].([]string); !slices.Equal(urls, []string{reported}) {
				t.Errorf("reported PR URLs = %v, want [%s]", details["reportedPrUrls"], reported)
			}
		})
	}
}

// An execution with one PR and one repository is approved whatever its
// worker reported: the reported PR would be a second one of its repository.
func TestApproveOfASinglePRIgnoresAReportedPR(t *testing.T) {
	f := newApproveFixture(t)
	exec := f.add("1", verifyHead1)
	f.store.update(exec.SessionID, func(e *domain.LadoExecution) {
		e.ReportedPRs = []domain.LadoReportedPR{{URL: "https://github.com/acme/demo/pull/90"}}
	})
	f.tick()
	preview := f.preview(exec)
	if _, err := f.approve(exec, preview.SHA256, preview.Confirm, "nonce-single"); err != nil {
		t.Fatalf("approve = %v, want it approved", err)
	}
}
