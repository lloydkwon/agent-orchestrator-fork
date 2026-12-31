package lifecycle

// LADO fork (issue #249): every terminal path funnels through
// reapSessionContainers (Kill, replacement, Cleanup, a death the runtime
// reaper observes), so that is where LADO hears that a session ended and may
// have left processes behind. The daemon's reaper (service/ladoreap) checks
// the session itself under its operation guard before it ends anything; the
// notice only tells it where to look.

import (
	"log/slog"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoSessionEndedHook holds the optional callback.
type ladoSessionEndedHook struct {
	fn atomic.Pointer[func(domain.SessionID)]
}

// SetLadoSessionEnded installs fn, which hears the id of every session a
// terminal path went through, possibly more than once. Nil removes it. fn runs
// on its own goroutine, so a slow or blocked fn never holds up a session's
// termination or the next worker's start.
func (m *Manager) SetLadoSessionEnded(fn func(domain.SessionID)) {
	if fn == nil {
		m.ladoSessionEnded.fn.Store(nil)
		return
	}
	m.ladoSessionEnded.fn.Store(&fn)
}

// notifyLadoSessionEnded hands id to the installed callback without waiting
// for it.
func (m *Manager) notifyLadoSessionEnded(id domain.SessionID) {
	fn := m.ladoSessionEnded.fn.Load()
	if fn == nil || id == "" {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Default().Warn("lifecycle: LADO session-ended callback panicked", "session", id, "panic", r)
			}
		}()
		(*fn)(id)
	}()
}
