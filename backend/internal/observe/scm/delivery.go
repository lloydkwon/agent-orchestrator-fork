package scm

// LADO fork (issue #27): runs of lifecycle delivery failures. The observer
// tells a session of its PR's CI and review changes through the lifecycle;
// when that fails, the semantic hashes stay where they were, so the next poll
// and a restarted daemon try the same change again. A worker that cannot be
// reached (a Chat session that does not wake, an agent that does not answer)
// would then miss its CI failures and review comments for hours while the
// log fills with one ERROR line a poll and nobody is told.
//
// The observer counts the failures in a row of each session's PR in memory: a
// restarted daemon counts again from its first failure. The first failure,
// the crossing of the threshold and then one line every
// deliveryFailureLogEvery are logged at ERROR, the rest at Debug. At the
// threshold the observer tells DeliveryAlerter once a run (LADO raises the
// alert of its worker). A success ends the run and logs that the change went
// through again.

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	// DeliveryFailureAlertCount is the first half of a run's threshold: at
	// least this many failures in a row. A short burst while a worker wakes
	// is not told.
	DeliveryFailureAlertCount = 3
	// DeliveryFailureAlertAfter is the other half: this long since the
	// run's first failure. A single slow failure is not told.
	DeliveryFailureAlertAfter = 10 * time.Minute
	// deliveryFailureLogEvery is how often a run that goes on logs at ERROR
	// again after its first failure.
	deliveryFailureLogEvery = 30 * time.Minute
	// deliveryFailureForget forgets a run that did not fail again for this
	// long: its PR is no longer observed with a change to deliver.
	deliveryFailureForget = time.Hour
)

// DeliveryAlerter hears of a session whose PR changes kept failing to reach
// it, once a run of failures (LADO fork, issue #27). failures is the run's
// length and firstFailedAt its first failure. An error makes the observer
// call again at the run's next failure.
type DeliveryAlerter interface {
	LifecycleDeliveryFailing(ctx context.Context, session domain.SessionID, failures int, firstFailedAt, at time.Time) error
}

// deliveryRun is one run of lifecycle failures in a row for one session's PR.
type deliveryRun struct {
	failures      int
	firstFailedAt time.Time
	lastFailedAt  time.Time
	// loggedAt is the run's last ERROR line.
	loggedAt time.Time
	// crossed says the run passed the threshold and logged it; told says
	// DeliveryAlerter heard of it, or there is none to tell.
	crossed bool
	told    bool
}

func deliveryRunKey(session domain.SessionID, prKey string) string {
	return string(session) + "\x00" + prKey
}

// crossedThreshold reports whether the run passed the alert threshold at now.
func (r deliveryRun) crossedThreshold(now time.Time) bool {
	return r.failures >= DeliveryFailureAlertCount && now.Sub(r.firstFailedAt) >= DeliveryFailureAlertAfter
}

// deliveryFailed records one more failure of a session's PR delivery, logs
// it when the run's logging calls for it, and tells DeliveryAlerter once the
// run passes the threshold.
func (o *Observer) deliveryFailed(ctx context.Context, session domain.SessionID, prKey, prURL string, err error, now time.Time) {
	key := deliveryRunKey(session, prKey)
	run, ok := o.deliveryRuns[key]
	if !ok {
		run = deliveryRun{firstFailedAt: now}
	}
	run.failures++
	run.lastFailedAt = now
	attrs := []any{"session", session, "pr", prURL, "failures", run.failures, "first_failed_at", run.firstFailedAt, "err", err}
	crossed := run.crossedThreshold(now)
	switch {
	case crossed && !run.crossed:
		o.logger.Error("scm observer: lifecycle notification keeps failing", attrs...)
		run.crossed, run.loggedAt = true, now
	case run.failures == 1:
		o.logger.Error("scm observer: lifecycle notification failed", attrs...)
		run.loggedAt = now
	case now.Sub(run.loggedAt) >= deliveryFailureLogEvery:
		o.logger.Error("scm observer: lifecycle notification still failing", attrs...)
		run.loggedAt = now
	default:
		o.logger.Debug("scm observer: lifecycle notification failed again", attrs...)
	}
	if crossed && !run.told {
		run.told = o.tellDeliveryFailing(ctx, session, run, now)
	}
	o.deliveryRuns[key] = run
}

// tellDeliveryFailing tells DeliveryAlerter of a run past the threshold. It
// reports whether the run needs no more telling.
func (o *Observer) tellDeliveryFailing(ctx context.Context, session domain.SessionID, run deliveryRun, now time.Time) bool {
	if o.deliveryAlerts == nil {
		return true
	}
	if err := o.deliveryAlerts.LifecycleDeliveryFailing(ctx, session, run.failures, run.firstFailedAt, now); err != nil {
		o.logger.Warn("scm observer: could not raise the delivery alert; it tries again", "session", session, "failures", run.failures, "err", err)
		return false
	}
	return true
}

// deliveryDelivered ends a session's PR run with a delivery that went
// through, and logs that it did.
func (o *Observer) deliveryDelivered(session domain.SessionID, prKey, prURL string, now time.Time) {
	key := deliveryRunKey(session, prKey)
	run, ok := o.deliveryRuns[key]
	if !ok {
		return
	}
	delete(o.deliveryRuns, key)
	o.logger.Info("scm observer: lifecycle notification delivered again", "session", session, "pr", prURL,
		"failures", run.failures, "first_failed_at", run.firstFailedAt, "failing_for", now.Sub(run.firstFailedAt).Round(time.Second), "alerted", run.crossed)
}

// deliveryNoReaction ends a session's PR run without a delivery: the session
// ended and gets no lifecycle reaction now. A poll that only sees no change
// keeps the run; a partial observation can hide a change still pending, and
// only a delivery ends it then.
func (o *Observer) deliveryNoReaction(session domain.SessionID, prKey, prURL string) {
	key := deliveryRunKey(session, prKey)
	run, ok := o.deliveryRuns[key]
	if !ok {
		return
	}
	delete(o.deliveryRuns, key)
	o.logger.Info("scm observer: lifecycle notification no longer needed", "session", session, "pr", prURL,
		"failures", run.failures, "first_failed_at", run.firstFailedAt)
}

// expireDeliveryRuns forgets the runs that did not fail again within
// deliveryFailureForget.
func (o *Observer) expireDeliveryRuns(now time.Time) {
	for key, run := range o.deliveryRuns {
		if now.Sub(run.lastFailedAt) > deliveryFailureForget {
			delete(o.deliveryRuns, key)
		}
	}
}
