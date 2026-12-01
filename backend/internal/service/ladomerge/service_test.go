package ladomerge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
)

const (
	testSession domain.SessionID  = "s1"
	testTask    domain.LadoTaskID = "t1"
	testProject domain.ProjectID  = "p1"
	prA                           = "https://github.com/o/app/pull/7"
	prB                           = "https://github.com/o/web/pull/8"
	headA                         = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	headB                         = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var t0 = time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)

// fakeStore keeps what the service reads and writes in memory.
type fakeStore struct {
	mu         sync.Mutex
	exec       domain.LadoExecution
	execFound  bool
	prs        map[string]domain.PullRequest
	approvals  []domain.LadoIntegrationApproval
	merges     map[string]domain.LadoIntegrationMerge
	usedProofs map[string]bool
	audit      []domain.LadoAuditEvent
	notices    []domain.LadoOrchestratorNotice
	task       domain.LadoTask
}

func (f *fakeStore) ListLadoIntegrationMergesByState(_ context.Context, states []domain.LadoMergeState, limit int) ([]domain.LadoIntegrationMerge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.LadoIntegrationMerge
	for _, a := range f.approvals {
		m, ok := f.merges[a.ID]
		if ok && !a.Revoked() && slices.Contains(states, m.State) {
			out = append(out, m)
		}
	}
	slices.SortStableFunc(out, func(a, b domain.LadoIntegrationMerge) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	return out[:min(len(out), limit)], nil
}

func (f *fakeStore) TransitionLadoIntegrationMerge(_ context.Context, id string, from []domain.LadoMergeState, to domain.LadoMergeState, attempts int, errMsg string, startedAt, at time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.merges[id]
	if !ok || !slices.Contains(from, m.State) {
		return false, nil
	}
	m.State, m.Attempts, m.Error, m.UpdatedAt = to, attempts, errMsg, at
	if !startedAt.IsZero() {
		m.StartedAt = startedAt
	}
	f.merges[id] = m
	return true, nil
}

func (f *fakeStore) RequestLadoIntegrationMerge(_ context.Context, id string, from []domain.LadoMergeState, proof domain.LadoPresenceProof, audit domain.LadoAuditEvent) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.usedProofs[proof.Nonce] {
		return false, domain.ErrLadoPresenceReplayed
	}
	m, ok := f.merges[id]
	if !ok || !slices.Contains(from, m.State) {
		return false, nil
	}
	f.usedProofs[proof.Nonce] = true
	m.State, m.Error, m.UpdatedAt, m.RequestedBy, m.ProofNonce = domain.LadoMergeQueued, "", audit.At, audit.Actor, proof.Nonce
	f.merges[id] = m
	f.audit = append(f.audit, audit)
	return true, nil
}

func (f *fakeStore) LadoIntegrationMerge(_ context.Context, id string) (domain.LadoIntegrationMerge, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.merges[id]
	return m, ok, nil
}

func (f *fakeStore) ListLadoIntegrationApprovals(_ context.Context, session domain.SessionID, prURL, head string) ([]domain.LadoIntegrationApproval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.LadoIntegrationApproval
	for _, a := range f.approvals {
		if a.ExecutionSessionID == session && a.PRURL == prURL && strings.EqualFold(a.HeadSHA, head) {
			if m, ok := f.merges[a.ID]; ok {
				a.Merge = &m
			}
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeStore) LadoExecution(context.Context, domain.SessionID) (domain.LadoExecution, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	exec := f.exec
	exec.PRs = slices.Clone(f.exec.PRs)
	return exec, f.execFound, nil
}

func (f *fakeStore) GetPR(_ context.Context, url string) (domain.PullRequest, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[url]
	return pr, ok, nil
}

func (f *fakeStore) LadoPresenceProofUsed(_ context.Context, nonce string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.usedProofs[nonce], nil
}

func (f *fakeStore) LadoTask(context.Context, domain.LadoTaskID) (domain.LadoTask, bool, error) {
	return f.task, true, nil
}

func (f *fakeStore) AddLadoOrchestratorNotice(_ context.Context, n domain.LadoOrchestratorNotice) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notices = append(f.notices, n)
	return true, nil
}

// setMerged marks a PR merged, as AO's PR rows and the execution see it.
func (f *fakeStore) setMerged(url string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr := f.prs[url]
	pr.Merged = true
	f.prs[url] = pr
	for i := range f.exec.PRs {
		if f.exec.PRs[i].PR.URL == url {
			f.exec.PRs[i].PR.Merged = true
		}
	}
}

func (f *fakeStore) merge(id string) domain.LadoIntegrationMerge {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.merges[id]
}

func (f *fakeStore) noticeTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var texts []string
	for _, n := range f.notices {
		texts = append(texts, n.Text)
	}
	return texts
}

// fakeHost is the PR host: its view of each PR, AO's merge gate and AO's
// merge path. mergeErrs fail the first merges in turn; a merge that
// succeeds marks the PR merged.
type fakeHost struct {
	mu           sync.Mutex
	store        *fakeStore
	heads        map[string]string
	liveErr      error
	preflightErr error
	readiness    domain.LadoMergeReadiness
	mergeErrs    []error
	merged       []string
}

func (h *fakeHost) LivePR(_ context.Context, pr domain.PullRequest) (ladoverify.LivePR, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return ladoverify.LivePR{HeadSHA: h.heads[pr.URL], TargetBranch: "main", Merged: slices.Contains(h.merged, pr.URL)}, h.liveErr
}

func (h *fakeHost) PreflightMerge(context.Context, domain.PullRequest, string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.preflightErr
}

func (h *fakeHost) LadoMergeReadiness(_ context.Context, prURL string, _ int, _ string) (domain.LadoMergeReadiness, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.readiness
	r.Merged = slices.Contains(h.merged, prURL)
	return r, nil
}

func (h *fakeHost) MergeLadoPR(_ context.Context, prURL string, _ int, _ string) error {
	h.mu.Lock()
	var err error
	if len(h.mergeErrs) > 0 {
		err, h.mergeErrs = h.mergeErrs[0], h.mergeErrs[1:]
	}
	if err == nil {
		h.merged = append(h.merged, prURL)
	}
	h.mu.Unlock()
	if err == nil {
		h.store.setMerged(prURL)
	}
	return err
}

func (h *fakeHost) mergedPRs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.merged)
}

type fixture struct {
	t     *testing.T
	store *fakeStore
	host  *fakeHost
	s     *Service

	clockMu sync.Mutex
	now     time.Time
}

// newFixture is an execution with one PR whose head is approved in mode,
// its status posted. The host's readiness lacks only what LADO's status
// explains.
func newFixture(t *testing.T, mode domain.LadoMergeMode) *fixture {
	t.Helper()
	f := &fixture{t: t, now: t0}
	f.store = &fakeStore{
		execFound:  true,
		prs:        map[string]domain.PullRequest{},
		merges:     map[string]domain.LadoIntegrationMerge{},
		usedProofs: map[string]bool{},
		task:       domain.LadoTask{ID: testTask, ProjectID: testProject, IssueRef: "github:o/app#26"},
	}
	f.host = &fakeHost{store: f.store, heads: map[string]string{}, readiness: domain.LadoMergeReadiness{
		Blockers: []string{domain.MergeBlockerCIPending}, Mergeability: domain.MergeBlocked,
	}}
	f.store.exec = domain.LadoExecution{SessionID: testSession, TaskID: testTask}
	f.addPR(prA, "app", headA, "ap1", mode)
	f.s = New(Deps{Store: f.store, Gate: f.host, MergeChecker: f.host, LiveHeads: f.host, Clock: f.clock})
	return f
}

// addPR tracks another PR of the execution with an approval of its head.
func (f *fixture) addPR(url, repo, head, approvalID string, mode domain.LadoMergeMode) {
	number := len(f.store.prs) + 7
	f.store.prs[url] = domain.PullRequest{URL: url, Number: number, HeadSHA: head, TargetBranch: "main"}
	f.store.exec.PRs = append(f.store.exec.PRs, domain.LadoExecutionTrackedPR{
		PR: domain.LadoExecutionPR{URL: url, Number: number, HeadSHA: head, TargetBranch: "main"}, Repo: repo, Position: len(f.store.exec.PRs),
		Integration: domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted},
	})
	f.store.exec.PRRepos = append(f.store.exec.PRRepos, repo)
	f.host.heads[url] = head
	f.store.approvals = append(f.store.approvals, domain.LadoIntegrationApproval{
		ID: approvalID, ExecutionSessionID: testSession, PRURL: url, HeadSHA: head, TargetBranch: "main", ApprovedAt: t0,
		StatusState: domain.LadoIntegrationStatusPosted,
	})
	f.store.merges[approvalID] = domain.LadoIntegrationMerge{
		ApprovalID: approvalID, ExecutionSessionID: testSession, PRURL: url, HeadSHA: head, Mode: mode, Recommended: mode,
		State: domain.LadoInitialMergeState(mode, false), UpdatedAt: t0,
	}
}

func (f *fixture) clock() time.Time {
	f.clockMu.Lock()
	defer f.clockMu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.clockMu.Lock()
	defer f.clockMu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) tick() {
	f.t.Helper()
	if err := f.s.Tick(context.Background()); err != nil {
		f.t.Fatalf("Tick: %v", err)
	}
}

func (f *fixture) wantState(id string, want domain.LadoMergeState) domain.LadoIntegrationMerge {
	f.t.Helper()
	m := f.store.merge(id)
	if m.State != want {
		f.t.Fatalf("merge %s = %s (%q), want %s", id, m.State, m.Error, want)
	}
	return m
}

// presence returns a presence that records what it was asked for and
// proves it with nonce.
func presence(nonce string, asked *[]string) func(action, subject string) (domain.LadoPresenceProof, error) {
	return func(action, subject string) (domain.LadoPresenceProof, error) {
		*asked = append(*asked, action+" "+subject)
		return domain.LadoPresenceProof{Nonce: nonce, Action: action, SubjectID: subject}, nil
	}
}

func apiCode(err error) string {
	var api *apierr.Error
	if errors.As(err, &api) {
		return api.Code
	}
	return ""
}

func TestMergeNowMergesTheApprovedHead(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.tick()
	m := f.wantState("ap1", domain.LadoMergeMerged)
	if got := f.host.mergedPRs(); !slices.Equal(got, []string{prA}) {
		t.Fatalf("merged = %v, want [%s]", got, prA)
	}
	if !m.StartedAt.Equal(t0) {
		t.Fatalf("StartedAt = %v, want %v", m.StartedAt, t0)
	}
	f.tick()
	if got := f.host.mergedPRs(); len(got) != 1 {
		t.Fatalf("a merged head merged again: %v", got)
	}
	if texts := f.store.noticeTexts(); len(texts) != 0 {
		t.Fatalf("notices = %v, want none", texts)
	}
}

func TestMergeWaitsForTheStatus(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.store.approvals[0].StatusState = domain.LadoIntegrationStatusPending
	f.tick()
	f.wantState("ap1", domain.LadoMergeQueued)
	f.store.approvals[0].StatusState = domain.LadoIntegrationStatusPosted
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
}

func TestApproveOnlyIsNotMerged(t *testing.T) {
	f := newFixture(t, domain.LadoMergeApproveOnly)
	f.tick()
	f.wantState("ap1", domain.LadoMergeWaiting)
	if got := f.host.mergedPRs(); len(got) != 0 {
		t.Fatalf("an approve-only head merged: %v", got)
	}
}

func TestHeadChangedAfterApprovalBlocksWithOneNotice(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.heads[prA] = headB
	f.tick()
	m := f.wantState("ap1", domain.LadoMergeBlocked)
	if m.Error != "head_changed" {
		t.Fatalf("Error = %q, want head_changed", m.Error)
	}
	f.tick()
	if got := f.host.mergedPRs(); len(got) != 0 {
		t.Fatalf("a changed head merged: %v", got)
	}
	texts := f.store.noticeTexts()
	if len(texts) != 1 || !strings.Contains(texts[0], "이슈 #26 (PR #7) 병합 보류") || !strings.Contains(texts[0], "head_changed") {
		t.Fatalf("notices = %v, want one «이슈 #26 (PR #7) 병합 보류» naming head_changed", texts)
	}
}

func TestGateRefusalBlocks(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.preflightErr = apierr.Conflict("LADO_INTEGRATION_BASE_ADVANCED", "base moved", nil)
	f.tick()
	if m := f.wantState("ap1", domain.LadoMergeBlocked); m.Error != "LADO_INTEGRATION_BASE_ADVANCED" {
		t.Fatalf("Error = %q", m.Error)
	}
}

func TestUnexplainedBlockerBlocks(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.readiness.Blockers = []string{domain.MergeBlockerCIFailing}
	f.tick()
	if m := f.wantState("ap1", domain.LadoMergeBlocked); m.Error != domain.MergeBlockerCIFailing {
		t.Fatalf("Error = %q", m.Error)
	}
}

func TestPreflightReadFailureWaitsThenBlocks(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.liveErr = errors.New("host down")
	f.tick()
	f.wantState("ap1", domain.LadoMergeQueued)
	f.advance(domain.LadoMergePreflightGiveUp)
	f.tick()
	f.wantState("ap1", domain.LadoMergeBlocked)
	if texts := f.store.noticeTexts(); len(texts) != 1 {
		t.Fatalf("notices = %v, want one", texts)
	}
}

// LadoMergePreflightGiveUp counts from the first check that could not read
// the host, not from the approval: the PR after one whose status took
// longer than that to post still has the whole time once its turn came.
func TestPreflightGiveUpCountsFromTheFirstFailedRead(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.addPR(prB, "web", headB, "ap2", domain.LadoMergeNow)
	// The second PR's merge comes first in the loop's list.
	m := f.store.merges["ap2"]
	m.UpdatedAt = t0.Add(-time.Minute)
	f.store.merges["ap2"] = m
	f.store.approvals[0].StatusState = domain.LadoIntegrationStatusPending
	f.tick()
	f.advance(domain.LadoMergePreflightGiveUp + time.Minute)
	f.store.approvals[0].StatusState = domain.LadoIntegrationStatusPosted
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
	f.wantState("ap2", domain.LadoMergeQueued)
	f.host.liveErr = errors.New("host down")
	f.tick()
	if m := f.wantState("ap2", domain.LadoMergeQueued); m.Error == "" {
		t.Fatal("the first read that failed left no mark")
	}
	f.advance(domain.LadoMergePreflightGiveUp - time.Minute)
	f.tick()
	f.wantState("ap2", domain.LadoMergeQueued)
	if texts := f.store.noticeTexts(); len(texts) != 0 {
		t.Fatalf("notices = %v, want none before the give-up time", texts)
	}
	f.advance(time.Minute)
	f.tick()
	f.wantState("ap2", domain.LadoMergeBlocked)
	if texts := f.store.noticeTexts(); len(texts) != 1 {
		t.Fatalf("notices = %v, want one", texts)
	}
}

// A read that failed before the merge went back to waiting for its status
// no longer counts: the next check that cannot read starts the give-up time
// again.
func TestWaitingAgainForgetsAFailedRead(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.liveErr = errors.New("host down")
	f.tick()
	f.wantState("ap1", domain.LadoMergeQueued)
	f.store.approvals[0].StatusState = domain.LadoIntegrationStatusFailed
	f.tick()
	if m := f.wantState("ap1", domain.LadoMergeQueued); m.Error != "" {
		t.Fatalf("Error = %q, want none while the merge waits for its status", m.Error)
	}
	f.advance(domain.LadoMergePreflightGiveUp + time.Minute)
	f.store.approvals[0].StatusState = domain.LadoIntegrationStatusPosted
	f.tick()
	f.wantState("ap1", domain.LadoMergeQueued)
	f.host.liveErr = nil
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
}

func TestTransientRefusalIsTriedAgain(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.mergeErrs = []error{errors.New("Required status check \"lado/integration\" is expected")}
	f.tick()
	m := f.wantState("ap1", domain.LadoMergeMerging)
	if m.Attempts != 1 || !strings.Contains(m.Error, "lado/integration") {
		t.Fatalf("merge = %+v, want one attempt with the refusal", m)
	}
	f.advance(time.Minute)
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
	if texts := f.store.noticeTexts(); len(texts) != 0 {
		t.Fatalf("notices = %v, want none", texts)
	}
}

func TestPersistentRefusalFailsWithOneNotice(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	refusal := errors.New("Required status check is expected https://user:secret@example.com/x")
	f.host.mergeErrs = slices.Repeat([]error{refusal}, 100)
	f.tick()
	for range 3 {
		f.advance(4 * time.Minute)
		f.tick()
	}
	if m := f.wantState("ap1", domain.LadoMergeMerging); m.Attempts != 4 {
		t.Fatalf("Attempts = %d, want 4", m.Attempts)
	}
	if texts := f.store.noticeTexts(); len(texts) != 0 {
		t.Fatalf("notices while LADO tries again = %v", texts)
	}
	f.advance(3 * time.Minute)
	f.tick()
	m := f.wantState("ap1", domain.LadoMergeFailed)
	if strings.Contains(m.Error, "secret") {
		t.Fatalf("Error keeps a secret: %q", m.Error)
	}
	f.advance(time.Hour)
	f.tick()
	texts := f.store.noticeTexts()
	if len(texts) != 1 || !strings.HasPrefix(texts[0], domain.LadoNoticePrefix+"이슈 #26 (PR #7) 병합 실패 — ") || !strings.HasSuffix(texts[0], ", 앱에서 확인") {
		t.Fatalf("notices = %v, want one «이슈 #26 (PR #7) 병합 실패 — …, 앱에서 확인»", texts)
	}
	if strings.Contains(texts[0], "secret") {
		t.Fatalf("notice keeps a secret: %q", texts[0])
	}
}

func TestUnexplainedRefusalFailsAtOnce(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.mergeErrs = []error{errors.New("merge conflict")}
	// The host's readiness changes after the check: now a conflict stands.
	f.host.readiness.Blockers = nil
	gate := f.host
	f.s = New(Deps{Store: f.store, Gate: gate, MergeChecker: &conflictAfterMerge{fakeHost: gate}, LiveHeads: gate, Clock: f.clock})
	f.tick()
	if m := f.wantState("ap1", domain.LadoMergeFailed); !strings.Contains(m.Error, domain.MergeBlockerNotMergeable) {
		t.Fatalf("Error = %q, want the stopper named", m.Error)
	}
}

// conflictAfterMerge reports a conflict once LADO tried to merge.
type conflictAfterMerge struct {
	*fakeHost
	tried bool
}

func (c *conflictAfterMerge) MergeLadoPR(ctx context.Context, prURL string, number int, head string) error {
	c.tried = true
	return c.fakeHost.MergeLadoPR(ctx, prURL, number, head)
}

func (c *conflictAfterMerge) LadoMergeReadiness(ctx context.Context, prURL string, number int, head string) (domain.LadoMergeReadiness, error) {
	r, err := c.fakeHost.LadoMergeReadiness(ctx, prURL, number, head)
	if c.tried {
		r.Blockers, r.Mergeability = []string{domain.MergeBlockerNotMergeable}, domain.MergeConflicting
	}
	return r, err
}

func TestTwoPRsMergeInPlanOrder(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.addPR(prB, "web", headB, "ap2", domain.LadoMergeNow)
	// The second PR's merge comes first in the loop's list.
	m := f.store.merges["ap2"]
	m.UpdatedAt = t0.Add(-time.Minute)
	f.store.merges["ap2"] = m
	f.host.mergeErrs = []error{errors.New("Required status check is expected")}
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerging)
	f.wantState("ap2", domain.LadoMergeQueued)
	f.advance(time.Minute)
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
	f.tick()
	f.wantState("ap2", domain.LadoMergeMerged)
	if got := f.host.mergedPRs(); !slices.Equal(got, []string{prA, prB}) {
		t.Fatalf("merged = %v, want [%s %s]", got, prA, prB)
	}
}

func TestDBChangeHeadIsNotMerged(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	m := f.store.merges["ap1"]
	m.State = domain.LadoInitialMergeState(domain.LadoMergeNow, true)
	f.store.merges["ap1"] = m
	f.tick()
	f.wantState("ap1", domain.LadoMergeDBChange)
	if got := f.host.mergedPRs(); len(got) != 0 {
		t.Fatalf("the loop merged a head whose SQL the database change service applies: %v", got)
	}
	var asked []string
	_, err := f.s.RequestMerge(context.Background(), request(), presence("n1", &asked))
	if apiCode(err) != "LADO_MERGE_NOT_REQUESTABLE" || len(asked) != 0 {
		t.Fatalf("RequestMerge = %v, asked %v; want LADO_MERGE_NOT_REQUESTABLE without presence", err, asked)
	}
}

func TestRevokedApprovalIsNotMerged(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.store.approvals[0].RevokedAt = t0
	f.tick()
	f.wantState("ap1", domain.LadoMergeQueued)
	if got := f.host.mergedPRs(); len(got) != 0 {
		t.Fatalf("a revoked approval merged: %v", got)
	}
}

func TestMergingResumesAfterRestart(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	m := f.store.merges["ap1"]
	m.State, m.StartedAt = domain.LadoMergeMerging, t0
	f.store.merges["ap1"] = m
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
}

func request() domain.LadoMergeRequest {
	return domain.LadoMergeRequest{SessionID: testSession, PRURL: prA, HeadSHA: strings.ToUpper(headA)}
}

func TestApproveOnlyThenTheMergeButtonMerges(t *testing.T) {
	f := newFixture(t, domain.LadoMergeApproveOnly)
	var asked []string
	dry := request()
	dry.DryRun = true
	if _, err := f.s.RequestMerge(context.Background(), dry, presence("n0", &asked)); err != nil || len(asked) != 0 {
		t.Fatalf("dry run = %v, asked %v; want ok without presence", err, asked)
	}
	got, err := f.s.RequestMerge(context.Background(), request(), presence("n1", &asked))
	if err != nil {
		t.Fatalf("RequestMerge: %v", err)
	}
	want := domain.LadoPresenceIntegrationMerge + " " + domain.LadoIntegrationMergeSubject(testSession, headA)
	if !slices.Equal(asked, []string{want}) {
		t.Fatalf("presence asked %v, want [%s]", asked, want)
	}
	if got.State != domain.LadoMergeQueued || got.ProofNonce != "n1" {
		t.Fatalf("RequestMerge = %+v, want queued with the proof", got)
	}
	if len(f.store.audit) != 1 || f.store.audit[0].Action != domain.LadoAuditIntegrationMergeRequested {
		t.Fatalf("audit = %+v", f.store.audit)
	}
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
	if _, err := f.s.RequestMerge(context.Background(), request(), presence("n2", &asked)); apiCode(err) != "LADO_MERGE_NOT_REQUESTABLE" {
		t.Fatalf("a second request = %v, want LADO_MERGE_NOT_REQUESTABLE", err)
	}
}

func TestUsedProofIsRefusedForTheMerge(t *testing.T) {
	f := newFixture(t, domain.LadoMergeApproveOnly)
	// The approval's own proof, used when the head was approved only.
	f.store.usedProofs["approve-nonce"] = true
	var asked []string
	_, err := f.s.RequestMerge(context.Background(), request(), presence("approve-nonce", &asked))
	if apiCode(err) != "LADO_PRESENCE_REPLAYED" {
		t.Fatalf("RequestMerge = %v, want LADO_PRESENCE_REPLAYED", err)
	}
	f.wantState("ap1", domain.LadoMergeWaiting)
	if _, err := f.s.RequestMerge(context.Background(), request(), nil); apiCode(err) != "LADO_PRESENCE_REQUIRED" {
		t.Fatalf("RequestMerge without presence = %v, want LADO_PRESENCE_REQUIRED", err)
	}
}

func TestMergeButtonRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fixture)
		req   func() domain.LadoMergeRequest
		want  string
	}{
		{"merge now is LADO's", func(f *fixture) {
			m := f.store.merges["ap1"]
			m.State = domain.LadoMergeQueued
			f.store.merges["ap1"] = m
		}, request, "LADO_MERGE_NOT_REQUESTABLE"},
		{"not approved", func(f *fixture) { f.store.approvals[0].RevokedAt = t0 }, request, "LADO_INTEGRATION_NOT_APPROVED"},
		{"head changed in AO", func(f *fixture) { f.store.exec.PRs[0].PR.HeadSHA = headB }, request, "LADO_MERGE_HEAD_CHANGED"},
		{"head changed on the host", func(f *fixture) { f.host.heads[prA] = headB }, request, "LADO_MERGE_PREFLIGHT_BLOCKED"},
		{"gate refuses", func(f *fixture) {
			f.host.preflightErr = apierr.Conflict("LADO_INTEGRATION_BASE_ADVANCED", "base moved", nil)
		}, request, "LADO_MERGE_PREFLIGHT_BLOCKED"},
		{"host unreadable", func(f *fixture) { f.host.liveErr = errors.New("down") }, request, "LADO_MERGE_PREFLIGHT_UNAVAILABLE"},
		{"not tracked", func(*fixture) {}, func() domain.LadoMergeRequest {
			r := request()
			r.PRURL = "https://github.com/o/app/pull/99"
			return r
		}, "LADO_MERGE_NOT_FOUND"},
		{"bad head", func(*fixture) {}, func() domain.LadoMergeRequest {
			r := request()
			r.HeadSHA = "nope"
			return r
		}, "LADO_MERGE_INVALID"},
		{"not an execution", func(f *fixture) { f.store.execFound = false }, request, "LADO_EXECUTION_NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, domain.LadoMergeApproveOnly)
			tc.setup(f)
			var asked []string
			_, err := f.s.RequestMerge(context.Background(), tc.req(), presence("n1", &asked))
			if apiCode(err) != tc.want {
				t.Fatalf("RequestMerge = %v, want %s", err, tc.want)
			}
			if len(asked) != 0 {
				t.Fatalf("presence asked %v before the refusal", asked)
			}
			if got := f.host.mergedPRs(); len(got) != 0 {
				t.Fatalf("merged %v", got)
			}
		})
	}
}

func TestMergeButtonKeepsThePlanOrder(t *testing.T) {
	f := newFixture(t, domain.LadoMergeApproveOnly)
	f.addPR(prB, "web", headB, "ap2", domain.LadoMergeApproveOnly)
	var asked []string
	req := domain.LadoMergeRequest{SessionID: testSession, PRURL: prB, HeadSHA: headB}
	if _, err := f.s.RequestMerge(context.Background(), req, presence("n1", &asked)); apiCode(err) != "LADO_INTEGRATION_MERGE_ORDER" {
		t.Fatalf("RequestMerge = %v, want LADO_INTEGRATION_MERGE_ORDER", err)
	}
}

func TestMergeButtonRetriesAStoppedMerge(t *testing.T) {
	f := newFixture(t, domain.LadoMergeNow)
	f.host.heads[prA] = headB
	f.tick()
	f.wantState("ap1", domain.LadoMergeBlocked)
	f.host.heads[prA] = headA
	var asked []string
	if _, err := f.s.RequestMerge(context.Background(), request(), presence("n1", &asked)); err != nil {
		t.Fatalf("RequestMerge: %v", err)
	}
	f.tick()
	f.wantState("ap1", domain.LadoMergeMerged)
}
