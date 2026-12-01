package daemon

// LADO fork: what LADO's verification loop needs from AO (step 8 plan §12
// and §13; docs/LJY-PRD/TDD.md §7 and §8): AO's review service, the plans
// LADO pinned, the repository clients on the hosts' token chains, the session
// manager to tell workers what failed, LADO mode's turn-on, and AO's PR
// actions, whose merge asks the loop's merge gate, with their SCM reader.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	scmmulti "github.com/aoagents/agent-orchestrator/backend/internal/adapters/scm/multi"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
	prsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/pr"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/ladoblob"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// ladoModeHook is LADO's project settings service, which tells who is
// interested that a project's LADO mode was turned on.
type ladoModeHook interface {
	SetOnLadoModeOn(func(domain.ProjectID))
}

// wireLadoVerify builds the verification loop over LADO's store and the AO
// parts in work. The daemon starts it after the dispatcher and waits for it
// at shutdown. Turning LADO mode on reads the protection of the project's
// base branches again.
func wireLadoVerify(store *sqlite.Store, blobs *ladoblob.Store, clients *ladoRepoClients, work ladoWorkDeps, log *slog.Logger) *ladoverify.Service {
	deps := ladoverify.Deps{
		Store:        store,
		Tasks:        store,
		ProjectTasks: store,
		Plans:        ladoApprovedPlans{store: store, blobs: blobs},
		Snapshots:    store,
		Projects:     store,
		Sessions:     store,
		Clients:      ladoVerifyClients{clients: clients},
		Blobs:        blobs,
		Branches:     work.branches,
		Log:          log,
	}
	if work.reviews != nil {
		deps.Reviews = ladoReviews{manager: work.reviews, runs: store}
	}
	if work.artifacts != nil {
		deps.Artifacts = ladoArtifacts{capturer: work.artifacts, store: store}
	}
	if work.sender != nil {
		deps.Sender = ladoVerifySender{sender: work.sender}
	}
	if work.claims != nil {
		deps.Claims = ladoReportedPRClaimer{sessions: work.claims}
	}
	verify := ladoverify.New(deps)
	if work.ladoModes != nil {
		work.ladoModes.SetOnLadoModeOn(verify.RefreshProtection)
	}
	// LADO fork (#62): AO's reviewer of a PR that takes in an upstream
	// release gets LADO's note in its task. Only a daemon with AO's review
	// service launches reviewers, so tests without one leave the launcher's
	// hook as it was.
	if work.reviews != nil {
		reviewcore.SetLadoTaskNote(verify.ReviewTaskNote)
	}
	return verify
}

// ladoPRClaims claims a PR for a session: AO's session service.
type ladoPRClaims interface {
	ClaimPR(ctx context.Context, id domain.SessionID, ref string, opts sessionsvc.ClaimPROptions) (sessionsvc.ClaimPRResult, error)
}

// ladoReportedPRClaimer attaches a PR a worker reported to its session
// (#71) through the session service's claim, as `ao session claim-pr` does:
// it checks the PR is an open one of the project's repository, or of one of
// its workspace's, and never takes over another active session's PR. A
// claim that can never pass comes back as a *ladoverify.ReportedPRRefusal
// with its reason; any other error may pass later.
type ladoReportedPRClaimer struct {
	sessions ladoPRClaims
}

func (c ladoReportedPRClaimer) ClaimReportedPR(ctx context.Context, session domain.SessionID, prURL string) error {
	_, err := c.sessions.ClaimPR(ctx, session, prURL, sessionsvc.ClaimPROptions{AllowTakeover: false})
	if err == nil {
		return nil
	}
	if reason := ladoReportedPRRefusalReason(err); reason != "" {
		return &ladoverify.ReportedPRRefusal{Reason: reason, Err: err}
	}
	return err
}

// ladoReportedPRRefusalReason is the reason a claim error refuses a
// reported PR for good, or "" for an error that may pass later: the host or
// the PR not reachable yet (a merge request just opened, a token problem),
// a project that cannot be read now, or any error the claim does not name.
func ladoReportedPRRefusalReason(err error) string {
	var owned ports.PRClaimedByActiveSessionError
	var api *apierr.Error
	switch {
	case errors.Is(err, sessionsvc.ErrSCMUnavailable), errors.Is(err, sessionsvc.ErrPRNotFound):
		// The host's error inside is not the claim's to name.
		return ""
	case errors.As(err, &owned):
		return domain.LadoReportedPROwnedElsewhere
	case errors.Is(err, sessionsvc.ErrProjectMismatch):
		return domain.LadoReportedPROutsideProject
	case errors.Is(err, sessionsvc.ErrPRNotOpen):
		return domain.LadoReportedPRNotOpen
	case errors.Is(err, sessionsvc.ErrInvalidPRRef):
		return domain.LadoReportedPRInvalid
	case errors.Is(err, sessionsvc.ErrSessionNotClaimable), errors.Is(err, sessionsvc.ErrSessionNoWorkspace):
		return domain.LadoReportedPRSessionNotClaimable
	case errors.As(err, &api) && api.Code == "SESSION_TERMINATED":
		return domain.LadoReportedPRSessionNotClaimable
	}
	return ""
}

// ladoReviewRuns reads a worker's review runs.
type ladoReviewRuns interface {
	ListReviewRunsBySession(ctx context.Context, id domain.SessionID) ([]domain.ReviewRun, error)
}

// ladoReviews starts, reads and cancels AO's reviews of an execution's PR.
type ladoReviews struct {
	manager reviewsvc.Manager
	runs    ladoReviewRuns
}

// Trigger asks AO for a review of the PR at the head AO last saw, as a
// person's request that refuses a head reviewed already. AO's refusals
// (a review running, the head reviewed) come back as errors; the next pass
// reads the runs.
func (r ladoReviews) Trigger(ctx context.Context, worker domain.SessionID, prURL string, harness domain.ReviewerHarness) ([]string, error) {
	outcome, err := r.manager.TriggerRequested(ctx, worker, reviewsvc.TriggerRequest{
		Harness: harness, Source: domain.ReviewTriggerManual, PRURL: prURL, RejectReviewedHead: true,
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(outcome.CreatedRuns))
	for _, run := range outcome.CreatedRuns {
		ids = append(ids, run.ID)
	}
	if len(ids) == 0 && outcome.Created && outcome.Run.ID != "" {
		ids = append(ids, outcome.Run.ID)
	}
	return ids, nil
}

func (r ladoReviews) Runs(ctx context.Context, worker domain.SessionID) ([]domain.ReviewRun, error) {
	return r.runs.ListReviewRunsBySession(ctx, worker)
}

func (r ladoReviews) Cancel(ctx context.Context, worker domain.SessionID) error {
	_, err := r.manager.Cancel(ctx, worker)
	return err
}

// ladoPlanRevisions reads LADO's pinned plan revisions.
type ladoPlanRevisions interface {
	LadoPlanRevision(ctx context.Context, id domain.LadoPlanRevisionID) (domain.LadoPlanRevision, bool, error)
}

// ladoApprovedPlans reads the plan an approval pinned from LADO's blobs.
type ladoApprovedPlans struct {
	store ladoPlanRevisions
	blobs *ladoblob.Store
}

// ApprovedPlan parses the revision's pinned plan. Its problems were read
// before the approval, so only a plan without the front matter LADO reads
// fails.
func (p ladoApprovedPlans) ApprovedPlan(ctx context.Context, id domain.LadoPlanRevisionID) (domain.LadoPlan, error) {
	rev, ok, err := p.store.LadoPlanRevision(ctx, id)
	if err != nil {
		return domain.LadoPlan{}, fmt.Errorf("read plan revision %s: %w", id, err)
	}
	if !ok {
		return domain.LadoPlan{}, fmt.Errorf("plan revision %s not found", id)
	}
	content, err := p.blobs.Get(rev.SHA256, domain.LadoPlanMaxBytes)
	if err != nil {
		return domain.LadoPlan{}, fmt.Errorf("read the pinned plan of revision %s: %w", id, err)
	}
	plan, _ := domain.ParseLadoPlan(content, domain.LadoPlanExpectations{})
	if len(plan.AffectedPaths) == 0 {
		return domain.LadoPlan{}, fmt.Errorf("the pinned plan of revision %s has no affected paths", id)
	}
	return plan, nil
}

// ladoVerifyClients reaches a repository's host on the host's token chain,
// stored tokens included, as LADO's tasks do.
type ladoVerifyClients struct {
	clients *ladoRepoClients
}

func (c ladoVerifyClients) ForRepo(ctx context.Context, repo domain.TrackerRepo) (ports.LadoRepoClient, error) {
	return c.clients.ForRepo(ctx, repo, "")
}

// ladoVerifySender tells a worker what failed as the daemon.
type ladoVerifySender struct {
	sender ladoMessageSender
}

func (s ladoVerifySender) Send(ctx context.Context, id domain.SessionID, message string) error {
	return s.sender.Send(ctx, id, message, nil)
}

// ladoMergeGated is AO's PR action service, whose merge asks LADO's gate.
type ladoMergeGated interface {
	SetMergeGate(ports.LadoMergeGate)
}

// installLadoMergeGate makes AO's merge route ask the verification loop's
// merge gate, so a LADO execution's PR merges only at a head whose
// integration the developer approved, and gives the loop AO's SCM reader,
// which integration approvals read PR heads with. The daemon calls it once
// the PR action service exists. Without an SCM provider AO merges nothing
// and LADO approves nothing.
func installLadoMergeGate(actions prsvc.ActionManager, reader *scmmulti.Provider, verify *ladoverify.Service) {
	if verify == nil {
		return
	}
	if gated, ok := actions.(ladoMergeGated); ok {
		gated.SetMergeGate(verify)
	}
	if reader != nil {
		verify.SetLiveHeads(ladoLiveHeads{reader: reader})
	}
}

// ladoPRReader reads PRs from their hosts: AO's SCM reader.
type ladoPRReader interface {
	FetchPullRequests(ctx context.Context, refs []ports.SCMPRRef) ([]ports.SCMObservation, error)
}

// ladoLiveHeads reads a PR from its host as AO's merge reads it: its head,
// target branch and state.
type ladoLiveHeads struct {
	reader ladoPRReader
}

func (h ladoLiveHeads) LivePR(ctx context.Context, pr domain.PullRequest) (ladoverify.LivePR, error) {
	ref, ok := prsvc.LadoSCMRef(pr)
	if !ok {
		return ladoverify.LivePR{}, fmt.Errorf("read pull request %s: its repository or number is unknown", pr.URL)
	}
	observations, err := h.reader.FetchPullRequests(ctx, []ports.SCMPRRef{ref})
	if err != nil {
		return ladoverify.LivePR{}, fmt.Errorf("read pull request %s: %w", pr.URL, err)
	}
	if len(observations) != 1 || !observations[0].Fetched || observations[0].PR.Number != pr.Number || observations[0].PR.HeadSHA == "" {
		return ladoverify.LivePR{}, fmt.Errorf("read pull request %s: the host did not return its head", pr.URL)
	}
	live := observations[0].PR
	return ladoverify.LivePR{
		HeadSHA:      live.HeadSHA,
		TargetBranch: live.TargetBranch,
		Merged:       live.Merged || live.State == string(domain.PRStateMerged),
		Closed:       live.Closed || live.State == string(domain.PRStateClosed),
	}, nil
}
