package daemon

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/lifecycle"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoreap"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// ladoReapProcs is a process table the reaper scans and signals in tests, on
// any system. A signaled process ends.
type ladoReapProcs struct {
	mu        sync.Mutex
	supported bool
	procs     map[int]ladoreap.Proc
	scans     int
	signals   []string
}

func newLadoReapProcs(procs ...ladoreap.Proc) *ladoReapProcs {
	p := &ladoReapProcs{supported: true, procs: map[int]ladoreap.Proc{}}
	for _, proc := range procs {
		p.procs[proc.PID] = proc
	}
	return p
}

func (p *ladoReapProcs) Supported() bool { return p.supported }

func (p *ladoReapProcs) Scan(context.Context) ([]ladoreap.Proc, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scans++
	out := make([]ladoreap.Proc, 0, len(p.procs))
	for _, proc := range p.procs {
		out = append(out, proc)
	}
	return out, nil
}

func (p *ladoReapProcs) Signal(t ladoreap.Target, sig ladoreap.Signal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	proc, ok := p.procs[t.PID]
	if !ok {
		return ladoreap.ErrGone
	}
	if proc.Start != t.Start || proc.Mark != t.Mark {
		return ladoreap.ErrChanged
	}
	name := "TERM"
	if sig == ladoreap.SigKill {
		name = "KILL"
	}
	p.signals = append(p.signals, name+":"+proc.Mark)
	delete(p.procs, t.PID)
	return nil
}

func (p *ladoReapProcs) state() (scans int, signals []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scans, append([]string(nil), p.signals...)
}

// ladoReapParts is the daemon's real store, session manager and lifecycle
// with one LADO execution worker that is still running.
type ladoReapParts struct {
	store    *sqlite.Store
	sessions *sessionmanager.Manager
	lcm      *lifecycle.Manager
	worker   domain.SessionID
}

func newLadoReapParts(t *testing.T) ladoReapParts {
	t.Helper()
	ctx := context.Background()
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: t.TempDir(), RegisteredAt: at}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	rec, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		ClientRequestID: domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-1", Role: domain.LadoRoleSingle, Attempt: 1}),
		CreatedAt:       at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return ladoReapParts{
		store:    store,
		sessions: sessionmanager.New(sessionmanager.Deps{Store: store, DataDir: t.TempDir()}),
		lcm:      lifecycle.New(store, nil),
		worker:   rec.ID,
	}
}

// ladoReapOwnerKey is the key the session manager marks workers with.
func ladoReapOwnerKey(m *sessionmanager.Manager) string {
	return reflect.ValueOf(m).Elem().FieldByName("ladoOwnerKey").String()
}

// ladoReapLog is a log the reaper's goroutine writes while the test reads.
type ladoReapLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *ladoReapLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *ladoReapLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func waitLadoReap(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The wiring gives the session manager and the reaper the same installation
// key, so the reaper knows the mark the session manager puts on a worker. It
// scans once at start, again only after the lifecycle reports the worker's
// end, then ends the worker's process and leaves an unmarked one, and stops
// with ctx (issue #249).
func TestLadoReapWiringReapsAMarkedWorkerAfterItsEnd(t *testing.T) {
	parts := newLadoReapParts(t)
	dataDir := t.TempDir()
	key, err := ladoreap.LoadInstallKey(dataDir)
	if err != nil {
		t.Fatalf("LoadInstallKey: %v", err)
	}
	mark := domain.LadoOwnerMark(key, parts.worker)
	procs := newLadoReapProcs(
		ladoreap.Proc{PID: 4001, PPID: 1, Start: 11, Owned: true, EnvRead: true, Mark: mark},
		ladoreap.Proc{PID: 4002, PPID: 1, Start: 12, Owned: true, EnvRead: true},
	)
	var logged ladoReapLog
	log := slog.New(slog.NewTextHandler(&logged, nil))
	loop := wireLadoReap(dataDir, parts.sessions, parts.lcm, parts.store, log, ladoReapDeps{
		procs: procs, period: time.Hour, recheck: 10 * time.Millisecond, grace: time.Hour,
		getenv: func(string) string { return "" },
	})
	if loop == nil {
		t.Fatalf("wireLadoReap = nil; log %q", logged.String())
	}
	if got := ladoReapOwnerKey(parts.sessions); got != key || mark == "" {
		t.Fatalf("session manager key = %q, want the reaper's %q", got, key)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := loop.Start(ctx)
	waitLadoReap(t, "the start scan", func() bool { scans, _ := procs.state(); return scans == 1 })
	time.Sleep(100 * time.Millisecond)
	if scans, signals := procs.state(); scans != 1 || len(signals) != 0 {
		t.Fatalf("without a notification: scans=%d signals=%v, want one scan and no signal", scans, signals)
	}

	if err := parts.lcm.MarkTerminated(context.Background(), parts.worker); err != nil {
		t.Fatalf("MarkTerminated: %v", err)
	}
	waitLadoReap(t, "the worker's process to end", func() bool { _, signals := procs.state(); return len(signals) == 1 })
	scans, signals := procs.state()
	if scans != 2 || signals[0] != "TERM:"+mark {
		t.Fatalf("after the end: scans=%d signals=%v, want a second scan and SIGTERM to the marked process", scans, signals)
	}
	procs.mu.Lock()
	_, unmarkedAlive := procs.procs[4002]
	procs.mu.Unlock()
	if !unmarkedAlive {
		t.Fatal("the unmarked process was signaled")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop with ctx")
	}
	if !strings.Contains(logged.String(), "LADO reap is on") {
		t.Fatalf("log %q, want the reaper's start line", logged.String())
	}
}

// AO_LADO_REAP=observe and an unknown value both only log.
func TestLadoReapWiringObserveModeSignalsNothing(t *testing.T) {
	for _, mode := range []string{"observe", "off-by-typo"} {
		t.Run(mode, func(t *testing.T) {
			parts := newLadoReapParts(t)
			dataDir := t.TempDir()
			key, err := ladoreap.LoadInstallKey(dataDir)
			if err != nil {
				t.Fatalf("LoadInstallKey: %v", err)
			}
			procs := newLadoReapProcs(ladoreap.Proc{PID: 4001, PPID: 1, Start: 11, Owned: true, EnvRead: true, Mark: domain.LadoOwnerMark(key, parts.worker)})
			var logged ladoReapLog
			loop := wireLadoReap(dataDir, parts.sessions, parts.lcm, parts.store, slog.New(slog.NewTextHandler(&logged, nil)), ladoReapDeps{
				procs: procs, period: time.Hour, recheck: 10 * time.Millisecond, grace: time.Hour,
				getenv: func(name string) string {
					if name == ladoreap.ModeEnv {
						return mode
					}
					return ""
				},
			})
			if loop == nil {
				t.Fatal("wireLadoReap = nil")
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := loop.Start(ctx)
			defer func() { cancel(); <-done }()
			if err := parts.lcm.MarkTerminated(context.Background(), parts.worker); err != nil {
				t.Fatalf("MarkTerminated: %v", err)
			}
			waitLadoReap(t, "the observed target", func() bool { return strings.Contains(logged.String(), "result=observe") })
			if _, signals := procs.state(); len(signals) != 0 {
				t.Fatalf("signals = %v, want none", signals)
			}
		})
	}
}

// Without a key file the daemon starts with no marks and no reaper, and only
// warns; the lifecycle's session ends report to no one. A system the reaper
// cannot scan, or a session manager double, wires nothing either.
func TestLadoReapWiringIsOffWithoutAKeyOrSupport(t *testing.T) {
	parts := newLadoReapParts(t)
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	procs := newLadoReapProcs()
	var logged ladoReapLog
	if loop := wireLadoReap(blocked, parts.sessions, parts.lcm, parts.store, slog.New(slog.NewTextHandler(&logged, nil)), ladoReapDeps{procs: procs}); loop != nil {
		t.Fatal("wireLadoReap without a key file is on")
	}
	if got := ladoReapOwnerKey(parts.sessions); got != "" {
		t.Fatalf("session manager key = %q, want none", got)
	}
	if !strings.Contains(logged.String(), "level=WARN") {
		t.Fatalf("log %q, want a warning", logged.String())
	}
	if err := parts.lcm.MarkTerminated(context.Background(), parts.worker); err != nil {
		t.Fatalf("MarkTerminated: %v", err)
	}

	unsupported := newLadoReapProcs()
	unsupported.supported = false
	if loop := wireLadoReap(t.TempDir(), parts.sessions, parts.lcm, parts.store, nil, ladoReapDeps{procs: unsupported}); loop != nil {
		t.Fatal("wireLadoReap on an unsupported system is on")
	}
	if loop := wireLadoReap(t.TempDir(), struct{}{}, parts.lcm, parts.store, nil, ladoReapDeps{procs: procs}); loop != nil {
		t.Fatal("wireLadoReap without the session manager is on")
	}
	if got := ladoReapOwnerKey(parts.sessions); got != "" {
		t.Fatalf("session manager key = %q, want none", got)
	}
	if scans, _ := procs.state(); scans != 0 {
		t.Fatalf("scans = %d, want none", scans)
	}

	var off *ladoReapLoop
	select {
	case <-off.Start(context.Background()):
	case <-time.After(time.Second):
		t.Fatal("a nil loop's done channel is open")
	}
}

// The tests above call wireLadoReap themselves: only the text of Run shows that the daemon calls it, and where (#117).
func TestLadoReapHooksStayInDaemonRun(t *testing.T) {
	raw, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, hook := range []string{"os.Unsetenv(domain.LadoOwnerEnv)", "wireLadoReap(", "ladoReap.Start(ctx)", "<-ladoReapDone"} {
		if n := strings.Count(src, hook); n != 1 {
			t.Errorf("daemon.go has %s %d times, want once", hook, n)
		}
	}
	wired := strings.Index(src, "wireLadoReap(")
	for _, later := range []string{"lcStack.StartActivityObserver(", "wireLadoWork(", "ReconcileStartupSafety(ctx)"} {
		switch at := strings.Index(src, later); {
		case at < 0:
			t.Errorf("daemon.go no longer has %s; check this test", later)
		case wired > at:
			t.Errorf("daemon.go has wireLadoReap( after %s: a worker could start without the owner mark", later)
		}
	}
}
