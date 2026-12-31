package lifecycle

// LADO fork (#115, LJY 포크 PR 274·279): a session's ready_to_merge
// notification waits for its LADO execution's merge verdict as well as its
// PR facts, and follows the verdict when LADO facts change
// (docs/LJY-PRD/TDD.md §3.2).

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/pkg/contract"
)

// LadoMergeVerdicts reads whether each session's LADO execution can merge
// now. A session without an execution has no entry.
type LadoMergeVerdicts interface {
	Verdicts(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]domain.LadoMergeVerdict, error)
}

// mu covers a verdict read and the notice it decides; never take it while holding Manager.mu.
type ladoMergeState struct {
	mu       sync.Mutex
	verdicts atomic.Pointer[LadoMergeVerdicts]
}

// SetLadoMergeVerdicts makes ready-to-merge notices wait for the session's
// LADO execution to be ready as well.
func (m *Manager) SetLadoMergeVerdicts(v LadoMergeVerdicts) {
	if v == nil {
		m.ladoMerge.verdicts.Store(nil)
		return
	}
	m.ladoMerge.verdicts.Store(&v)
}

func (m *Manager) ladoMergeAllows(ctx context.Context, id domain.SessionID, ready bool) bool {
	read := m.ladoMerge.verdicts.Load()
	if !ready || read == nil {
		return ready
	}
	verdicts, err := (*read).Verdicts(ctx, []domain.SessionID{id})
	if err != nil {
		lado := m.isLadoWorker(ctx, id)
		slog.Default().Warn("lifecycle: read LADO merge verdict", "session", id, "ladoWorker", lado, "err", err)
		return !lado
	}
	if verdict, ok := verdicts[id]; ok {
		return verdict.Ready
	}
	return true
}

func (m *Manager) isLadoWorker(ctx context.Context, id domain.SessionID) bool {
	rec, ok, err := m.store.GetSession(ctx, id)
	return err == nil && ok && domain.IsLadoWorkerClientRequestID(rec.ClientRequestID)
}

// RejudgeLadoMerge sends or resolves the ready-to-merge notices of sessions
// whose LADO facts changed, from their stored PR facts. When the verdicts
// cannot be read, the open notices of LADO workers are resolved.
func (m *Manager) RejudgeLadoMerge(ctx context.Context, ids []domain.SessionID) error {
	return m.judgeLadoMerge(ctx, ids, true)
}

// ResolveHeldLadoMerges resolves the ready-to-merge notices of sessions whose
// LADO execution cannot merge now. It changes nothing when the verdicts
// cannot be read, so the caller can try again.
func (m *Manager) ResolveHeldLadoMerges(ctx context.Context, ids []domain.SessionID) error {
	return m.judgeLadoMerge(ctx, ids, false)
}

func (m *Manager) judgeLadoMerge(ctx context.Context, ids []domain.SessionID, live bool) error {
	read := m.ladoMerge.verdicts.Load()
	if len(ids) == 0 || read == nil {
		return nil
	}
	m.ladoMerge.mu.Lock()
	defer m.ladoMerge.mu.Unlock()
	verdicts, err := (*read).Verdicts(ctx, ids)
	if err != nil {
		if live {
			for _, id := range ids {
				if m.isLadoWorker(ctx, id) {
					m.ladoMergeNotices(ctx, id, false, false)
				}
			}
		}
		return errors.Errorf("read LADO merge verdicts: %w", err)
	}
	for _, id := range ids {
		verdict, ok := verdicts[id]
		allow := !ok || verdict.Ready
		if allow && !live {
			continue
		}
		m.ladoMergeNotices(ctx, id, allow, live)
	}
	return nil
}

func (m *Manager) ladoMergeNotices(ctx context.Context, id domain.SessionID, allow, send bool) {
	prs, err := m.store.ListPRsBySession(ctx, id)
	if err != nil {
		slog.Default().Warn("lifecycle: list PRs for LADO merge notice", "session", id, "err", err)
		return
	}
	for _, pr := range prs {
		if pr.Merged || pr.Closed || pr.URL == "" {
			continue
		}
		ready := allow
		if ready {
			if ready, err = m.storedPRReadyToMerge(ctx, pr); err != nil {
				slog.Default().Warn("lifecycle: judge stored PR for LADO merge notice", "session", id, "pr", pr.URL, "err", err)
				continue
			}
		}
		if !ready {
			m.resolveNotifications(ctx, ports.NotificationResolution{Type: domain.NotificationReadyToMerge, SessionID: id, PRURL: pr.URL, ResolvedAt: m.clock()})
			continue
		}
		if send {
			intent, err := m.storedReadyToMergeIntent(ctx, id, pr)
			if err != nil {
				slog.Default().Warn("lifecycle: build LADO merge notice", "session", id, "pr", pr.URL, "err", err)
				continue
			}
			m.emitNotification(ctx, intent)
		}
	}
}

func (m *Manager) storedPRReadyToMerge(ctx context.Context, pr domain.PullRequest) (bool, error) {
	comments, err := m.store.ListPRComments(ctx, pr.URL)
	if err != nil {
		return false, errors.Errorf("list persisted comments for %s: %w", pr.URL, err)
	}
	unresolved := false
	for _, c := range comments {
		if contract.IsActionableReviewComment(c.Resolved, c.IsBot, c.File, c.Line) {
			unresolved = true
			break
		}
	}
	return domain.MergeReadinessOf(pr, unresolved).ReadyToMerge(), nil
}

func (m *Manager) storedReadyToMergeIntent(ctx context.Context, id domain.SessionID, pr domain.PullRequest) (*ports.NotificationIntent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok, err := m.store.GetSession(ctx, id)
	if err != nil || !ok || rec.IsTerminated || rec.Activity.State.NeedsInput() {
		return nil, err
	}
	return &ports.NotificationIntent{
		Type:               domain.NotificationReadyToMerge,
		SessionID:          rec.ID,
		ProjectID:          rec.ProjectID,
		PRURL:              pr.URL,
		CreatedAt:          m.clock(),
		SessionDisplayName: rec.DisplayName,
		PRNumber:           pr.Number,
		PRTitle:            pr.Title,
		PRSourceBranch:     pr.SourceBranch,
		PRTargetBranch:     pr.TargetBranch,
		Provider:           pr.Provider,
		Repo:               pr.Repo,
	}, nil
}
