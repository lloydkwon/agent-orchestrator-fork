package ladoverify

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// fakeProjectTasks lists a project's tasks as the store does, with their
// executions.
type fakeProjectTasks struct {
	mu    sync.Mutex
	tasks []domain.LadoTask
	err   error
}

func (p *fakeProjectTasks) ListLadoTasks(_ context.Context, projectID domain.ProjectID, _ bool) ([]domain.LadoTask, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []domain.LadoTask
	for _, task := range p.tasks {
		if task.ProjectID == projectID {
			out = append(out, task)
		}
	}
	return out, p.err
}

func (p *fakeProjectTasks) add(task domain.LadoTask) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tasks = append(p.tasks, task)
}

// recommendFixture is an approve fixture whose project's tasks LADO can
// list: the task approved (key 1, created at t0) and, as each test adds
// them, others.
type recommendFixture struct {
	*approveFixture
	tasks *fakeProjectTasks
	self  domain.LadoExecution
}

func newRecommendFixture(t *testing.T) *recommendFixture {
	t.Helper()
	tasks := &fakeProjectTasks{}
	f := &recommendFixture{approveFixture: newApproveFixture(t, func(d *Deps) { d.ProjectTasks = tasks }), tasks: tasks}
	f.self = f.add("1", verifyHead1)
	f.reads.updateTask(f.self.TaskID, func(task *domain.LadoTask) { task.CreatedAt = t0 })
	f.tasks.add(f.taskOf(f.self, t0))
	return f
}

// other adds another task of the project with an open PR at head, created
// at created, its integration as given.
func (f *recommendFixture) other(key, head string, created time.Time, integration domain.LadoExecutionIntegration) domain.LadoExecution {
	f.t.Helper()
	exec := f.add(key, head)
	exec.Integration = integration
	f.reads.updateTask(exec.TaskID, func(task *domain.LadoTask) { task.CreatedAt = created })
	f.tasks.add(f.taskOf(exec, created))
	return exec
}

func (f *recommendFixture) taskOf(exec domain.LadoExecution, created time.Time) domain.LadoTask {
	return domain.LadoTask{
		ID: exec.TaskID, ProjectID: "p1", IssueRef: domain.IssueID("github:acme/demo#" + exec.PR.URL[len("https://github.com/acme/demo/pull/"):]),
		CreatedAt: created, Execution: exec, Plan: domain.LadoTaskPlan{Approval: domain.LadoPlanApproval{ID: exec.PlanApprovalID}},
	}
}

func (f *recommendFixture) recommendation() domain.LadoMergeRecommendation {
	f.t.Helper()
	return f.preview(f.self).Recommendation
}

func TestRecommendationWithNothingAgainstMergesNow(t *testing.T) {
	f := newRecommendFixture(t)
	// A later task changing the same paths does not hold this one back.
	f.other("2", verifyHead2, t0.Add(time.Hour), domain.LadoExecutionIntegration{})
	if got := f.recommendation(); got.Mode != domain.LadoMergeNow || len(got.Reasons) != 0 || got.Fixed {
		t.Fatalf("recommendation = %+v, want merge now without reasons", got)
	}
}

func TestRecommendationApprovesOnlyBehindAnEarlierOverlappingTask(t *testing.T) {
	f := newRecommendFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	got := f.recommendation()
	want := domain.LadoMergeRecommendation{Mode: domain.LadoMergeApproveOnly, Reasons: []domain.LadoMergeReason{{
		Code: domain.LadoMergeReasonEarlierOverlap, TaskID: earlier.TaskID, Issue: 26, PRURL: earlier.PR.URL, PRNumber: 26, Paths: []string{"src/login.go"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("recommendation = %+v\nwant %+v", got, want)
	}
	if line := domain.LadoMergeReasonLine(got.Reasons[0]); line != "#26 이 먼저 병합돼야 합니다 — 같은 경로를 고치는 앞선 작업이 아직 병합되지 않음" {
		t.Fatalf("line = %q", line)
	}
}

func TestRecommendationIgnoresAnEarlierTaskOnOtherPaths(t *testing.T) {
	f := newRecommendFixture(t)
	f.git.setBranch(verifyHead2, []Commit{verifyKoreanCommit}, []string{"docs/guide.md"})
	f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	if got := f.recommendation(); got.Mode != domain.LadoMergeNow || len(got.Reasons) != 0 {
		t.Fatalf("recommendation = %+v, want merge now", got)
	}
}

func TestRecommendationApprovesOnlyWhenMergeDeploys(t *testing.T) {
	f := newRecommendFixture(t)
	f.store.mu.Lock()
	f.store.mergeDeploys = map[domain.ProjectID]bool{"p1": true}
	f.store.mu.Unlock()
	got := f.recommendation()
	if got.Mode != domain.LadoMergeApproveOnly || len(got.Reasons) != 1 || got.Reasons[0].Code != domain.LadoMergeReasonMergeDeploys {
		t.Fatalf("recommendation = %+v, want approve only for merge_deploys", got)
	}
}

func TestRecommendationApprovesOnlyWhileAnotherApprovalWaits(t *testing.T) {
	f := newRecommendFixture(t)
	// A later task, so only its waiting approval speaks against merging now.
	waiting := f.other("27", verifyHead2, t0.Add(time.Hour), domain.LadoExecutionIntegration{
		HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted, MergeMode: domain.LadoMergeApproveOnly, MergeState: domain.LadoMergeWaiting,
	})
	got := f.recommendation()
	want := []domain.LadoMergeReason{{Code: domain.LadoMergeReasonApprovedWaiting, TaskID: waiting.TaskID, Issue: 27, PRURL: waiting.PR.URL, PRNumber: 27}}
	if got.Mode != domain.LadoMergeApproveOnly || !reflect.DeepEqual(got.Reasons, want) {
		t.Fatalf("recommendation = %+v, want approve only behind the waiting approval", got)
	}
	// One LADO merges itself does not wait for anyone.
	f.tasks.mu.Lock()
	f.tasks.tasks[1].Execution.Integration.MergeMode, f.tasks.tasks[1].Execution.Integration.MergeState = domain.LadoMergeNow, domain.LadoMergeQueued
	f.tasks.mu.Unlock()
	if got := f.recommendation(); got.Mode != domain.LadoMergeNow {
		t.Fatalf("recommendation = %+v, want merge now beside a queued merge", got)
	}
}

func TestRecommendationApprovesOnlyWhenTasksCannotBeRead(t *testing.T) {
	f := newRecommendFixture(t)
	f.tasks.mu.Lock()
	f.tasks.err = context.DeadlineExceeded
	f.tasks.mu.Unlock()
	if got := f.recommendation(); got.Mode != domain.LadoMergeApproveOnly || len(got.Reasons) != 1 || got.Reasons[0].Code != domain.LadoMergeReasonUnknown {
		t.Fatalf("recommendation = %+v, want approve only as unknown", got)
	}
}

// The developer may choose against the recommendation: the approval keeps
// the choice, the recommendation and its reasons, and the proof covers the
// choice.
func TestApprovalAgainstTheRecommendationKeepsBoth(t *testing.T) {
	f := newRecommendFixture(t)
	f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	preview := f.preview(f.self)
	var subject string
	result, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{
		SessionID: f.self.SessionID, PRURL: f.self.PR.URL, HeadSHA: f.self.PR.HeadSHA, MergeMode: domain.LadoMergeNow,
		VerificationSHA256: preview.SHA256, Acknowledge: preview.Confirm,
		Presence: func(action, s string) (domain.LadoPresenceProof, error) {
			subject = s
			return presenceProof("nonce-against", false)(action, s)
		},
	})
	if err != nil {
		t.Fatalf("approval against the recommendation = %v", err)
	}
	if subject != string(f.self.SessionID)+"@"+verifyHead1+"#merge_now" {
		t.Fatalf("presence subject = %q, want the chosen mode in it", subject)
	}
	m := f.store.approval(result.Approval.ID).Merge
	if m == nil || m.Mode != domain.LadoMergeNow || m.Recommended != domain.LadoMergeApproveOnly || m.State != domain.LadoMergeQueued ||
		len(m.Reasons) != 1 || m.Reasons[0].Code != domain.LadoMergeReasonEarlierOverlap {
		t.Fatalf("stored merge = %+v, want merge_now chosen against approve_only", m)
	}
	audits := f.store.auditEvents()
	payload := string(audits[len(audits)-1].Payload)
	for _, want := range []string{`"mergeMode":"merge_now"`, `"recommendedMode":"approve_only"`, `"code":"earlier_overlap"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("audit payload %s lacks %s", payload, want)
		}
	}
}

func TestApprovalNeedsAMergeMode(t *testing.T) {
	f := newRecommendFixture(t)
	preview := f.preview(f.self)
	_, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{
		SessionID: f.self.SessionID, PRURL: f.self.PR.URL, HeadSHA: f.self.PR.HeadSHA,
		VerificationSHA256: preview.SHA256, Acknowledge: preview.Confirm, Presence: presenceProof("nonce-none", false),
	})
	requireAPIError(t, err, apierr.KindInvalid, "LADO_INTEGRATION_MERGE_MODE_REQUIRED")
	if f.store.approvalCount() != 0 {
		t.Fatal("an approval without a mode was recorded")
	}
}

// A head with pre-merge database SQL LADO has not applied merges now only:
// LADO applies the SQL and merges it (ADR 0013), so the recommendation is
// fixed, approving only is refused, and the merge is the database change
// service's, never the merge loop's.
func TestDBSQLHeadMergesNowOnly(t *testing.T) {
	f := newRecommendFixture(t)
	db := newFakeDBChanges(t)
	db.set(func(f *fakeDBChanges) { f.hold, f.pending = true, []domain.LadoDBChangeFileRef{dbChangesTestFile} })
	f.svc.SetDBChanges(db)
	preview := f.preview(f.self)
	if rec := preview.Recommendation; rec.Mode != domain.LadoMergeNow || !rec.Fixed || len(rec.Reasons) != 1 || rec.Reasons[0].Code != domain.LadoMergeReasonDBChange {
		t.Fatalf("recommendation = %+v, want merge now, fixed, for db_change", rec)
	}
	_, err := f.approve(f.self, preview.SHA256, preview.Confirm, "nonce-only")
	requireAPIError(t, err, apierr.KindConflict, "LADO_INTEGRATION_MERGE_MODE_FIXED")
	if f.store.approvalCount() != 0 {
		t.Fatal("an approve-only approval of a head with SQL was recorded")
	}
	result, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{
		SessionID: f.self.SessionID, PRURL: f.self.PR.URL, HeadSHA: f.self.PR.HeadSHA, MergeMode: domain.LadoMergeNow,
		VerificationSHA256: preview.SHA256, Acknowledge: preview.Confirm, Presence: presenceProof("nonce-now", false),
	})
	if err != nil {
		t.Fatalf("merge-now approval = %v", err)
	}
	if m := f.store.approval(result.Approval.ID).Merge; m == nil || m.State != domain.LadoMergeDBChange {
		t.Fatalf("merge = %+v, want db_change for the database change service", m)
	}
}

// LADO that cannot read whether a head has pre-merge database SQL records
// no approval, whichever mode the developer chose: the SQL decides whether
// the database change service or the merge loop merges the head, and
// whether approving only may stand, and the merge gate refuses such a head
// as well. The dry run still answers, recommending approving only as
// unknown; once the read works the approval goes through.
func TestApprovalRefusedWhileDatabaseChangesCannotBeRead(t *testing.T) {
	f := newRecommendFixture(t)
	db := newFakeDBChanges(t)
	db.set(func(f *fakeDBChanges) {
		f.hold, f.pending, f.pendingErr = true, []domain.LadoDBChangeFileRef{dbChangesTestFile}, errors.New("database change runs unreadable")
	})
	f.svc.SetDBChanges(db)
	preview := f.preview(f.self)
	if rec := preview.Recommendation; rec.Mode != domain.LadoMergeApproveOnly || rec.Fixed || len(rec.Reasons) != 1 || rec.Reasons[0].Code != domain.LadoMergeReasonUnknown {
		t.Fatalf("recommendation = %+v, want approve only as unknown", rec)
	}
	for _, mode := range []domain.LadoMergeMode{domain.LadoMergeNow, domain.LadoMergeApproveOnly} {
		_, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{
			SessionID: f.self.SessionID, PRURL: f.self.PR.URL, HeadSHA: f.self.PR.HeadSHA, MergeMode: mode,
			VerificationSHA256: preview.SHA256, Acknowledge: preview.Confirm, Presence: presenceProof("nonce-"+string(mode), false),
		})
		requireAPIError(t, err, apierr.KindUnavailable, "LADO_INTEGRATION_DB_CHANGE_UNREADABLE")
	}
	if f.store.approvalCount() != 0 {
		t.Fatal("an approval was recorded while LADO could not read the database changes")
	}
	db.set(func(f *fakeDBChanges) { f.pendingErr = nil })
	preview = f.preview(f.self)
	result, err := f.svc.ApproveIntegration(f.ctx, ApproveInput{
		SessionID: f.self.SessionID, PRURL: f.self.PR.URL, HeadSHA: f.self.PR.HeadSHA, MergeMode: domain.LadoMergeNow,
		VerificationSHA256: preview.SHA256, Acknowledge: preview.Confirm, Presence: presenceProof("nonce-read", false),
	})
	if err != nil {
		t.Fatalf("approval once the read works = %v", err)
	}
	if m := f.store.approval(result.Approval.ID).Merge; m == nil || m.State != domain.LadoMergeDBChange {
		t.Fatalf("merge = %+v, want db_change for the database change service", m)
	}
}
