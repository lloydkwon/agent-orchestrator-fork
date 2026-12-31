package session

// LADO fork (#115, LJY 포크 PR 274·279): a session whose LADO execution
// cannot merge yet is read as not mergeable, with the verdict on it
// (docs/LJY-PRD/TDD.md §3.2 and §3.3). The verdict only lowers what PR
// facts say.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/pkg/contract"
)

// LadoMergeVerdicts reads whether LADO executions can merge now
// (ladomergeverdict).
type LadoMergeVerdicts interface {
	Verdicts(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]domain.LadoMergeVerdict, error)
}

// SetLadoMergeVerdicts installs LADO's merge verdicts: a session whose
// execution cannot merge yet is read as not mergeable. Nil, the default,
// reads sessions from PR facts alone.
func (s *Service) SetLadoMergeVerdicts(v LadoMergeVerdicts) {
	if v == nil {
		s.ladoMergeVerdicts.Store(nil)
		return
	}
	s.ladoMergeVerdicts.Store(&v)
}

// ladoMergeVerdictsOf reads in one go the verdicts of the live sessions
// with an open PR. When they cannot be read, a LADO worker with an open PR
// is read as not ready and the other sessions keep their PR facts.
func (s *Service) ladoMergeVerdictsOf(ctx context.Context, recs []domain.SessionRecord, prsBySession map[domain.SessionID][]domain.PRFacts) map[domain.SessionID]domain.LadoMergeVerdict {
	reader := s.ladoMergeVerdicts.Load()
	if reader == nil {
		return nil
	}
	var ids []domain.SessionID
	for _, rec := range recs {
		if !rec.IsTerminated && hasOpenPR(prsBySession[rec.ID]) {
			ids = append(ids, rec.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	verdicts, err := (*reader).Verdicts(ctx, ids)
	if err == nil {
		return verdicts
	}
	if s.logger != nil {
		s.logger.Warn("read LADO merge verdicts", "sessions", len(ids), "err", err)
	}
	verdicts = map[domain.SessionID]domain.LadoMergeVerdict{}
	for _, rec := range recs {
		if !rec.IsTerminated && domain.IsLadoWorkerClientRequestID(rec.ClientRequestID) && hasOpenPR(prsBySession[rec.ID]) {
			verdicts[rec.ID] = domain.LadoMergeUnreadable()
		}
	}
	return verdicts
}

func ladoMergeOf(verdicts map[domain.SessionID]domain.LadoMergeVerdict, id domain.SessionID) *domain.LadoMergeVerdict {
	verdict, ok := verdicts[id]
	if !ok {
		return nil
	}
	return &verdict
}

func hasOpenPR(prs []domain.PRFacts) bool {
	for _, pr := range prs {
		if pr.URL != "" && !pr.Merged && !pr.Closed {
			return true
		}
	}
	return false
}

// ladoMergeHeld is what a session reads while its LADO execution cannot
// merge yet. It only lowers: a session PR facts do not call ready, mergeable
// or approved stays as it is.
type ladoMergeHeld struct {
	verdict *domain.LadoMergeVerdict
}

func (h ladoMergeHeld) holds() bool {
	return h.verdict != nil && !h.verdict.Ready
}

func (h ladoMergeHeld) status(status domain.SessionStatus) domain.SessionStatus {
	if h.holds() && (status == domain.StatusMergeable || status == domain.StatusApproved) {
		return domain.StatusPROpen
	}
	return status
}

func (h ladoMergeHeld) column(column domain.KanbanColumn) domain.KanbanColumn {
	if h.holds() && column == domain.KanbanReady {
		return domain.KanbanValidating
	}
	return column
}

func (h ladoMergeHeld) display(display domain.DisplayStatus) domain.DisplayStatus {
	if h.holds() && (display == contract.DisplayMergeable || display == contract.DisplayApproved) {
		return domain.DisplayMergeOnHold
	}
	return display
}
