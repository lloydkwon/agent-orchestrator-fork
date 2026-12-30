package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladomerge"
	prsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/pr"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// ladoMergeHost is the host a merge fixture's project lives on: the origin of
// its repository and its PR as AO stores it.
type ladoMergeHost struct {
	origin string
	pr     domain.PullRequest
}

// ladoGitLabHost is gitlab.com, where the fixtures' project always lived.
func ladoGitLabHost() ladoMergeHost {
	return ladoMergeHost{origin: "https://gitlab.com/acme/demo.git", pr: domain.PullRequest{
		URL: "https://gitlab.com/acme/demo/-/merge_requests/7", Provider: "gitlab", Host: "gitlab.com", Repo: "acme/demo",
	}}
}

// ladoGitHubHost is github.com, whose branch rules name the checks a merge
// requires (#120).
func ladoGitHubHost() ladoMergeHost {
	return ladoMergeHost{origin: "https://github.com/acme/demo.git", pr: domain.PullRequest{
		URL: "https://github.com/acme/demo/pull/7", Provider: "github", Host: "github.com", Repo: "acme/demo",
	}}
}

// storeTokens points the token chains at a store for one test: none for
// GitLab as before, and one that holds a GitHub token, so reading GitHub's
// rules never falls back to the token of the gh CLI.
func (h ladoMergeHost) storeTokens(t *testing.T) {
	t.Helper()
	if h.pr.Provider != "github" {
		useLadoStoredTokens(t, nil)
		return
	}
	clearProviderTokenEnv(t)
	creds, github := newTestLadoCredentials(t)
	github.token = "ghp_stored"
	useLadoStoredTokens(t, creds)
}

// pullRequest is the host's PR 7 of worker at head into main, as AO's SCM
// observer stores it.
func (h ladoMergeHost) pullRequest(worker domain.SessionID, head, title string, at time.Time) domain.PullRequest {
	pr := h.pr
	pr.SessionID, pr.Number, pr.HeadSHA, pr.TargetBranch = worker, 7, head, "main"
	pr.Title, pr.UpdatedAt, pr.Mergeability = title, at, domain.MergeMergeable
	return pr
}

// ladoRulesAPI is the hosts' API a fixture's LADO reads a base branch's rules
// from (#120). It answers GitHub's rules of main in acme/demo with the checks
// they require, or with a status once fails set one, and records the
// requests.
type ladoRulesAPI struct {
	mu       sync.Mutex
	required []string
	status   int
	requests []string
}

// newLadoRulesAPI starts the API and points clients, GitHub's and GitLab's,
// at it.
func newLadoRulesAPI(t *testing.T, clients *ladoRepoClients) *ladoRulesAPI {
	t.Helper()
	api := &ladoRulesAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	clients.githubBaseURL, clients.gitlabBaseURL = srv.URL, srv.URL
	return api
}

func (a *ladoRulesAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests = append(a.requests, r.Method+" "+r.URL.Path)
	status, required := a.status, a.required
	a.mu.Unlock()
	switch {
	case r.Method != http.MethodGet || r.URL.Path != "/repos/acme/demo/rules/branches/main":
		http.NotFound(w, r)
	case status != 0:
		http.Error(w, `{"message":"Server Error"}`, status)
	default:
		checks := make([]map[string]string, 0, len(required))
		for _, name := range required {
			checks = append(checks, map[string]string{"context": name})
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"type": "required_status_checks", "parameters": map[string]any{"required_status_checks": checks},
		}})
	}
}

// requires sets the checks main's rules require.
func (a *ladoRulesAPI) requires(checks ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.required = checks
}

// fails makes every read of the rules answer status.
func (a *ladoRulesAPI) fails(status int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = status
}

// reads are the requests LADO made. A request for "/" is not LADO's: on a
// developer's machine other local processes probe open loopback ports.
func (a *ladoRulesAPI) reads() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(a.requests), func(request string) bool { return strings.HasSuffix(request, " /") })
}

// ladoHeadChecks are a head's checks on its host, from name and status pairs.
func ladoHeadChecks(pairs ...string) []ports.SCMCheckObservation {
	checks := make([]ports.SCMCheckObservation, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		checks = append(checks, ports.SCMCheckObservation{Name: pairs[i], Status: pairs[i+1]})
	}
	return checks
}

// ladoRequiredChecks are what main's rules require in the GitHub fixtures of
// #120: two checks of CI and LADO's own status, which LADO posts after the
// approval and no fixture's head carries.
func ladoRequiredChecks() []string {
	return []string{"build-test", "ci-ok", domain.LadoIntegrationStatusContext}
}

// ladoOptionalChecksFailedCI is the CI of a head whose required checks passed
// while two checks no rule requires failed; GitHub calls the PR unstable.
func ladoOptionalChecksFailedCI() dbChangeCI {
	return dbChangeCI{summary: domain.CIFailing, mergeability: domain.MergeUnstable,
		checks: ladoHeadChecks("build-test", "passed", "ci-ok", "passed", "live-feeds", "failed", "npm audit", "failed")}
}

// ladoRequiredCheckFailedCI is the CI of a head whose required build-test
// failed; GitHub blocks the PR.
func ladoRequiredCheckFailedCI() dbChangeCI {
	return dbChangeCI{summary: domain.CIFailing, mergeability: domain.MergeBlocked,
		checks: ladoHeadChecks("build-test", "failed", "ci-ok", "passed", "live-feeds", "failed")}
}

// ladoRequiredCheckRerunCI is the CI of a head where a check no rule requires
// failed while the required build-test runs again.
func ladoRequiredCheckRerunCI() dbChangeCI {
	return dbChangeCI{summary: domain.CIFailing, mergeability: domain.MergeBlocked,
		checks: ladoHeadChecks("build-test", "in_progress", "ci-ok", "passed", "live-feeds", "failed")}
}

// mergeLoopFixture is a LADO execution whose merge request's head the
// developer approved in a merge mode (#31), over LADO's real store,
// verification loop and merge loop, AO's real PR actions on a fake host,
// and a real repository with an origin.
type mergeLoopFixture struct {
	ctx      context.Context
	store    *sqlite.Store
	merges   *ladomerge.Service
	scm      *dbChangeSCM
	rules    *ladoRulesAPI
	worker   domain.SessionID
	url      string
	head     string
	nonce    int
	at       time.Time
	approval string
}

func newMergeLoopFixture(t *testing.T, mode domain.LadoMergeMode) *mergeLoopFixture {
	t.Helper()
	return newMergeLoopFixtureOn(t, ladoGitLabHost(), mode)
}

// newMergeLoopFixtureOn is newMergeLoopFixture with the project on host,
// whose API is f.rules (#120).
func newMergeLoopFixtureOn(t *testing.T, host ladoMergeHost, mode domain.LadoMergeMode) *mergeLoopFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	host.storeTokens(t)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	f := &mergeLoopFixture{ctx: ctx, store: store, at: time.Now().UTC().Truncate(time.Second), head: strings.Repeat("ab", 20)}
	f.worker = seedLadoVerifyExecutionAt(t, store, cfg, f.at, host.origin, domain.LadoExecution{})
	repoDir, baseTip := ladoGateRepo(t)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: repoDir, RepoOriginURL: host.origin, RegisteredAt: f.at}); err != nil {
		t.Fatalf("point the project at its repository: %v", err)
	}
	f.url = host.pr.URL
	if err := store.WriteSCMObservation(ctx, host.pullRequest(f.worker, f.head, "로그인을 더한다", f.at), nil, nil, nil, nil, ports.ReviewWritePreserve); err != nil {
		t.Fatalf("write the merge request: %v", err)
	}

	log := slog.New(slog.DiscardHandler)
	lado := wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, log)
	f.rules = newLadoRulesAPI(t, lado.clients)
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

// newGitHubMergeLoopFixture is a merge loop fixture on GitHub whose main
// requires ladoRequiredChecks and whose PR's host reports ci (#120).
func newGitHubMergeLoopFixture(t *testing.T, mode domain.LadoMergeMode, ci dbChangeCI) *mergeLoopFixture {
	t.Helper()
	f := newMergeLoopFixtureOn(t, ladoGitHubHost(), mode)
	f.rules.requires(ladoRequiredChecks()...)
	f.scm.reports(ci)
	return f
}

// #120: a GitHub PR whose required checks passed merges although checks no
// rule requires failed and GitHub calls the PR unstable. The loop merges a
// head approved to merge now; for a head approved only, the Merge button's
// dry run passes and its request merges.
func TestLadoMergeRequiredChecksMergePastChecksNoRuleRequires(t *testing.T) {
	t.Run("approved to merge now", func(t *testing.T) {
		f := newGitHubMergeLoopFixture(t, domain.LadoMergeNow, ladoOptionalChecksFailedCI())
		f.tick(t)
		if m := f.merge(t); m.State != domain.LadoMergeMerged || f.scm.mergeCount() != 1 {
			t.Fatalf("the merge is %+v after %d merges, want merged once", m, f.scm.mergeCount())
		}
		if n := f.notices(t); len(n) != 0 {
			t.Fatalf("notices = %v, want none for a merge that went through", n)
		}
		// The preflight and the merge share the verification's cached read.
		if reads := f.rules.reads(); !slices.Equal(reads, []string{"GET /repos/acme/demo/rules/branches/main"}) {
			t.Fatalf("LADO read %v from the host's API, want main's rules once", reads)
		}
	})

	t.Run("the Merge button", func(t *testing.T) {
		f := newGitHubMergeLoopFixture(t, domain.LadoMergeApproveOnly, ladoOptionalChecksFailedCI())
		req := domain.LadoMergeRequest{SessionID: f.worker, PRURL: f.url, HeadSHA: f.head, DryRun: true}
		if _, err := f.merges.RequestMerge(f.ctx, req, f.presence); err != nil {
			t.Fatalf("the Merge button's dry run = %v, want it to pass", err)
		}
		if m := f.merge(t); m.State != domain.LadoMergeWaiting || f.scm.mergeCount() != 0 {
			t.Fatalf("after the dry run the merge is %s with %d merges, want waiting and none", m.State, f.scm.mergeCount())
		}
		req.DryRun = false
		if _, err := f.merges.RequestMerge(f.ctx, req, f.presence); err != nil {
			t.Fatalf("the Merge button = %v, want the merge queued", err)
		}
		f.tick(t)
		if m := f.merge(t); m.State != domain.LadoMergeMerged || f.scm.mergeCount() != 1 {
			t.Fatalf("after the pass the merge is %+v with %d merges, want merged once", m, f.scm.mergeCount())
		}
	})
}

// #120: everything else holds the merge back as ci_failing as before, in the
// loop and on the Merge button, and the host is never asked to merge: a
// required check that failed, rules LADO cannot read although only checks no
// rule requires failed, and a GitLab merge request whose pipeline failed, for
// which LADO reads no rules.
func TestLadoMergeRequiredChecksHoldTheMergeBack(t *testing.T) {
	cases := []struct {
		name        string
		host        ladoMergeHost
		ci          dbChangeCI
		rulesStatus int
		readsRules  bool
	}{
		{name: "a required check failed", host: ladoGitHubHost(), ci: ladoRequiredCheckFailedCI(), readsRules: true},
		{name: "rules LADO cannot read", host: ladoGitHubHost(), ci: ladoOptionalChecksFailedCI(), rulesStatus: http.StatusInternalServerError, readsRules: true},
		{name: "GitLab: a required job failed", host: ladoGitLabHost(), ci: dbChangeCI{
			summary: domain.CIFailing, mergeability: domain.MergeBlocked, checks: ladoHeadChecks("build", "failed", "lint", "passed"),
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newMergeLoopFixtureOn(t, c.host, domain.LadoMergeNow)
			f.rules.requires(ladoRequiredChecks()...)
			if c.rulesStatus != 0 {
				f.rules.fails(c.rulesStatus)
			}
			f.scm.reports(c.ci)
			f.tick(t)
			f.tick(t)
			if m := f.merge(t); m.State != domain.LadoMergeBlocked || m.Error != domain.MergeBlockerCIFailing || f.scm.mergeCount() != 0 {
				t.Fatalf("the merge is %+v after %d merges, want blocked for ci_failing before any", m, f.scm.mergeCount())
			}
			for _, dryRun := range []bool{true, false} {
				req := domain.LadoMergeRequest{SessionID: f.worker, PRURL: f.url, HeadSHA: f.head, DryRun: dryRun}
				_, err := f.merges.RequestMerge(f.ctx, req, f.presence)
				var refusal *apierr.Error
				if !errors.As(err, &refusal) || refusal.Code != "LADO_MERGE_PREFLIGHT_BLOCKED" || f.scm.mergeCount() != 0 {
					t.Fatalf("the Merge button (dry run %v) = %v after %d merges, want the check's refusal before any", dryRun, err, f.scm.mergeCount())
				}
				if reasons, _ := refusal.Details["reasons"].([]string); !slices.Equal(reasons, []string{domain.MergeBlockerCIFailing}) {
					t.Fatalf("the Merge button (dry run %v) refused for %v, want ci_failing", dryRun, refusal.Details["reasons"])
				}
			}
			if reads := f.rules.reads(); (len(reads) > 0) != c.readsRules {
				t.Fatalf("LADO read %v from the host's API, want a read of the rules: %v", reads, c.readsRules)
			}
		})
	}
}
