package ladoheavy

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/datadirlock"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Board reads for the daemon how long each session waited for turns. It never
// blocks a waiter for long: it probes a ticket's lock only when the file
// beside it names the session it is asked about.
type Board struct {
	// DataDir is the daemon's data dir, as in Request.
	DataDir string
}

// Waited is how long session has waited for turns in all, counting time two
// of its commands waited together once. A wait going on now counts up to now.
func (b Board) Waited(session domain.SessionID) time.Duration {
	return b.WaitedSince(session, time.Time{})
}

// WaitedSince is Waited for the time after since: a wait that began before
// since counts from since on.
func (b Board) WaitedSince(session domain.SessionID, since time.Time) time.Duration {
	return unionLength(spansAfter(b.waits(session), since))
}

// waits lists session's finished waits and those going on now, up to now.
func (b Board) waits(session domain.SessionID) []span {
	if session == "" {
		return nil
	}
	var spans []span
	if file, err := os.Open(filepath.Join(Dir(b.DataDir), waitedDir, sessionFile(string(session)))); err == nil {
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			if s, ok := parseSpan(scanner.Text()); ok {
				spans = append(spans, s)
			}
		}
		_ = file.Close()
	}
	now := time.Now()
	ticketDir := filepath.Join(Dir(b.DataDir), ticketsDir)
	for _, t := range b.tickets(session) {
		if alive, err := ticketAlive(context.Background(), ticketDir, t.name, now); err == nil && alive {
			spans = append(spans, span{start: t.at.UnixNano(), end: now.UnixNano()})
		}
	}
	return spans
}

// Prune removes what dead runs left: tickets nobody holds, the notes of slots
// nobody holds, and the wait records of sessions whose last wait ended before
// olderThan.
func (b Board) Prune(olderThan time.Time) error {
	ctx := context.Background()
	now := time.Now()
	var errs []error
	ticketDir := filepath.Join(Dir(b.DataDir), ticketsDir)
	if _, err := liveTickets(ctx, ticketDir, "", now); err != nil {
		errs = append(errs, err)
	}
	// A .json whose ticket is gone: its owner died between the two removals.
	if entries, err := os.ReadDir(ticketDir); err == nil {
		for _, entry := range entries {
			name, ok := strings.CutSuffix(entry.Name(), ".json")
			if !ok {
				continue
			}
			at, isTicket := ticketTime(name)
			if !isTicket || now.Sub(at) < deadTicketAge {
				continue
			}
			if _, err := os.Stat(filepath.Join(ticketDir, name)); isNotExist(err) {
				_ = os.Remove(filepath.Join(ticketDir, entry.Name()))
			}
		}
	}
	slotDir := filepath.Join(Dir(b.DataDir), slotsDir)
	if entries, err := os.ReadDir(slotDir); err == nil {
		for _, entry := range entries {
			name, ok := strings.CutSuffix(entry.Name(), ".json")
			if !ok || !strings.HasPrefix(name, "slot-") {
				continue
			}
			if !slotHeld(slotDir, name) {
				_ = os.Remove(filepath.Join(slotDir, entry.Name()))
			}
		}
	}
	waitDir := filepath.Join(Dir(b.DataDir), waitedDir)
	if entries, err := os.ReadDir(waitDir); err == nil {
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil || !info.ModTime().Before(olderThan) {
				continue
			}
			if err := os.Remove(filepath.Join(waitDir, entry.Name())); err != nil && !isNotExist(err) {
				errs = append(errs, errors.Errorf("lado heavy: prune %s: %w", entry.Name(), err))
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.Join(errs...)
}

// slotHeld reports whether a run holds the slot. A slot that cannot be
// probed counts as held.
func slotHeld(dir, name string) bool {
	lock, err := datadirlock.AcquireNamed(context.Background(), dir, name, 0)
	if err != nil {
		return true
	}
	_ = lock.Release()
	return false
}

type boardTicket struct {
	name string
	at   time.Time
}

// tickets lists the tickets whose note names session, in line order.
func (b Board) tickets(session domain.SessionID) []boardTicket {
	dir := filepath.Join(Dir(b.DataDir), ticketsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []boardTicket
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			continue
		}
		at, isTicket := ticketTime(name)
		if !isTicket {
			continue
		}
		h, err := readHolder(filepath.Join(dir, entry.Name()))
		if err != nil || h.Session != string(session) {
			continue
		}
		out = append(out, boardTicket{name: name, at: at})
	}
	slices.SortFunc(out, func(a, b boardTicket) int { return strings.Compare(a.name, b.name) })
	return out
}

// span is a wait from start to end, in Unix nanoseconds.
type span struct{ start, end int64 }

func parseSpan(line string) (span, bool) {
	fields := strings.Fields(line)
	if len(fields) != 2 {
		return span{}, false
	}
	start, err1 := strconv.ParseInt(fields[0], 10, 64)
	end, err2 := strconv.ParseInt(fields[1], 10, 64)
	if err1 != nil || err2 != nil || end <= start {
		return span{}, false
	}
	return span{start: start, end: end}, true
}

// spansAfter cuts from spans what lies before since. A since before 1970, the
// zero time among them, cuts nothing: UnixNano cannot hold every such time.
func spansAfter(spans []span, since time.Time) []span {
	var from int64
	if since.After(time.Unix(0, 0)) {
		from = since.UnixNano()
	}
	out := make([]span, 0, len(spans))
	for _, s := range spans {
		if s.end > max(s.start, from) {
			out = append(out, span{start: max(s.start, from), end: s.end})
		}
	}
	return out
}

// unionLength is the time the spans cover together.
func unionLength(spans []span) time.Duration {
	slices.SortFunc(spans, func(a, b span) int {
		switch {
		case a.start < b.start:
			return -1
		case a.start > b.start:
			return 1
		}
		return 0
	})
	var total, coveredTo int64
	for i, s := range spans {
		if i == 0 || s.start > coveredTo {
			total += s.end - s.start
			coveredTo = s.end
			continue
		}
		if s.end > coveredTo {
			total += s.end - coveredTo
			coveredTo = s.end
		}
	}
	return time.Duration(total)
}
