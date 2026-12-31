package ladoreap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	testKey      = "0123456789abcdef0123456789abcdef"
	otherTestKey = "fedcba9876543210fedcba9876543210"
	runRequestID = "lado:lado-queue-1/1"
)

func mark(key string, id domain.SessionID) string { return domain.LadoOwnerMark(key, id) }

// fakeSessions is a session store with ended, live, plain and missing rows.
type fakeSessions struct {
	mu    sync.Mutex
	recs  map[domain.SessionID]domain.SessionRecord
	err   error
	calls int
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{recs: map[domain.SessionID]domain.SessionRecord{}}
}

// ended makes id a terminated LADO execution worker.
func (f *fakeSessions) ended(id domain.SessionID) {
	f.put(domain.SessionRecord{ID: id, IsTerminated: true, ClientRequestID: runRequestID})
}

// live makes id a running LADO execution worker (or a restored one).
func (f *fakeSessions) live(id domain.SessionID) {
	f.put(domain.SessionRecord{ID: id, IsTerminated: false, ClientRequestID: runRequestID})
}

// plain makes id a terminated session no LADO run started.
func (f *fakeSessions) plain(id domain.SessionID) {
	f.put(domain.SessionRecord{ID: id, IsTerminated: true})
}

func (f *fakeSessions) put(rec domain.SessionRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recs[rec.ID] = rec
}

func (f *fakeSessions) GetSession(_ context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return domain.SessionRecord{}, false, f.err
	}
	rec, ok := f.recs[id]
	return rec, ok, nil
}

// fakeGuard plays the session manager's operation guard over fakeSessions.
type fakeGuard struct {
	sessions *fakeSessions
	mu       sync.Mutex
	busy     map[domain.SessionID]bool
	calls    map[domain.SessionID]int
}

func newFakeGuard(s *fakeSessions) *fakeGuard {
	return &fakeGuard{sessions: s, busy: map[domain.SessionID]bool{}, calls: map[domain.SessionID]int{}}
}

func (g *fakeGuard) setBusy(id domain.SessionID, busy bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.busy[id] = busy
}

// release frees several sessions at once.
func (g *fakeGuard) release(ids ...domain.SessionID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range ids {
		g.busy[id] = false
	}
}

func (g *fakeGuard) callsFor(id domain.SessionID) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[id]
}

func (g *fakeGuard) WithEndedRun(ctx context.Context, id domain.SessionID, fn func(context.Context) error) (GuardResult, error) {
	g.mu.Lock()
	g.calls[id]++
	busy := g.busy[id]
	g.mu.Unlock()
	if busy {
		return GuardBusy, nil
	}
	rec, ok, err := g.sessions.GetSession(ctx, id)
	if err != nil {
		return GuardBusy, err
	}
	if !ok || !rec.IsTerminated || !domain.IsLadoRunClientRequestID(rec.ClientRequestID) {
		return GuardNotTarget, nil
	}
	return GuardRan, fn(ctx)
}

// sent is one signal a fakeProcs got.
type sent struct {
	target Target
	sig    Signal
	at     time.Time
}

// fakeProcs is a process table. A process ends on SIGTERM unless it ignores
// it, and always on SIGKILL.
type fakeProcs struct {
	mu       sync.Mutex
	procs    map[int]Proc
	ignore   map[int]bool
	errs     map[int]error
	scans    int
	signals  []sent
	disabled bool
}

func newFakeProcs(procs ...Proc) *fakeProcs {
	f := &fakeProcs{procs: map[int]Proc{}, ignore: map[int]bool{}, errs: map[int]error{}}
	for _, p := range procs {
		f.procs[p.PID] = p
	}
	return f
}

func (f *fakeProcs) add(p Proc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.procs[p.PID] = p
}

func (f *fakeProcs) alive(pid int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.procs[pid]
	return ok
}

func (f *fakeProcs) scanCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scans
}

func (f *fakeProcs) sentSignals() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sent(nil), f.signals...)
}

func (f *fakeProcs) Supported() bool { return !f.disabled }

func (f *fakeProcs) Scan(context.Context) ([]Proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scans++
	out := make([]Proc, 0, len(f.procs))
	for _, p := range f.procs {
		out = append(out, p)
	}
	return out, nil
}

func (f *fakeProcs) Signal(t Target, sig Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[t.PID]; err != nil {
		return err
	}
	p, ok := f.procs[t.PID]
	if !ok {
		return ErrGone
	}
	if p.Start != t.Start || p.Mark != t.Mark {
		return ErrChanged
	}
	f.signals = append(f.signals, sent{target: t, sig: sig, at: time.Now()})
	if sig == SigKill || !f.ignore[t.PID] {
		delete(f.procs, t.PID)
	}
	return nil
}

// ownProc is a process of this installation's session id.
func ownProc(pid, ppid int, id domain.SessionID) Proc {
	return Proc{PID: pid, PPID: ppid, Start: uint64(pid) * 10, Owned: true, EnvRead: true, Mark: mark(testKey, id)} //nolint:gosec // small test pids.
}

// plainProc is a process without a mark.
func plainProc(pid, ppid int) Proc {
	return Proc{PID: pid, PPID: ppid, Start: uint64(pid) * 10, Owned: true, EnvRead: true} //nolint:gosec // small test pids.
}

// logBuffer collects JSON log lines safely across goroutines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// lines parses every log line.
func (b *logBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(strings.NewReader(b.String()))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("log line is not JSON: %v", err)
		}
		out = append(out, m)
	}
	return out
}

// results counts log lines per result for a pid.
func (b *logBuffer) results(t *testing.T, pid int) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, l := range b.lines(t) {
		if p, ok := l["pid"].(float64); ok && int(p) == pid {
			if r, ok := l["result"].(string); ok {
				out[r]++
			}
		}
	}
	return out
}

// passLog records the passes a reaper made.
type passLog struct {
	mu     sync.Mutex
	passes [][]domain.SessionID
	probes int
}

func (p *passLog) hook(only []domain.SessionID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.passes = append(p.passes, only)
}

func (p *passLog) probe() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.probes++
}

func (p *passLog) full() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, only := range p.passes {
		if only == nil {
			n++
		}
	}
	return n
}

func (p *passLog) all() [][]domain.SessionID {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]domain.SessionID(nil), p.passes...)
}

// testReaper builds a reaper over fakes with short times and a JSON log.
type testReaper struct {
	*Reaper
	sessions *fakeSessions
	guard    *fakeGuard
	logs     *logBuffer
	passes   *passLog
}

func newTestReaper(t *testing.T, procs ProcessSource, tweak func(*Config)) *testReaper {
	t.Helper()
	sessions := newFakeSessions()
	guard := newFakeGuard(sessions)
	logs := &logBuffer{}
	cfg := Config{
		InstallKey: testKey,
		Sessions:   sessions,
		Guard:      guard,
		Processes:  procs,
		Logger:     slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Period:     time.Hour,
		Recheck:    20 * time.Millisecond,
		Grace:      200 * time.Millisecond,
	}
	if tweak != nil {
		tweak(&cfg)
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	passes := &passLog{}
	r.passHook = passes.hook
	r.probeHook = passes.probe
	r.selfPID = 1
	return &testReaper{Reaper: r, sessions: sessions, guard: guard, logs: logs, passes: passes}
}

// start runs the loop until the test ends and waits for its first pass.
func (tr *testReaper) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, 5*time.Second, "the first full pass", func() bool { return tr.passes.full() >= 1 })
}

// waitFor polls cond until it holds or timeout passes.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
