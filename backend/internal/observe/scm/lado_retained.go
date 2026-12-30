package scm

// LADO fork (#53): the open PRs of terminated sessions LADO has not settled
// stay observed. They are only refreshed and persisted.

import (
	"context"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// RetainedSessionsFunc lists terminated sessions whose open PRs the observer
// keeps refreshing. Their PRs are only refreshed and persisted: no new PRs are
// attached to them and lifecycle reactions are not run for them.
type RetainedSessionsFunc func(ctx context.Context) ([]domain.SessionID, error)

// observedSessions is the sessions one discovery reads: the live ones except
// subagents, then the retained ones that still have an open PR, so a live owner
// of the same PR wins. Upstream's discovery lists only live sessions from
// v0.16.3 (#114), so the retained ones are read by id.
func (o *Observer) observedSessions(ctx context.Context, live []domain.SessionRecord) ([]domain.SessionRecord, error) {
	observed := make([]domain.SessionRecord, 0, len(live))
	listed := make(map[domain.SessionID]struct{}, len(live))
	for _, sess := range live {
		listed[sess.ID] = struct{}{}
		if sess.Kind != domain.KindSubagent && !sess.IsTerminated {
			observed = append(observed, sess)
		}
	}
	for _, id := range o.retainedSessionIDs(ctx) {
		if _, ok := listed[id]; ok {
			continue
		}
		sess, found, err := o.loadSession(ctx, id)
		if err != nil {
			return nil, err
		}
		if !found || !sess.IsTerminated || sess.Kind == domain.KindSubagent {
			continue
		}
		prs, err := o.store.ListPRsBySession(ctx, sess.ID)
		if err != nil {
			return nil, err
		}
		if len(openTrackedPRs(prs)) > 0 {
			observed = append(observed, sess)
		}
	}
	return observed, nil
}

// retainedSessionIDs reads Config.RetainedSessions once per discovery, sorted
// and without repeats. A failure only drops the retention for this poll; live
// sessions still refresh.
func (o *Observer) retainedSessionIDs(ctx context.Context) []domain.SessionID {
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
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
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
