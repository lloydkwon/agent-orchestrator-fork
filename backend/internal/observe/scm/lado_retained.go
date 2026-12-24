package scm

// LADO fork (#53): the open PRs of terminated sessions LADO has not settled
// stay observed. They are only refreshed and persisted.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// RetainedSessionsFunc lists terminated sessions whose open PRs the observer
// keeps refreshing. Their PRs are only refreshed and persisted: no new PRs are
// attached to them and lifecycle reactions are not run for them.
type RetainedSessionsFunc func(ctx context.Context) ([]domain.SessionID, error)

// observedSessions is the sessions one discovery reads: every live one except
// subagents, then the retained ones that still have an open PR, so a live owner
// of the same PR wins.
func (o *Observer) observedSessions(ctx context.Context, sessions []domain.SessionRecord) ([]domain.SessionRecord, error) {
	retainedIDs := o.retainedSessionIDs(ctx)
	live := make([]domain.SessionRecord, 0, len(sessions))
	var retained []domain.SessionRecord
	for _, sess := range sessions {
		if sess.Kind == domain.KindSubagent {
			continue
		}
		if !sess.IsTerminated {
			live = append(live, sess)
			continue
		}
		if _, ok := retainedIDs[sess.ID]; !ok {
			continue
		}
		prs, err := o.store.ListPRsBySession(ctx, sess.ID)
		if err != nil {
			return nil, err
		}
		if len(openTrackedPRs(prs)) > 0 {
			retained = append(retained, sess)
		}
	}
	return append(live, retained...), nil
}

// retainedSessionIDs reads Config.RetainedSessions once per discovery. A
// failure only drops the retention for this poll; live sessions still refresh.
func (o *Observer) retainedSessionIDs(ctx context.Context) map[domain.SessionID]struct{} {
	if o.retainedSessions == nil {
		return nil
	}
	ids, err := o.retainedSessions(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			o.logger.Warn("scm observer: retained session lookup failed", "err", err)
		}
		return nil
	}
	out := make(map[domain.SessionID]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

// observeOnlySessionRepos keeps a retained session's repos guarded and listed
// but gives them no branch and no head names, so discoverNewPRs never matches
// a new PR to the terminated session.
func observeOnlySessionRepos(repos []sessionRepo) []sessionRepo {
	out := make([]sessionRepo, len(repos))
	for i, sr := range repos {
		sr.branch = ""
		sr.workspace = false
		sr.headNames = map[string]struct{}{}
		out[i] = sr
	}
	return out
}
