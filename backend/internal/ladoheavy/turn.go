package ladoheavy

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/datadirlock"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	// pollInterval paces a waiter: neither flock nor LockFileEx can block
	// with a timeout, and a waiter must also notice a policy change.
	pollInterval = 300 * time.Millisecond
	// deadTicketAge is how old an unlocked ticket must be before it counts
	// as dead. A ticket's file exists for a moment before its owner locks it,
	// and a young ticket is never probed, so it is never removed under its
	// owner.
	deadTicketAge = 5 * time.Second
	// progressEvery repeats the waiting line on stderr when nothing changed.
	progressEvery = time.Minute
	// ticketLockWait lets the owner lock its new ticket even when a scanner
	// probes it at that moment.
	ticketLockWait = 2 * time.Second
	// tickStampDigits is the width of a ticket name's time.
	tickStampDigits = 20
)

// ticket is this process's place in the line. Its lock file stays locked
// until the process takes a slot, gives up, or dies.
type ticket struct {
	dir  string
	name string
	lock *datadirlock.Lock
	at   time.Time
}

func ticketName(at time.Time, pid int) string {
	return fmt.Sprintf("%0*d-%d", tickStampDigits, at.UnixNano(), pid)
}

// ticketTime reads the time out of a ticket's name; ok is false for any
// other file in the folder (a .json, a temporary file).
func ticketTime(name string) (time.Time, bool) {
	if len(name) <= tickStampDigits+1 || name[tickStampDigits] != '-' || strings.HasSuffix(name, ".json") {
		return time.Time{}, false
	}
	ns, err := strconv.ParseInt(name[:tickStampDigits], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	if _, err := strconv.Atoi(name[tickStampDigits+1:]); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, ns), true
}

func newTicket(ctx context.Context, dataDir string, h holder) (*ticket, error) {
	dir := filepath.Join(Dir(dataDir), ticketsDir)
	at := time.Now()
	name := ticketName(at, os.Getpid())
	lock, err := datadirlock.AcquireNamed(ctx, dir, name, ticketLockWait)
	if err != nil {
		return nil, errors.Errorf("lado heavy: take ticket: %w", err)
	}
	h.Since = at
	if err := writeHolder(filepath.Join(dir, name+".json"), h); err != nil {
		_ = lock.Release()
		removeTicketFiles(dir, name)
		return nil, err
	}
	return &ticket{dir: dir, name: name, lock: lock, at: at}, nil
}

// drop leaves the line.
func (t *ticket) drop() {
	if t == nil {
		return
	}
	_ = t.lock.Release()
	removeTicketFiles(t.dir, t.name)
}

func removeTicketFiles(dir, name string) {
	_ = os.Remove(filepath.Join(dir, name))
	_ = os.Remove(filepath.Join(dir, name+".json"))
}

// liveTickets lists the live tickets in dir in line order, stopping before
// the ticket named before when it is not "". It removes the dead tickets it
// meets on the way.
func liveTickets(ctx context.Context, dir, before string, now time.Time) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, errors.Errorf("lado heavy: list tickets: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if _, ok := ticketTime(entry.Name()); ok {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	live := names[:0]
	for _, name := range names {
		if before != "" && name >= before {
			break
		}
		alive, err := ticketAlive(ctx, dir, name, now)
		if err != nil {
			return nil, err
		}
		if alive {
			live = append(live, name)
		}
	}
	return live, nil
}

// ticketAlive reports whether a ticket's owner still holds it. A ticket
// younger than deadTicketAge is alive without a probe; an older one nobody
// holds is removed.
func ticketAlive(ctx context.Context, dir, name string, now time.Time) (bool, error) {
	at, ok := ticketTime(name)
	if !ok {
		return false, nil
	}
	if now.Sub(at) < deadTicketAge {
		return true, nil
	}
	lock, err := datadirlock.AcquireNamed(ctx, dir, name, 0)
	if errors.Is(err, datadirlock.ErrLocked) {
		return true, nil
	}
	if err != nil {
		return false, errors.Errorf("lado heavy: check ticket %s: %w", name, err)
	}
	_ = lock.Release()
	removeTicketFiles(dir, name)
	return false, nil
}

// slot is a held turn.
type slot struct {
	dir   string
	index int
	lock  *datadirlock.Lock
}

func slotName(index int) string {
	return "slot-" + strconv.Itoa(index)
}

func (s *slot) infoPath() string {
	return filepath.Join(s.dir, slotName(s.index)+".json")
}

// release frees the turn. The lock file stays for the next holder.
func (s *slot) release() {
	if s == nil {
		return
	}
	_ = os.Remove(s.infoPath())
	_ = s.lock.Release()
}

// slotCount is how many slot files to look at: every slot up to maxRuns, and
// any slot beyond it that a larger earlier policy made, which may still be
// held by a run that started under that policy.
func slotCount(dir string, maxRuns int) int {
	count := maxRuns
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, entry := range entries {
			index, ok := strings.CutPrefix(entry.Name(), "slot-")
			if !ok {
				continue
			}
			if n, err := strconv.Atoi(index); err == nil && n+1 > count {
				count = n + 1
			}
		}
	}
	return min(count, maxSlots)
}

// takeSlot takes a free slot below maxRuns when fewer than maxRuns slots are
// held, or returns nil. Only the waiter at the head of the line calls it.
func takeSlot(ctx context.Context, dataDir string, maxRuns int) (*slot, error) {
	dir := filepath.Join(Dir(dataDir), slotsDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, errors.Errorf("lado heavy: create %s: %w", dir, err)
	}
	var held *slot
	busy := 0
	for index := range slotCount(dir, maxRuns) {
		lock, err := datadirlock.AcquireNamed(ctx, dir, slotName(index), 0)
		if errors.Is(err, datadirlock.ErrLocked) {
			busy++
			continue
		}
		if err != nil {
			held.release()
			return nil, errors.Errorf("lado heavy: take slot %d: %w", index, err)
		}
		if held == nil && index < maxRuns {
			held = &slot{dir: dir, index: index, lock: lock}
			continue
		}
		_ = lock.Release()
	}
	if busy >= maxRuns {
		held.release()
		return nil, nil
	}
	return held, nil
}

// runningHolders reads who holds the slots, for the waiting line. A slot left
// by a holder that died may still show until the daemon prunes it.
func runningHolders(dataDir string) []holder {
	dir := filepath.Join(Dir(dataDir), slotsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []holder
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "slot-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if h, err := readHolder(filepath.Join(dir, entry.Name())); err == nil {
			out = append(out, h)
		}
	}
	slices.SortFunc(out, func(a, b holder) int { return a.Since.Compare(b.Since) })
	return out
}

// plainFileRune reports whether r may stand in a file name on every OS.
func plainFileRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
}

// sessionFile names a session's file under waited/. A session id that is not
// a plain file name is hex-encoded, so it cannot leave the folder.
func sessionFile(session string) string {
	plain := session != "" && session != "." && session != ".." && !strings.HasPrefix(session, "x-")
	for _, r := range session {
		if !plainFileRune(r) {
			plain = false
			break
		}
	}
	if plain {
		return session
	}
	return "x-" + hex.EncodeToString([]byte(session))
}

// recordWait appends one finished wait of session to waited/<session>.
func recordWait(dataDir, session string, start, end time.Time) error {
	if session == "" || !end.After(start) {
		return nil
	}
	dir := filepath.Join(Dir(dataDir), waitedDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Errorf("lado heavy: create %s: %w", dir, err)
	}
	path := filepath.Join(dir, sessionFile(session))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return errors.Errorf("lado heavy: record wait: %w", err)
	}
	_, writeErr := fmt.Fprintf(file, "%d %d\n", start.UnixNano(), end.UnixNano())
	closeErr := file.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return errors.Errorf("lado heavy: record wait: %w", writeErr)
	}
	return nil
}
