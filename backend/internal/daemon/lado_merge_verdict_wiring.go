package daemon

// LADO fork (#115, LJY 포크 PR 274·279): wiring of LADO's merge verdicts
// (docs/LJY-PRD/TDD.md §3.2 and §3.3). A session whose LADO execution cannot
// merge yet stops reading as mergeable, and its ready_to_merge notice follows
// the verdict when LADO facts change.

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/cdc"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/lifecycle"
	"github.com/aoagents/agent-orchestrator/backend/internal/observe/sentryobs"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodbchange"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladomergeverdict"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

var (
	_ ladomergeverdict.Store       = (*sqlite.Store)(nil)
	_ ladomergeverdict.DBChanges   = (*ladodbchange.Service)(nil)
	_ ladomergeverdict.MergeOrder  = (*ladoverify.Service)(nil)
	_ sessionsvc.LadoMergeVerdicts = (*ladomergeverdict.Service)(nil)
	_ lifecycle.LadoMergeVerdicts  = (*ladomergeverdict.Service)(nil)
	_ ladoMergeNoticeLifecycle     = (*lifecycle.Manager)(nil)
	_ ladoMergeNoticeExecutions    = (*sqlite.Store)(nil)
)

// wireLadoMergeVerdicts builds the reader of LADO's merge verdicts over the
// database change service, which says what pre-merge SQL is left, and the
// verification service, which says what waits behind an earlier task, and
// installs it in the session service and the lifecycle manager. It returns
// the notices that re-judge on LADO changes: the daemon subscribes their
// Observe to the change feed, starts them with Start and waits for them at
// shutdown. Without db no SQL counts as left; without verify nothing waits
// behind an earlier task.
func wireLadoMergeVerdicts(store *sqlite.Store, db *ladodbchange.Service, verify *ladoverify.Service, sessions *sessionsvc.Service, lc *lifecycle.Manager, log *slog.Logger) *ladoMergeNotices {
	var left ladomergeverdict.DBChanges
	if db != nil {
		left = db
	}
	var order ladomergeverdict.MergeOrder
	if verify != nil {
		order = verify
	}
	verdicts := ladomergeverdict.New(store, left, order)
	sessions.SetLadoMergeVerdicts(verdicts)
	lc.SetLadoMergeVerdicts(verdicts)
	return newLadoMergeNotices(lc, store, ladoMergeNoticeRetry, log)
}

const (
	ladoMergeNoticeRetry = 30 * time.Second
	ladoMergeNoticeLimit = 10000
)

type ladoMergeNoticeLifecycle interface {
	RejudgeLadoMerge(ctx context.Context, ids []domain.SessionID) error
	ResolveHeldLadoMerges(ctx context.Context, ids []domain.SessionID) error
}

type ladoMergeNoticeExecutions interface {
	ListLadoExecutionsToVerify(ctx context.Context, limit int) ([]domain.LadoExecution, error)
}

// ladoMergeNotices re-judges the ready-to-merge notices of sessions whose
// LADO facts changed. Observe only queues; one goroutine works.
type ladoMergeNotices struct {
	lifecycle  ladoMergeNoticeLifecycle
	executions ladoMergeNoticeExecutions
	retry      time.Duration
	log        *slog.Logger

	mu      sync.Mutex
	pending map[domain.SessionID]bool
	all     bool
	wake    chan struct{}
}

func newLadoMergeNotices(lc ladoMergeNoticeLifecycle, executions ladoMergeNoticeExecutions, retry time.Duration, log *slog.Logger) *ladoMergeNotices {
	return &ladoMergeNotices{
		lifecycle: lc, executions: executions, retry: retry, log: log,
		pending: map[domain.SessionID]bool{}, wake: make(chan struct{}, 1),
	}
}

type ladoMergeEventPayload struct {
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId"`
}

// Observe queues the session of a lado_execution or lado_db_change change.
// A lado_execution queues every open execution as well: a PR that opens,
// moves or merges changes which executions wait behind an earlier task. So
// does a lado_db_change without a session.
func (n *ladoMergeNotices) Observe(ev cdc.Event) {
	if ev.Type != cdc.EventSessionUpdated || len(ev.Payload) == 0 {
		return
	}
	var payload ladoMergeEventPayload
	if json.Unmarshal(ev.Payload, &payload) != nil {
		return
	}
	if payload.Kind != "lado_execution" && payload.Kind != "lado_db_change" {
		return
	}
	n.mu.Lock()
	if payload.SessionID != "" {
		n.pending[domain.SessionID(payload.SessionID)] = true
	}
	if payload.Kind == "lado_execution" || payload.SessionID == "" {
		n.all = true
	}
	n.mu.Unlock()
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// Start runs the startup pass, again after n.retry while it cannot read, and
// the queued changes until ctx ends.
func (n *ladoMergeNotices) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sentryobs.RecoverBackground()
		retry := time.NewTimer(0)
		defer retry.Stop()
		startup := true
		for {
			select {
			case <-ctx.Done():
				return
			case <-retry.C:
				if !startup {
					continue
				}
				if err := n.startupPass(ctx); err != nil {
					if ctx.Err() == nil {
						n.log.Warn("LADO merge notices: startup pass", "err", err, "retry", n.retry)
						retry.Reset(n.retry)
					}
					continue
				}
				startup = false
			case <-n.wake:
				n.drain(ctx)
			}
		}
	}()
	return done
}

func (n *ladoMergeNotices) startupPass(ctx context.Context) error {
	ids, err := n.executionSessions(ctx)
	if err != nil {
		return err
	}
	return n.lifecycle.ResolveHeldLadoMerges(ctx, ids)
}

func (n *ladoMergeNotices) drain(ctx context.Context) {
	n.mu.Lock()
	all := n.all
	ids := make([]domain.SessionID, 0, len(n.pending))
	for id := range n.pending {
		ids = append(ids, id)
	}
	n.pending, n.all = map[domain.SessionID]bool{}, false
	n.mu.Unlock()
	if all {
		every, err := n.executionSessions(ctx)
		if err != nil {
			n.log.Warn("LADO merge notices: list executions", "err", err)
		}
		ids = appendNewSessionIDs(ids, every)
	}
	if err := n.lifecycle.RejudgeLadoMerge(ctx, ids); err != nil && ctx.Err() == nil {
		n.log.Warn("LADO merge notices: re-judge", "sessions", len(ids), "err", err)
	}
}

func (n *ladoMergeNotices) executionSessions(ctx context.Context) ([]domain.SessionID, error) {
	executions, err := n.executions.ListLadoExecutionsToVerify(ctx, ladoMergeNoticeLimit)
	if err != nil {
		return nil, err
	}
	ids := make([]domain.SessionID, 0, len(executions))
	for _, e := range executions {
		ids = append(ids, e.SessionID)
	}
	return appendNewSessionIDs(nil, ids), nil
}

func appendNewSessionIDs(ids, more []domain.SessionID) []domain.SessionID {
	seen := make(map[domain.SessionID]bool, len(ids)+len(more))
	for _, id := range ids {
		seen[id] = true
	}
	for _, id := range more {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}
