package ladoverify

// LADO fork (#31, docs/LJY-PRD/adr/0015-merge-on-integration-approval.md):
// what LADO recommends for an integration approval, approve and merge now
// or approve only, and why. The approval's dry run shows it and the
// approval records it with the mode the developer chose.
//
//   - A head with pre-merge production database SQL LADO has not applied
//     merges now, and only now: LADO applies the SQL and then merges
//     (ADR 0013).
//   - Approve only when a LADO task of the project imported before this one
//     (its task created earlier) has not merged and its open PR changes a
//     path this approval's heads change or their plan names, by the rule
//     base_overlap withdraws an approval by (OverlapPaths).
//   - Approve only when another approved PR of the project waits to be
//     merged (approve only, or a merge that stopped), so this one does not
//     go in first.
//   - Approve only when the project marks a merge into its base branch as a
//     deploy (LadoProjectSettings.MergeDeploys).
//   - Approve only, as unknown, when LADO cannot read what it needs.
//   - Merge now otherwise.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ProjectTasks lists a project's LADO tasks with their executions
// (*store.Store), for the recommendation.
type ProjectTasks interface {
	ListLadoTasks(ctx context.Context, projectID domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error)
}

// recommendation is what mergeRecommendation found: the recommendation and,
// in the order of the approval's PRs, whether each head has pre-merge SQL
// LADO has not applied, and whether LADO could not read that.
type recommendation struct {
	domain.LadoMergeRecommendation
	dbChange []bool
	// dbUnknown marks the heads whose pre-merge SQL LADO could not read:
	// the approval refuses them, since the SQL decides who merges.
	dbUnknown []bool
}

// mergeRecommendation computes LADO's recommendation for approving the
// heads of results (execs and inputs in the same order) of exec. A read
// that fails adds the unknown reason once and is logged.
func (s *Service) mergeRecommendation(ctx context.Context, exec domain.LadoExecution, results []ApprovePRResult, inputs []headInputs) recommendation {
	var reasons []domain.LadoMergeReason
	unknown := func(what string, err error) {
		s.deps.Log.Warn("LADO could not compute its merge recommendation; it recommends approving only", "session", exec.SessionID, "what", what, "err", redactedErrorLine(err))
		if !slices.ContainsFunc(reasons, func(r domain.LadoMergeReason) bool { return r.Code == domain.LadoMergeReasonUnknown }) {
			reasons = append(reasons, domain.LadoMergeReason{Code: domain.LadoMergeReasonUnknown})
		}
	}
	dbChange := make([]bool, len(results))
	dbUnknown := make([]bool, len(results))
	for i, result := range results {
		pending, err := s.dbChangesPending(ctx, domain.LadoIntegrationApproval{ExecutionSessionID: exec.SessionID}, result.Verification.HeadSHA)
		if err != nil {
			unknown("database changes", err)
			dbUnknown[i] = true
			continue
		}
		dbChange[i] = len(pending) > 0
	}
	if slices.Contains(dbChange, true) {
		reasons = append(reasons, domain.LadoMergeReason{Code: domain.LadoMergeReasonDBChange})
	}
	if len(inputs) == 0 {
		return recommendation{domain.LadoRecommendMerge(reasons), dbChange, dbUnknown}
	}
	task := inputs[0].task
	settings, err := s.deps.Store.LadoProjectSettings(ctx, task.ProjectID)
	switch {
	case err != nil:
		unknown("project settings", err)
	case settings.MergeDeploys:
		reasons = append(reasons, domain.LadoMergeReason{Code: domain.LadoMergeReasonMergeDeploys})
	}
	others, err := s.otherTaskReasons(ctx, exec, task, results, inputs)
	if err != nil {
		unknown("other tasks", err)
	}
	reasons = append(reasons, others...)
	return recommendation{domain.LadoRecommendMerge(reasons), dbChange, dbUnknown}
}

// otherTaskReasons returns the reasons the project's other tasks give: an
// approved PR waiting to be merged, and an earlier task's open PR that
// changes the same paths. Without ProjectTasks it cannot tell.
func (s *Service) otherTaskReasons(ctx context.Context, exec domain.LadoExecution, self domain.LadoTask, results []ApprovePRResult, inputs []headInputs) ([]domain.LadoMergeReason, error) {
	if s.deps.ProjectTasks == nil {
		return nil, errNoProjectTasks
	}
	tasks, err := s.deps.ProjectTasks.ListLadoTasks(ctx, self.ProjectID, false)
	if err != nil {
		return nil, err
	}
	var reasons []domain.LadoMergeReason
	var mine *changedPaths
	var problems []error
	for _, other := range otherTaskPRs(tasks, self.ID, exec.SessionID) {
		if other.pr.Integration.HeadApproved && other.pr.Integration.MergeState.Requestable() {
			reasons = append(reasons, taskReason(domain.LadoMergeReasonApprovedWaiting, other.task, other.pr, nil))
			continue
		}
		if !other.earlierThan(self) {
			continue
		}
		if mine == nil {
			paths, err := s.approvalPaths(ctx, results, inputs)
			if err != nil {
				return reasons, err
			}
			mine = &paths
		}
		theirs, err := s.prPaths(ctx, other.exec)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if reason, ok := other.overlapWith(theirs, *mine); ok {
			reasons = append(reasons, reason)
		}
	}
	if len(problems) > 0 {
		return reasons, problems[0]
	}
	return reasons, nil
}

// errNoProjectTasks says the service was wired without ProjectTasks.
var errNoProjectTasks = errors.New("LADO cannot list the project's tasks")

// otherTaskPR is an open PR the current execution of another task of the
// project tracks: exec is that execution with pr as its PR. The
// recommendation and the merge order (mergeorder.go, #115) both read the
// project's other tasks through it, so their rules cannot drift apart.
type otherTaskPR struct {
	task domain.LadoTask
	exec domain.LadoExecution
	pr   domain.LadoExecutionTrackedPR
}

// otherTaskPRs returns the open PRs of the current executions of the tasks
// other than self, session's own execution left out, in the tasks' order
// and each execution's PR order.
func otherTaskPRs(tasks []domain.LadoTask, self domain.LadoTaskID, session domain.SessionID) []otherTaskPR {
	var prs []otherTaskPR
	for _, task := range tasks {
		if task.ID == self {
			continue
		}
		other, ok := task.CurrentExecution()
		if !ok || other.SessionID == session {
			continue
		}
		for _, pr := range openTrackedPRs(other) {
			prs = append(prs, otherTaskPR{task: task, exec: withTrackedPR(other, pr), pr: pr})
		}
	}
	return prs
}

// earlierThan reports whether the PR is one self waits behind when their
// paths overlap: its task was imported before self and it has a head to
// compare.
func (p otherTaskPR) earlierThan(self domain.LadoTask) bool {
	return p.task.CreatedAt.Before(self.CreatedAt) && p.pr.PR.HeadSHA != ""
}

// overlapWith returns the earlier_overlap reason naming the PR when the
// paths it changes (theirs) overlap mine (OverlapPaths).
func (p otherTaskPR) overlapWith(theirs []string, mine changedPaths) (domain.LadoMergeReason, bool) {
	overlap := OverlapPaths(theirs, mine.changed, mine.affected, mine.ignore)
	if len(overlap) == 0 {
		return domain.LadoMergeReason{}, false
	}
	return taskReason(domain.LadoMergeReasonEarlierOverlap, p.task, p.pr, overlap), true
}

// taskReason is a reason of code naming another task's PR.
func taskReason(code string, task domain.LadoTask, pr domain.LadoExecutionTrackedPR, paths []string) domain.LadoMergeReason {
	reason := domain.LadoMergeReason{Code: code, TaskID: task.ID, PRURL: pr.PR.URL, PRNumber: pr.PR.Number}
	if ref, err := domain.ParseLadoIssueRef(task.IssueRef); err == nil {
		reason.Issue = domain.LadoIssueNumber(ref)
	}
	if len(paths) > 0 {
		sorted := slices.Sorted(slices.Values(paths))
		reason.Paths = sorted[:min(len(sorted), domain.LadoMergeReasonPathsMax)]
	}
	return reason
}

// changedPaths are the paths an approval's heads change from the project
// root, the globs their plan names and the project's ignore globs.
type changedPaths struct {
	changed, affected, ignore []string
}

// approvalPaths returns what the approval's heads change.
func (s *Service) approvalPaths(ctx context.Context, results []ApprovePRResult, inputs []headInputs) (changedPaths, error) {
	var paths changedPaths
	for i, in := range inputs {
		in.head = results[i].Verification.HeadSHA
		changed, err := s.headPaths(ctx, in)
		if err != nil {
			return paths, err
		}
		paths.changed = append(paths.changed, changed...)
		paths.affected = append(paths.affected, in.plan.AffectedPaths...)
		paths.ignore = append(paths.ignore, in.ignore...)
	}
	return paths, nil
}

// prPaths returns the paths an execution's PR head changes from its target,
// from the project root.
func (s *Service) prPaths(ctx context.Context, exec domain.LadoExecution) ([]string, error) {
	in, err := s.headInputs(ctx, exec, false)
	if err != nil {
		return nil, err
	}
	return s.headPaths(ctx, in)
}

// headPaths returns the paths in.head changes since its merge base with the
// remote-tracking target, from the project root.
func (s *Service) headPaths(ctx context.Context, in headInputs) ([]string, error) {
	head := strings.ToLower(in.head)
	base, err := s.deps.Git.MergeBase(ctx, in.dir, "refs/remotes/"+in.baseRemote+"/"+in.target, head)
	if err != nil {
		return nil, err
	}
	changed, err := s.deps.Git.ChangedPaths(ctx, in.dir, base, head)
	if err != nil {
		return nil, err
	}
	return PrefixPaths(in.prefix, changed), nil
}
