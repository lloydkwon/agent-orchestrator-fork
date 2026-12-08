package ntfy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// Approvals reads what may wait for the owner's approval with the store reads
// service/ladonotify tells the orchestrator from (*store.Store): the projects
// with a pinned plan revision or a run, and a project's tasks with their
// plan, queue and execution facts.
type Approvals interface {
	ListLadoPlanRevisionNoticeFacts(ctx context.Context, since time.Time) ([]domain.LadoPlanRevisionNoticeFact, error)
	ListLadoProjectsWithRunsSince(ctx context.Context, since time.Time) ([]domain.ProjectID, error)
	ListLadoTasks(ctx context.Context, projectID domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error)
}

// approvalWait is one approval the owner can give now, under the key that
// tells it only once.
type approvalWait struct {
	key     string
	message message
}

// pollApprovals publishes each plan revision and each set of PR heads that
// started waiting for the owner's approval since the last poll
// (agent-orchestrator-fork#106). Until one poll reads everything, polls only
// mark what waits: an approval that waited when the daemon started is not
// news.
func (d *Dispatcher) pollApprovals(ctx context.Context, now time.Time) {
	if d.deps.Approvals == nil {
		return
	}
	waits, complete := d.waitingApprovals(ctx, now)
	d.mu.Lock()
	started := d.approvalsStarted
	var fresh []message
	for _, w := range waits {
		if d.toldApprovals[w.key] {
			continue
		}
		d.toldApprovals[w.key] = true
		if started {
			fresh = append(fresh, w.message)
		}
	}
	if complete {
		d.approvalsStarted = true
	}
	d.mu.Unlock()
	for _, m := range fresh {
		m.Click = d.cfg.Click
		d.publish(ctx, m)
	}
}

// waitingApprovals lists the approvals that wait now; complete is false when
// a read failed, so some may be missing.
func (d *Dispatcher) waitingApprovals(ctx context.Context, now time.Time) ([]approvalWait, bool) {
	projects, complete := d.approvalProjects(ctx)
	var waits []approvalWait
	for _, project := range projects {
		tasks, err := d.deps.Approvals.ListLadoTasks(ctx, project, false)
		if err != nil {
			d.deps.Log.Warn("ntfy could not read a project's LADO tasks", "project", project, "err", err)
			complete = false
			continue
		}
		for _, task := range tasks {
			if w, ok := approvalWaitOf(task, now); ok {
				waits = append(waits, w)
			}
		}
	}
	return waits, complete
}

// approvalProjects lists the projects where an approval can wait: those with
// a pinned plan revision or a run. complete is false when a read failed.
func (d *Dispatcher) approvalProjects(ctx context.Context) ([]domain.ProjectID, bool) {
	// The zero time reads them all: a run started long ago can still push a
	// new head that waits.
	var since time.Time
	complete := true
	revisions, err := d.deps.Approvals.ListLadoPlanRevisionNoticeFacts(ctx, since)
	if err != nil {
		d.deps.Log.Warn("ntfy could not read the LADO plan revisions", "err", err)
		complete = false
	}
	withRuns, err := d.deps.Approvals.ListLadoProjectsWithRunsSince(ctx, since)
	if err != nil {
		d.deps.Log.Warn("ntfy could not read the LADO projects with runs", "err", err)
		complete = false
	}
	projects := make([]domain.ProjectID, 0, len(revisions)+len(withRuns))
	for _, rev := range revisions {
		projects = append(projects, rev.ProjectID)
	}
	projects = append(projects, withRuns...)
	slices.Sort(projects)
	return slices.Compact(projects), complete
}

// approvalWaitOf is the approval a task waits for now, if any: its latest
// plan revision, valid and not approved yet, once per revision and its
// sha256, or its run's verified PR heads, once per set of heads, so a head
// pushed after a review waits again. The message names the project, the
// issue and the revision number only.
func approvalWaitOf(task domain.LadoTask, now time.Time) (approvalWait, bool) {
	project, issue := string(task.ProjectID), issueNumber(task.IssueRef)
	switch task.StateAt(now) {
	case domain.LadoTaskPlanned:
		rev := task.Plan.Latest
		if !rev.Valid() {
			return approvalWait{}, false
		}
		return approvalWait{
			key: fmt.Sprintf("plan:%s:%s:%s", task.ID, rev.ID, rev.SHA256),
			message: message{
				Title:    headline("📝", project, issue, "계획 승인 대기"),
				Message:  fmt.Sprintf("계획 %d판이 승인을 기다립니다", rev.Number),
				Priority: priorityHigh,
			},
		}, true
	case domain.LadoTaskIntegrationPending:
		e := task.Execution
		return approvalWait{
			key: fmt.Sprintf("integration:%s:%s", e.SessionID, prHeads(e)),
			message: message{
				Title:    headline("✅", project, issue, "통합 승인 대기"),
				Message:  "검증을 마친 PR 이 통합 승인을 기다립니다",
				Priority: priorityHigh,
			},
		}, true
	}
	return approvalWait{}, false
}

// prHeads names the head of each PR the run tracks, in merge order.
func prHeads(e domain.LadoExecution) string {
	prs := e.TrackedPRs()
	heads := make([]string, 0, len(prs))
	for _, pr := range prs {
		heads = append(heads, pr.PR.HeadSHA)
	}
	return strings.Join(heads, ",")
}
