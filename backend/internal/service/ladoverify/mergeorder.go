package ladoverify

// LADO fork (#115, docs/LJY-PRD/TDD.md §3.2 and §3.3): which executions wait
// behind an earlier task of their project, for the merge readiness verdict
// (service/ladomergeverdict). An execution is held when a task of the
// project imported before its own has an open PR that changes a path the
// execution's open PR heads change or its plan names. It is the
// recommendation's earlier_overlap (recommend.go), read through the same
// functions, with two differences:
//
//   - An earlier PR that is approved and waits to be merged holds a later
//     task too. The recommendation names such a PR approved_waiting and does
//     not compare its paths, so following it alone would free the later task
//     the moment the earlier one is approved without merging.
//   - It is read on every session list, so it reads only what the paths
//     need (orderInputs, not headInputs, which starts git in each worker
//     worktree) and keeps what it read of a PR head for mergeOrderTTL.
//
// It never fetches a head. The integration approval and the verification
// read their paths as before, past this memo.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	// mergeOrderTTL is how long what EarlierOverlaps read of a PR head
	// stands. The head is in the key, yet the paths it changes can still
	// shrink: a head that merged another branch changes fewer once that
	// branch lands on the target and the merge base moves.
	mergeOrderTTL = 10 * time.Minute
	// mergeOrderMax caps the PR heads kept and the failures remembered as
	// logged; past it each starts over.
	mergeOrderMax = 512
)

// mergeOrderKey names one PR head of one execution and the branch it merges
// into.
type mergeOrderKey struct {
	session             domain.SessionID
	prURL, head, target string
}

// mergeOrderPaths is what EarlierOverlaps read of one PR head: the paths it
// changes from the project root and, once it was read as its execution's own
// PR (planRead), the globs the approved plan names.
type mergeOrderPaths struct {
	changed  []string
	affected []string
	planRead bool
	at       time.Time
}

// mergeOrderMemo keeps the reads of PR heads that worked and the failures
// already logged.
type mergeOrderMemo struct {
	mu     sync.Mutex
	paths  map[mergeOrderKey]mergeOrderPaths
	warned map[string]bool
}

// get returns the read of key unless it is mergeOrderTTL old.
func (m *mergeOrderMemo) get(key mergeOrderKey, now time.Time) (mergeOrderPaths, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	read, ok := m.paths[key]
	if !ok || now.Sub(read.at) >= mergeOrderTTL {
		return mergeOrderPaths{}, false
	}
	return read, true
}

func (m *mergeOrderMemo) put(key mergeOrderKey, read mergeOrderPaths) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, known := m.paths[key]; m.paths == nil || (!known && len(m.paths) >= mergeOrderMax) {
		m.paths = map[mergeOrderKey]mergeOrderPaths{}
	}
	m.paths[key] = read
}

// firstFailure reports whether the failure named key was not logged yet,
// and remembers it.
func (m *mergeOrderMemo) firstFailure(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.warned[key] {
		return false
	}
	if m.warned == nil || len(m.warned) >= mergeOrderMax {
		m.warned = map[string]bool{}
	}
	m.warned[key] = true
	return true
}

// EarlierOverlaps returns, of execs, the executions of project that wait
// behind an earlier task: held names the first earlier PR whose paths
// overlap, as the earlier_overlap reason the recommendation gives. An
// execution LADO could not read is in unread instead, and err says that the
// project's tasks could not be listed, so nothing is known of any of them.
// The tasks are listed once and the project's ignore globs read at most
// once. An execution with no open PR, or with no earlier task's open PR,
// reads nothing more.
func (s *Service) EarlierOverlaps(ctx context.Context, project domain.ProjectID, execs []domain.LadoExecution) (held map[domain.SessionID]domain.LadoMergeReason, unread map[domain.SessionID]error, err error) {
	tasks, err := s.orderTasks(ctx, project)
	if err != nil {
		s.warnOrderUnread(ctx, "project\x00"+string(project), err,
			"LADO could not list a project's tasks for the merge order; its executions that wait for the developer show as unreadable", "project", project)
		return nil, nil, err
	}
	ignore := sync.OnceValues(func() ([]string, error) {
		settings, err := s.deps.Store.LadoProjectSettings(ctx, project)
		if err != nil {
			return nil, fmt.Errorf("read the project's LADO settings: %w", err)
		}
		return settings.OverlapIgnoreOrDefault(), nil
	})
	held, unread = map[domain.SessionID]domain.LadoMergeReason{}, map[domain.SessionID]error{}
	for _, exec := range execs {
		reason, found, err := s.earlierOverlap(ctx, tasks, exec, ignore)
		switch {
		case found:
			held[exec.SessionID] = reason
		case err != nil:
			unread[exec.SessionID] = err
		}
	}
	return held, unread, nil
}

// orderTasks lists the project's tasks as the recommendation does.
func (s *Service) orderTasks(ctx context.Context, project domain.ProjectID) ([]domain.LadoTask, error) {
	if s.deps.ProjectTasks == nil {
		return nil, errNoProjectTasks
	}
	return s.deps.ProjectTasks.ListLadoTasks(ctx, project, false)
}

// earlierOverlap returns the reason exec waits behind an earlier task of
// tasks, if it does. An earlier PR that overlaps holds exec even when
// another one could not be read; without one, the first read that failed is
// the error.
func (s *Service) earlierOverlap(ctx context.Context, tasks []domain.LadoTask, exec domain.LadoExecution, ignore func() ([]string, error)) (domain.LadoMergeReason, bool, error) {
	own := openTrackedPRs(exec)
	if len(own) == 0 {
		return domain.LadoMergeReason{}, false, nil
	}
	self, err := s.orderTask(ctx, tasks, exec)
	if err != nil {
		return domain.LadoMergeReason{}, false, s.ownOrderUnread(ctx, exec, err)
	}
	var earlier []otherTaskPR
	for _, other := range otherTaskPRs(tasks, self.ID, exec.SessionID) {
		if other.earlierThan(self) {
			earlier = append(earlier, other)
		}
	}
	if len(earlier) == 0 {
		return domain.LadoMergeReason{}, false, nil
	}
	mine, err := s.orderOwnPaths(ctx, self, exec, own, ignore)
	if err != nil {
		return domain.LadoMergeReason{}, false, s.ownOrderUnread(ctx, exec, err)
	}
	var problem error
	for _, other := range earlier {
		theirs, err := s.orderPaths(ctx, other.task, other.exec, false)
		// A PR in a repository that is no child repository of the workspace
		// changes no path of the project.
		var elsewhere *prRepoNotInWorkspaceError
		switch {
		case errors.As(err, &elsewhere):
			continue
		case err != nil:
			if unread := s.earlierOrderUnread(ctx, exec, other, err); problem == nil {
				problem = unread
			}
			continue
		}
		if reason, ok := other.overlapWith(theirs.changed, mine); ok {
			return reason, true, nil
		}
	}
	return domain.LadoMergeReason{}, false, problem
}

// orderTask returns the task of exec: the listed one or, for a task the
// list leaves out (a cancelled one), the stored one, as the recommendation
// reads it.
func (s *Service) orderTask(ctx context.Context, tasks []domain.LadoTask, exec domain.LadoExecution) (domain.LadoTask, error) {
	for _, task := range tasks {
		if task.ID == exec.TaskID {
			return task, nil
		}
	}
	task, ok, err := s.deps.Tasks.LadoTask(ctx, exec.TaskID)
	switch {
	case err != nil:
		return domain.LadoTask{}, fmt.Errorf("read task %s: %w", exec.TaskID, err)
	case !ok:
		return domain.LadoTask{}, fmt.Errorf("task %s not found", exec.TaskID)
	}
	return task, nil
}

// orderOwnPaths returns what the open PRs of exec change, the globs its
// plan names and the project's ignore globs: what approvalPaths returns for
// an approval of them all.
func (s *Service) orderOwnPaths(ctx context.Context, self domain.LadoTask, exec domain.LadoExecution, own []domain.LadoExecutionTrackedPR, ignore func() ([]string, error)) (changedPaths, error) {
	var mine changedPaths
	var err error
	if mine.ignore, err = ignore(); err != nil {
		return changedPaths{}, err
	}
	for _, pr := range own {
		read, err := s.orderPaths(ctx, self, withTrackedPR(exec, pr), true)
		if err != nil {
			return changedPaths{}, err
		}
		mine.changed = append(mine.changed, read.changed...)
		mine.affected = append(mine.affected, read.affected...)
	}
	return mine, nil
}

// orderPaths returns what the PR head of exec (withTrackedPR) of task
// changes and, with plan, the globs the execution's approved plan names.
// A read that worked is kept by mergeOrderKey for mergeOrderTTL: a kept one
// asks neither git nor the store. A failed read is never kept.
func (s *Service) orderPaths(ctx context.Context, task domain.LadoTask, exec domain.LadoExecution, plan bool) (mergeOrderPaths, error) {
	target := cmp.Or(exec.PR.TargetBranch, exec.BaseBranch)
	key := mergeOrderKey{session: exec.SessionID, prURL: exec.PR.URL, head: strings.ToLower(exec.PR.HeadSHA), target: target}
	now := s.now()
	read, kept := s.order.get(key, now)
	if kept && (read.planRead || !plan) {
		return read, nil
	}
	if plan {
		approved, err := s.deps.Plans.ApprovedPlan(ctx, exec.PlanRevisionID)
		if err != nil {
			return mergeOrderPaths{}, fmt.Errorf("read the approved plan: %w", err)
		}
		read.affected, read.planRead = approved.AffectedPaths, true
	}
	if !kept {
		in, err := s.orderInputs(ctx, task, exec, target)
		if err != nil {
			return mergeOrderPaths{}, err
		}
		if read.changed, err = s.headPaths(ctx, in); err != nil {
			return mergeOrderPaths{}, err
		}
		read.at = now
	}
	s.order.put(key, read)
	return read, nil
}

// orderInputs fills what headPaths reads of the PR head of exec: where its
// repository is (verifyRepo), the branch it merges into and the remote that
// branch is tracked on, by headInputs' rules. It leaves out what only a
// verification needs: the worktree (readOwner runs git in each worker
// worktree), the plan, the validators and the check commands.
func (s *Service) orderInputs(ctx context.Context, task domain.LadoTask, exec domain.LadoExecution, target string) (headInputs, error) {
	in := headInputs{head: exec.PR.HeadSHA, target: target}
	switch {
	case in.head == "":
		return in, errors.New("the PR has no head yet")
	case in.target == "":
		return in, errors.New("the PR has no target branch yet")
	}
	place, err := s.verifyRepo(ctx, task, exec.SessionID, exec.PR.URL)
	if err != nil {
		return in, err
	}
	in.dir, in.prefix = place.dir, place.relative
	in.baseRemote = cmp.Or(exec.BaseRemote, "origin")
	if place.crossRepo {
		_, in.baseRemote = s.resolveBase(ctx, place.dir, place.configured, false)
	}
	return in, nil
}

// ownOrderUnread logs, once per execution and cause, that LADO could not
// read what exec itself changes, and returns the error with what it read.
func (s *Service) ownOrderUnread(ctx context.Context, exec domain.LadoExecution, err error) error {
	s.warnOrderUnread(ctx, string(exec.SessionID)+"\x00own", err,
		"LADO could not read what an execution changes for the merge order; its session shows as unreadable", "session", exec.SessionID)
	return fmt.Errorf("read what the execution changes: %w", err)
}

// earlierOrderUnread logs, once per execution, earlier PR and cause, that
// LADO could not read an earlier task's PR, and returns the error naming
// that task and PR.
func (s *Service) earlierOrderUnread(ctx context.Context, exec domain.LadoExecution, earlier otherTaskPR, err error) error {
	s.warnOrderUnread(ctx, string(exec.SessionID)+"\x00"+earlier.pr.PR.URL, err,
		"LADO could not read the pull request of an earlier task for the merge order; the later execution's session shows as unreadable",
		"session", exec.SessionID, "earlierTask", earlier.task.ID, "earlierIssue", earlier.task.IssueRef, "earlierPR", earlier.pr.PR.URL)
	return fmt.Errorf("read pull request %s of the earlier task %s: %w", earlier.pr.PR.URL, earlier.task.ID, err)
}

// warnOrderUnread logs message with attrs and the error once per subject
// and error line. A request that ended says nothing about the read.
func (s *Service) warnOrderUnread(ctx context.Context, subject string, err error, message string, attrs ...any) {
	if ctx.Err() != nil {
		return
	}
	line := redactedErrorLine(err)
	if s.order.firstFailure(subject + "\x00" + line) {
		s.deps.Log.Warn(message, append(attrs, "err", line)...)
	}
}
