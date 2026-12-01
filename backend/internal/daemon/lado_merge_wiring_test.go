package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladomerge"
	prsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/pr"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// mergeLoopFixture is a LADO execution whose merge request's head the
// developer approved in a merge mode (#31), over LADO's real store,
// verification loop and merge loop, AO's real PR actions on a fake host,
// and a real repository with an origin.
type mergeLoopFixture struct {
	ctx      context.Context
	store    *sqlite.Store
	merges   *ladomerge.Service
	scm      *dbChangeSCM
	worker   domain.SessionID
	url      string
	head     string
	nonce    int
	at       time.Time
	approval string
}

func newMergeLoopFixture(t *testing.T, mode domain.LadoMergeMode) *mergeLoopFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	f := &mergeLoopFixture{ctx: ctx, store: store, at: time.Now().UTC().Truncate(time.Second), head: strings.Repeat("ab", 20)}
	f.worker = seedLadoVerifyExecution(t, store, cfg, f.at)
	repoDir, baseTip := ladoGateRepo(t)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: repoDir, RepoOriginURL: "https://gitlab.com/acme/demo.git", RegisteredAt: f.at}); err != nil {
		t.Fatalf("point the project at its repository: %v", err)
	}
	f.url = "https://gitlab.com/acme/demo/-/merge_requests/7"
	if err := store.WriteSCMObservation(ctx, domain.PullRequest{
		URL: f.url, SessionID: f.worker, Number: 7, HeadSHA: f.head, TargetBranch: "main", Title: "로그인을 더한다", UpdatedAt: f.at,
		Provider: "gitlab", Host: "gitlab.com", Repo: "acme/demo", Mergeability: domain.MergeMergeable,
	}, nil, nil, nil, nil, ports.ReviewWritePreserve); err != nil {
		t.Fatalf("write the merge request: %v", err)
	}

	log := slog.New(slog.DiscardHandler)
	lado := wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, log)
	f.scm = &dbChangeSCM{head: f.head}
	actions := prsvc.NewActionService(prsvc.ActionDeps{Store: store, Reader: f.scm, Merger: f.scm})
	installLadoMergeGate(actions, nil, lado.verify)
	f.merges = wireLadoMerges(store, lado.verify, actions, f.scm, log)

	var items []domain.LadoVerifyItem
	for _, kind := range domain.LadoVerifyKinds() {
		item, err := domain.NewLadoVerifyItem(kind, domain.LadoVerifyPass, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	record := domain.LadoVerification{ExecutionSessionID: f.worker, HeadSHA: f.head, PRURL: f.url, Items: items, ComputedAt: f.at}
	sum, err := record.SHA256()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertLadoVerification(ctx, record); err != nil {
		t.Fatalf("UpsertLadoVerification: %v", err)
	}
	f.approval = "lado-integration-1"
	proof := domain.LadoPresenceProof{Nonce: "BBBBBBBBBBBBBBBBBBBBBB", Action: domain.LadoPresenceIntegrationApprove,
		SubjectID: domain.LadoIntegrationApproveSubject(f.worker, []string{f.head}, mode), ExpiresAt: f.at.Add(time.Minute), UsedAt: f.at}
	if err := store.ApproveLadoIntegrations(ctx, []domain.LadoIntegrationApproval{{
		ID: f.approval, ExecutionSessionID: f.worker, PRURL: f.url, HeadSHA: f.head, VerificationSHA256: sum,
		Actor: "human", ApprovedAt: f.at, StatusState: domain.LadoIntegrationStatusNotApplicable, BaseTipSHA: baseTip,
		Merge: &domain.LadoIntegrationMerge{Mode: mode, Recommended: mode, State: domain.LadoInitialMergeState(mode, false)},
	}}, proof, domain.LadoAuditEvent{At: f.at, Actor: "human", Action: "integration.approved", SubjectKind: "execution", SubjectID: string(f.worker), Payload: []byte("{}")}); err != nil {
		t.Fatalf("ApproveLadoIntegrations: %v", err)
	}
	return f
}

func (f *mergeLoopFixture) tick(t *testing.T) {
	t.Helper()
	if err := f.merges.Tick(f.ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

func (f *mergeLoopFixture) merge(t *testing.T) domain.LadoIntegrationMerge {
	t.Helper()
	m, ok, err := f.store.LadoIntegrationMerge(f.ctx, f.approval)
	if err != nil || !ok {
		t.Fatalf("LadoIntegrationMerge = %v, %v", ok, err)
	}
	return m
}

// notices are the orchestrator notices of project mer.
func (f *mergeLoopFixture) notices(t *testing.T) []string {
	t.Helper()
	list, err := f.store.ListLadoOrchestratorNotices(f.ctx, "mer")
	if err != nil {
		t.Fatal(err)
	}
	texts := make([]string, 0, len(list))
	for _, n := range list {
		texts = append(texts, n.Text)
	}
	return texts
}

// presence answers the Merge button's confirmation with a new proof, as the
// desktop app signs one.
func (f *mergeLoopFixture) presence(action, subject string) (domain.LadoPresenceProof, error) {
	f.nonce++
	return domain.LadoPresenceProof{
		Nonce: fmt.Sprintf("M%021d", f.nonce), Action: action, SubjectID: subject, ExpiresAt: f.at.Add(time.Hour), UsedAt: f.at,
	}, nil
}

// A head approved to merge now merges through AO's merge route and its gate
// on the loop's next pass, once; one the host refuses twice as not mergeable
// goes through on a later pass.
func TestLadoMergesAHeadApprovedToMergeNow(t *testing.T) {
	f := newMergeLoopFixture(t, domain.LadoMergeNow)
	f.scm.refusals = 2
	f.tick(t)
	if m := f.merge(t); m.State != domain.LadoMergeMerging || f.scm.mergeCount() != 0 {
		t.Fatalf("after a refused merge the merge is %s with %d merges, want merging and none", m.State, f.scm.mergeCount())
	}
	f.tick(t)
	f.tick(t)
	if m := f.merge(t); m.State != domain.LadoMergeMerged || f.scm.mergeCount() != 1 {
		t.Fatalf("after the refusals the merge is %+v with %d merges, want merged once", m, f.scm.mergeCount())
	}
	f.tick(t)
	if f.scm.mergeCount() != 1 {
		t.Fatalf("merges = %d after another pass, want one", f.scm.mergeCount())
	}
	if n := f.notices(t); len(n) != 0 {
		t.Fatalf("notices = %v, want none for a merge that went through", n)
	}
}

// A head approved only waits; the Merge button queues it with a proof of its
// own and the loop merges it.
func TestLadoMergesAHeadApprovedOnlyOnTheMergeButton(t *testing.T) {
	f := newMergeLoopFixture(t, domain.LadoMergeApproveOnly)
	f.tick(t)
	if m := f.merge(t); m.State != domain.LadoMergeWaiting || f.scm.mergeCount() != 0 {
		t.Fatalf("an approved-only head is %s after %d merges, want waiting and none", m.State, f.scm.mergeCount())
	}
	req := domain.LadoMergeRequest{SessionID: f.worker, PRURL: f.url, HeadSHA: f.head}
	var subject string
	if _, err := f.merges.RequestMerge(f.ctx, req, func(action, s string) (domain.LadoPresenceProof, error) {
		if action != domain.LadoPresenceIntegrationMerge {
			t.Fatalf("presence action = %q, want %q", action, domain.LadoPresenceIntegrationMerge)
		}
		subject = s
		return f.presence(action, s)
	}); err != nil {
		t.Fatalf("RequestMerge: %v", err)
	}
	if want := string(f.worker) + "@" + f.head; subject != want {
		t.Fatalf("presence subject = %q, want %q", subject, want)
	}
	if m := f.merge(t); m.State != domain.LadoMergeQueued || f.scm.mergeCount() != 0 {
		t.Fatalf("after the Merge button the merge is %s with %d merges, want queued and none", m.State, f.scm.mergeCount())
	}
	f.tick(t)
	if m := f.merge(t); m.State != domain.LadoMergeMerged || f.scm.mergeCount() != 1 {
		t.Fatalf("after the pass the merge is %+v with %d merges, want merged once", m, f.scm.mergeCount())
	}
}

// A head that changed on the host after the approval does not merge: the
// merge stops as blocked, the orchestrator hears once, and the Merge button
// refuses it until the head is approved again.
func TestLadoDoesNotMergeAHeadThatChanged(t *testing.T) {
	f := newMergeLoopFixture(t, domain.LadoMergeNow)
	f.scm.mu.Lock()
	f.scm.head = strings.Repeat("cd", 20)
	f.scm.mu.Unlock()
	f.tick(t)
	f.tick(t)
	m := f.merge(t)
	if m.State != domain.LadoMergeBlocked || !strings.Contains(m.Error, "head_changed") || f.scm.mergeCount() != 0 {
		t.Fatalf("merge = %+v after %d merges, want blocked for head_changed before any", m, f.scm.mergeCount())
	}
	if n := f.notices(t); len(n) != 1 || !strings.Contains(n[0], "이슈 #12 (MR !7) 병합 보류") || !strings.Contains(n[0], "head_changed") {
		t.Fatalf("notices = %q, want one held-back notice", n)
	}
	_, err := f.merges.RequestMerge(f.ctx, domain.LadoMergeRequest{SessionID: f.worker, PRURL: f.url, HeadSHA: f.head}, f.presence)
	if err == nil || !strings.Contains(err.Error(), "head_changed") || f.scm.mergeCount() != 0 {
		t.Fatalf("the Merge button on a changed head = %v after %d merges, want the check's refusal", err, f.scm.mergeCount())
	}
}
