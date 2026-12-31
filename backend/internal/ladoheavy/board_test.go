package ladoheavy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/datadirlock"
)

func TestLadoUnionLengthCountsOverlapOnce(t *testing.T) {
	s := int64(time.Second)
	cases := []struct {
		name  string
		spans []span
		want  time.Duration
	}{
		{"none", nil, 0},
		{"one", []span{{0, 3 * s}}, 3 * time.Second},
		{"apart", []span{{0, s}, {5 * s, 7 * s}}, 3 * time.Second},
		{"overlapping", []span{{0, 4 * s}, {2 * s, 6 * s}}, 6 * time.Second},
		{"inside", []span{{0, 10 * s}, {2 * s, 3 * s}}, 10 * time.Second},
		{"unsorted touching", []span{{4 * s, 6 * s}, {0, 4 * s}}, 6 * time.Second},
	}
	for _, c := range cases {
		if got := unionLength(c.spans); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestLadoBoardWaitedReadsRecordsAndLiveTickets(t *testing.T) {
	dataDir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	for _, w := range [][2]int{{0, 10}, {5, 20}, {100, 110}} {
		if err := recordWait(dataDir, "s/1", at(w[0]), at(w[1])); err != nil {
			t.Fatal(err)
		}
	}
	board := Board{DataDir: dataDir}
	if got := board.Waited("s/1"); got != 30*time.Second {
		t.Fatalf("Waited = %s, want 30s", got)
	}
	if got := board.Waited("other"); got != 0 {
		t.Fatalf("Waited(other) = %s", got)
	}
	if _, err := os.Stat(filepath.Join(Dir(dataDir), waitedDir, "x-"+fmt.Sprintf("%x", "s/1"))); err != nil {
		t.Fatalf("a session id with a slash should be hex-encoded: %v", err)
	}

	// A ticket held now counts from its time up to now.
	tk, err := newTicket(context.Background(), dataDir, holder{Session: "s/1", Command: "go test", PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	defer tk.drop()
	time.Sleep(50 * time.Millisecond)
	if got := board.Waited("s/1"); got < 30*time.Second+50*time.Millisecond {
		t.Fatalf("Waited with a live ticket = %s", got)
	}
}

func TestLadoBoardWaitedSinceCountsOnlyLaterWaits(t *testing.T) {
	dataDir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	for _, w := range [][2]int{{0, 10}, {5, 20}, {100, 110}} {
		if err := recordWait(dataDir, "s", at(w[0]), at(w[1])); err != nil {
			t.Fatal(err)
		}
	}
	board := Board{DataDir: dataDir}
	for _, c := range []struct {
		name  string
		since time.Time
		want  time.Duration
	}{
		{"zero time", time.Time{}, 30 * time.Second},
		{"before every wait", at(-10), 30 * time.Second},
		{"inside two overlapping waits", at(8), 22 * time.Second},
		{"at the end of a wait", at(20), 10 * time.Second},
		{"between waits", at(50), 10 * time.Second},
		{"inside the last wait", at(105), 5 * time.Second},
		{"after every wait", at(200), 0},
	} {
		if got := board.WaitedSince("s", c.since); got != c.want {
			t.Errorf("%s: WaitedSince = %s, want %s", c.name, got, c.want)
		}
	}
	if got := board.WaitedSince("other", time.Time{}); got != 0 {
		t.Errorf("WaitedSince(other) = %s", got)
	}

	// A wait going on now counts from since, not from its ticket's time.
	tk, err := newTicket(context.Background(), dataDir, holder{Session: "s", Command: "go test", PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	defer tk.drop()
	time.Sleep(50 * time.Millisecond)
	since := time.Now()
	time.Sleep(50 * time.Millisecond)
	if got := board.WaitedSince("s", since); got < 50*time.Millisecond || got > time.Since(since) {
		t.Errorf("WaitedSince with a live ticket = %s, want 50ms to %s", got, time.Since(since))
	}
}

func TestLadoBoardPruneRemovesWhatDeadRunsLeft(t *testing.T) {
	dataDir := t.TempDir()
	heavy := Dir(dataDir)
	tickets := filepath.Join(heavy, ticketsDir)
	slots := filepath.Join(heavy, slotsDir)
	for _, dir := range []string{tickets, slots} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	old := ticketName(time.Now().Add(-time.Minute), 4242)
	orphan := ticketName(time.Now().Add(-time.Minute), 4343)
	young := ticketName(time.Now(), 4444)
	for _, name := range []string{old, old + ".json", orphan + ".json", young, young + ".json"} {
		if err := os.WriteFile(filepath.Join(tickets, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	live, err := newTicket(context.Background(), dataDir, holder{Session: "live", PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	defer live.drop()
	// A live ticket that is old must survive its probe.
	agedLive := ticketName(time.Now().Add(-time.Minute), os.Getpid())
	agedLock, err := datadirlock.AcquireNamed(context.Background(), tickets, agedLive, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agedLock.Release() }()

	held := holdSlot(t, dataDir, 0, holder{Session: "a"})
	defer func() { _ = held.Release() }()
	if err := writeHolder(filepath.Join(slots, "slot-1.json"), holder{Session: "dead"}); err != nil {
		t.Fatal(err)
	}

	if err := recordWait(dataDir, "gone", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := recordWait(dataDir, "recent", time.Now().Add(-time.Minute), time.Now()); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(filepath.Join(heavy, waitedDir, "gone"), stale, stale); err != nil {
		t.Fatal(err)
	}

	if err := (Board{DataDir: dataDir}).Prune(time.Now().Add(-2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	for path, want := range map[string]bool{
		filepath.Join(tickets, old):               false,
		filepath.Join(tickets, old+".json"):       false,
		filepath.Join(tickets, orphan+".json"):    false,
		filepath.Join(tickets, young):             true,
		filepath.Join(tickets, young+".json"):     true,
		filepath.Join(tickets, live.name):         true,
		filepath.Join(tickets, agedLive):          true,
		filepath.Join(slots, "slot-0.json"):       true,
		filepath.Join(slots, "slot-1.json"):       false,
		filepath.Join(heavy, waitedDir, "gone"):   false,
		filepath.Join(heavy, waitedDir, "recent"): true,
	} {
		if exists(path) != want {
			t.Errorf("%s exists=%v, want %v", path, !want, want)
		}
	}
}

func TestLadoPolicyReadWrite(t *testing.T) {
	dataDir := t.TempDir()
	if _, err := ReadPolicy(dataDir); !isNotExist(err) {
		t.Fatalf("missing policy: %v, want not-exist", err)
	}
	writePolicy(t, dataDir, 2)
	path := filepath.Join(Dir(dataDir), policyFile)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != `{"maxRuns":2}` {
		t.Fatalf("policy.json %q, %v", data, err)
	}
	if p, err := ReadPolicy(dataDir); err != nil || p.MaxRuns != 2 {
		t.Fatalf("ReadPolicy = %+v, %v", p, err)
	}

	// The same policy again does not touch the file.
	stale := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, stale, stale); err != nil {
		t.Fatal(err)
	}
	writePolicy(t, dataDir, 2)
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stale) {
		t.Fatalf("an unchanged policy was rewritten: %v", err)
	}
	writePolicy(t, dataDir, 0)
	if p, err := ReadPolicy(dataDir); err != nil || p.MaxRuns != 0 {
		t.Fatalf("ReadPolicy after 0 = %+v, %v", p, err)
	}
	if err := WritePolicy(dataDir, Policy{MaxRuns: -1}); err == nil {
		t.Fatal("a negative maxRuns was written")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPolicy(dataDir); err == nil || isNotExist(err) {
		t.Fatalf("a broken policy read as %v", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(Dir(dataDir), ".*.tmp"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func TestLadoCommandNameHidesArguments(t *testing.T) {
	cases := map[string][]string{
		"gradlew clean build": {"./gradlew", "clean", "build", "containerTest"},
		"gradlew":             {"./gradlew", "--no-daemon", "clean", "build"},
		"go test":             {"/usr/local/go/bin/go", "test", "-run", "X", "./..."},
		"npx vitest run":      {"npx", "vitest", "run", "src/a.test.ts"},
		"npm":                 {`C:\tools\npm`, "--token=abc"},
		"sh":                  {"sh", "-c", "curl -H 'Authorization: x'"},
	}
	for want, argv := range cases {
		if got := commandName(argv); got != want {
			t.Errorf("commandName(%q) = %q, want %q", argv, got, want)
		}
	}
}
