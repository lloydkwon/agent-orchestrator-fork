package ladotask

// What LADO's dispatcher reads from a task before it starts the task's worker
// (docs/LJY-PRD/TDD.md §5.3): the issue as it reads now, and the plan and
// issue the developer approved, as LADO pinned them.

import (
	"context"
	"fmt"
	"runtime"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// IssueCheck is a task's issue as it reads now.
type IssueCheck struct {
	// SHA256 hashes the issue's snapshot with its trusted comments, made as
	// a plan request makes it, so it equals the revision's
	// IssueSnapshotSHA256 while the issue and those comments are unchanged.
	SHA256 string
	State  domain.NormalizedIssueState
}

// IssueCheck reads the task's issue and its comments now and records what it
// saw on the task, so a closed issue shows on the task. A failed read is
// wrapped with the task; the clients keep their tokens to themselves, so it
// carries what the tracker answered and never a token.
func (s *Service) IssueCheck(ctx context.Context, task domain.LadoTask) (IssueCheck, error) {
	issue, comments, err := s.readIssueWithComments(ctx, task)
	if err != nil {
		return IssueCheck{}, fmt.Errorf("check the issue of task %s: %w", task.ID, err)
	}
	snapshot, _ := domain.NewLadoIssueSnapshot(task.IssueRef, issue.Title, issue.Body, comments)
	return IssueCheck{SHA256: snapshot.SHA256(), State: issue.State}, nil
}

// RunInput is what a worker starts from. The dispatcher writes the prompt.
type RunInput struct {
	// PlanText is the approved revision's pinned plan file, front matter and
	// body, byte for byte.
	PlanText string
	// PlanFile is the read-only copy of PlanText that workers read again
	// after their context is summarized, <DataDir>/lado/runs/<revision>/plan.md
	// (plan_file.go); empty without a data dir.
	PlanFile string
	// IssueContext is the issue snapshot the revision was planned from,
	// rendered as the orchestrator's issue file: every text in its own fence.
	IssueContext string
	Revision     domain.LadoPlanRevision
	Approval     domain.LadoPlanApproval
	Snapshot     domain.LadoPolicySnapshot
	// HeavyMaxRuns is how many heavy builds and tests run at once on this
	// computer (LJY981008 fork #257, here #118), the dispatch settings
	// resolved on its cores when the input is read
	// (domain.LadoDispatchSettings.HeavyRunsFor). 0 is off: the prompt then
	// says nothing of turns.
	HeavyMaxRuns int
}

// numCPU is this computer's cores, which the automatic heavy run setting is
// resolved on; a variable so tests can pick them.
var numCPU = runtime.NumCPU

// RunInput reads the inputs of the task's newest approval from what LADO
// pinned. It never reads the issue again: the worker starts from the issue
// the plan was made from, which a dispatch compares with IssueCheck first.
func (s *Service) RunInput(ctx context.Context, task domain.LadoTask) (RunInput, error) {
	approval := task.Plan.Approval
	if approval.ID == "" {
		return RunInput{}, fmt.Errorf("task %s has no approved plan", task.ID)
	}
	rev, ok, err := s.deps.Store.LadoPlanRevision(ctx, approval.RevisionID)
	if err != nil {
		return RunInput{}, fmt.Errorf("read plan revision %s: %w", approval.RevisionID, err)
	}
	if !ok || rev.SHA256 != approval.SHA256 {
		return RunInput{}, fmt.Errorf("approval %s names no pinned revision %s", approval.ID, approval.RevisionID)
	}
	plan, err := s.deps.Blobs.Get(rev.SHA256, domain.LadoPlanMaxBytes)
	if err != nil {
		return RunInput{}, fmt.Errorf("read the pinned plan of revision %s: %w", rev.ID, err)
	}
	var planFile string
	if s.deps.DataDir != "" {
		// The file is a copy of the plan the prompt carries: one LADO cannot
		// write leaves the prompt without its path and never holds the run.
		if planFile, err = writePlanFile(s.deps.DataDir, rev.ID, plan); err != nil {
			s.deps.Log.Warn("LADO could not keep the plan file a worker reads again; the worker starts without it",
				"task", task.ID, "revision", rev.ID, "err", err)
			planFile = ""
		}
	}
	// The revision keeps the hash of its request's issue snapshot.
	issue, err := s.pinnedIssue(rev.IssueSnapshotSHA256)
	if err != nil {
		return RunInput{}, fmt.Errorf("read the pinned issue of revision %s: %w", rev.ID, err)
	}
	snapshot, ok, err := s.deps.Store.LadoPolicySnapshot(ctx, approval.ID)
	if err != nil {
		return RunInput{}, fmt.Errorf("read the rule snapshot of approval %s: %w", approval.ID, err)
	}
	if !ok {
		return RunInput{}, fmt.Errorf("approval %s has no rule snapshot", approval.ID)
	}
	// The snapshot counts the trusted comments it left out, not the
	// untrusted ones.
	selection := domain.LadoCommentSelection{Omitted: issue.OmittedComments}
	return RunInput{
		PlanText:     string(plan),
		PlanFile:     planFile,
		IssueContext: renderIssueFile(task, issue, rev.IssueSnapshotSHA256, selection),
		Revision:     rev,
		Approval:     approval,
		Snapshot:     snapshot,
		HeavyMaxRuns: s.heavyMaxRuns(ctx, task),
	}, nil
}

// heavyMaxRuns resolves the heavy run turns of the dispatch settings on this
// computer's cores. Settings LADO cannot read count as the defaults, which
// are automatic: the prompt only tells the worker about the turns, and the
// hook and the wrapper read the policy file, so a failed read never holds the
// run.
func (s *Service) heavyMaxRuns(ctx context.Context, task domain.LadoTask) int {
	settings, err := s.deps.Store.LadoDispatchSettings(ctx)
	if err != nil {
		s.deps.Log.Warn("LADO could not read the dispatch settings for a worker's prompt; it names the automatic number of heavy runs",
			"task", task.ID, "err", err)
		settings = domain.DefaultLadoDispatchSettings()
	}
	return settings.HeavyRunsFor(numCPU())
}

// RevisionPaths returns the affected_paths of a pinned plan revision, read
// from its pinned file: what the dispatcher compares a queued task's paths
// with when another task's run of that revision is live.
func (s *Service) RevisionPaths(ctx context.Context, id domain.LadoPlanRevisionID) ([]string, error) {
	plan, err := s.pinnedPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	return plan.AffectedPaths, nil
}

// pinnedPlan reads a plan revision from its pinned file.
func (s *Service) pinnedPlan(ctx context.Context, id domain.LadoPlanRevisionID) (domain.LadoPlan, error) {
	rev, ok, err := s.deps.Store.LadoPlanRevision(ctx, id)
	if err != nil {
		return domain.LadoPlan{}, fmt.Errorf("read plan revision %s: %w", id, err)
	}
	if !ok {
		return domain.LadoPlan{}, fmt.Errorf("plan revision %s not found", id)
	}
	content, err := s.deps.Blobs.Get(rev.SHA256, domain.LadoPlanMaxBytes)
	if err != nil {
		return domain.LadoPlan{}, fmt.Errorf("read the pinned plan of revision %s: %w", id, err)
	}
	plan, _ := domain.ParseLadoPlan(content, domain.LadoPlanExpectations{})
	return plan, nil
}
