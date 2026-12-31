// Package ladomergeverdict reads whether LADO executions can merge now
// (#115, LJY 포크 PR 274·279, docs/LJY-PRD/TDD.md §3.2): the rule is
// domain.LadoMergeVerdictOf, the pre-merge SQL left on approved heads is
// asked the way the merge gate asks it (ladoverify dbChangesPending), and an
// execution a person acts on next waits behind an earlier task whose open PR
// changes the same paths (MergeOrder).
package ladomergeverdict

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Store reads the executions of sessions and the stored records of heads,
// each in reads that do not grow with their number.
type Store interface {
	LadoExecutionsForSessions(ctx context.Context, ids []domain.SessionID) ([]domain.LadoProjectExecution, error)
	LadoVerificationsForHeads(ctx context.Context, sessions []domain.SessionID, heads []string) ([]domain.LadoVerification, error)
}

// DBChanges is the database change service (ladodbchange) as the merge gate
// asks it.
type DBChanges interface {
	PendingPreMerge(ctx context.Context, project domain.ProjectID, details domain.LadoDBChangesDetails) ([]domain.LadoDBChangeFileRef, error)
}

// MergeOrder is the verification service (ladoverify) as it reads which of a
// project's executions wait behind an earlier task. held names, for an
// execution, the earlier task's open PR that changes the same paths; unread
// has the executions it could not read; err says it could read nothing of
// the project. It logs what it could not read, once, so the verdict does not.
type MergeOrder interface {
	EarlierOverlaps(ctx context.Context, project domain.ProjectID, execs []domain.LadoExecution) (held map[domain.SessionID]domain.LadoMergeReason, unread map[domain.SessionID]error, err error)
}

// Service reads merge verdicts.
type Service struct {
	store Store
	db    DBChanges
	order MergeOrder
}

// New returns a Service. A nil db treats no SQL as left, as the merge gate
// does without the service, and a nil order holds no execution behind an
// earlier task.
func New(store Store, db DBChanges, order MergeOrder) *Service {
	return &Service{store: store, db: db, order: order}
}

type headKey struct {
	session domain.SessionID
	head    string
}

// Verdicts returns the verdict of each given session whose execution has an
// open PR. Sessions without an execution or an open PR have none. An error
// means nothing could be read; a head whose SQL could not be checked, or an
// execution whose place in the merge order could not be read, makes only
// that execution unready (merge_state_unreadable).
func (s *Service) Verdicts(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]domain.LadoMergeVerdict, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	executions, err := s.store.LadoExecutionsForSessions(ctx, ids)
	if err != nil {
		return nil, err
	}
	var open []domain.LadoProjectExecution
	var sessions []domain.SessionID
	var heads []string
	for _, item := range executions {
		if !item.Execution.HasOpenPR() {
			continue
		}
		open = append(open, item)
		if s.db == nil {
			continue
		}
		for _, pr := range item.Execution.MergeApprovedHeads() {
			sessions = append(sessions, item.Execution.SessionID)
			heads = append(heads, pr.HeadSHA)
		}
	}
	if len(open) == 0 {
		return nil, nil
	}
	records := map[headKey]domain.LadoVerification{}
	if len(heads) > 0 {
		found, err := s.store.LadoVerificationsForHeads(ctx, sessions, heads)
		if err != nil {
			return nil, err
		}
		for _, record := range found {
			records[headKey{record.ExecutionSessionID, record.HeadSHA}] = record
		}
	}
	verdicts := make(map[domain.SessionID]domain.LadoMergeVerdict, len(open))
	for _, item := range open {
		exec := item.Execution
		pending, err := s.dbPending(ctx, item.ProjectID, exec, records)
		if err != nil {
			verdicts[exec.SessionID] = domain.LadoMergeUnreadable()
			continue
		}
		verdicts[exec.SessionID] = domain.LadoMergeVerdictOf(exec, pending)
	}
	for id, verdict := range s.orderHolds(ctx, open, verdicts) {
		verdicts[id] = verdict
	}
	return verdicts, nil
}

// dbPending reports whether an approved head of exec still has pre-merge SQL
// to apply.
func (s *Service) dbPending(ctx context.Context, project domain.ProjectID, exec domain.LadoExecution, records map[headKey]domain.LadoVerification) (bool, error) {
	if s.db == nil {
		return false, nil
	}
	for _, pr := range exec.MergeApprovedHeads() {
		record, ok := records[headKey{exec.SessionID, pr.HeadSHA}]
		if !ok {
			continue
		}
		details, has, err := record.DBChanges()
		if err != nil {
			return false, errors.Errorf("read the db changes of %s: %w", pr.HeadSHA, err)
		}
		if !has || len(details.PreMerge()) == 0 {
			continue
		}
		files, err := s.db.PendingPreMerge(ctx, project, details)
		if err != nil {
			return false, err
		}
		if len(files) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// orderHolds returns the verdicts the merge order changes. Only an execution
// a person acts on next (AwaitsPerson) that stands for its task is asked:
// LADO merges the PRs of part and merge workers into the task's branch
// itself, in no order a person keeps. Each project with such an execution is
// asked once for all of them. One held behind an earlier task says so
// (HeldBehind), also when something else of it could not be read; one whose
// order could not be read, or any of a project that could not be read, is
// unreadable.
func (s *Service) orderHolds(ctx context.Context, open []domain.LadoProjectExecution, verdicts map[domain.SessionID]domain.LadoMergeVerdict) map[domain.SessionID]domain.LadoMergeVerdict {
	if s.order == nil {
		return nil
	}
	waiting := map[domain.ProjectID][]domain.LadoExecution{}
	for _, item := range open {
		exec := item.Execution
		if verdicts[exec.SessionID].AwaitsPerson() && standsForTask(exec) {
			waiting[item.ProjectID] = append(waiting[item.ProjectID], exec)
		}
	}
	changed := map[domain.SessionID]domain.LadoMergeVerdict{}
	for project, execs := range waiting {
		held, unread, err := s.order.EarlierOverlaps(ctx, project, execs)
		for _, exec := range execs {
			id := exec.SessionID
			reason, behind := held[id]
			_, failed := unread[id]
			switch {
			case err == nil && behind:
				changed[id] = verdicts[id].HeldBehind(reason)
			case err != nil || failed:
				changed[id] = domain.LadoMergeUnreadable()
			}
		}
	}
	return changed
}

// standsForTask reports whether exec is the execution whose PRs a person
// approves and merges for its task: the one worker of a task without parts,
// or the integration worker of one with parts.
func standsForTask(exec domain.LadoExecution) bool {
	return exec.Role == domain.LadoRoleSingle || exec.Role == domain.LadoRoleIntegration
}
