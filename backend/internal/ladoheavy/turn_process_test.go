package ladoheavy

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Five real processes share two turns: no more than two commands run at any
// moment, and they get their turns in the order their tickets were taken,
// though each runs from a different folder (separate copies of a repository).
func TestLadoTurnsCapConcurrencyAndKeepOrder(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "log")
	release := filepath.Join(t.TempDir(), "release")
	writePolicy(t, dataDir, 2)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	const n = 5
	wrappers := make([]*wrapper, n)
	for i := range n {
		id := strconv.Itoa(i)
		w := startWrapper(t, wrapOptions{
			dataDir: dataDir, session: "s" + id, log: logPath, id: id,
			sleep: 700 * time.Millisecond, waitFile: release, dir: t.TempDir(),
		})
		wrappers[i] = w
		// The next one starts only once this one is in line or running, so
		// the line order is i's order.
		waitFor(t, 30*time.Second, "wrapper "+id+" in line", func() bool {
			return hasTicket(dataDir, w.cmd.Process.Pid) || logHas(t, logPath, "start "+id+" ")
		})
		// Spreads the waiters' polls so one that skipped the line would get ahead.
		time.Sleep(pollInterval / 3)
	}
	waitFor(t, 30*time.Second, "0 and 1 running", func() bool {
		return logHas(t, logPath, "start 0 ") && logHas(t, logPath, "start 1 ")
	})
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i, w := range wrappers {
		select {
		case err := <-w.done:
			if err != nil {
				t.Fatalf("wrapper %d: %v\n%s", i, err, w.out.String())
			}
			w.done <- nil
		case <-time.After(30 * time.Second):
			t.Fatalf("wrapper %d did not finish", i)
		}
	}

	lines := logLines(t, logPath)
	log := strings.Join(lines, "\n")
	running, most := 0, 0
	turns := map[string]int64{}
	for _, line := range lines {
		fields := strings.Fields(line)
		switch fields[0] {
		case "turn":
			at, err := strconv.ParseInt(fields[2], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			turns[fields[1]] = at
		case "start":
			running++
		case "end":
			running--
		}
		most = max(most, running)
	}
	if most > 2 {
		t.Fatalf("%d commands ran at once, want at most 2; log:\n%s", most, log)
	}
	if most < 2 {
		t.Fatalf("never two commands at once; the turns did not run side by side")
	}
	for i := range n {
		id := strconv.Itoa(i)
		at, ok := turns[id]
		if !ok {
			t.Fatalf("command %s ran without a turn; log:\n%s", id, log)
		}
		if i > 0 && at < turns[strconv.Itoa(i-1)] {
			t.Fatalf("command %d got its turn before %d; log:\n%s", i, i-1, log)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(Dir(dataDir), ticketsDir))
	if len(entries) != 0 {
		t.Fatalf("tickets left behind: %v", entries)
	}
}

// A run that took its turn under a larger policy still counts after the
// policy is lowered: no new turn starts beside it.
func TestLadoTakeSlotCountsRunsAboveALoweredPolicy(t *testing.T) {
	dataDir := t.TempDir()
	older := holdSlot(t, dataDir, 1, holder{Session: "older"})
	defer func() { _ = older.Release() }()

	got, err := takeSlot(context.Background(), dataDir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		got.release()
		t.Fatalf("took slot %d while a run above the lowered policy goes on", got.index)
	}
	if err := older.Release(); err != nil {
		t.Fatal(err)
	}
	got, err = takeSlot(context.Background(), dataDir, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer got.release()
	if got == nil || got.index != 0 {
		t.Fatalf("after the older run ended: %+v, want slot 0", got)
	}
}

// Killing the holder outright frees its turn for the next waiter within
// five seconds.
func TestLadoTurnFreedWhenHolderIsKilled(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "log")
	writePolicy(t, dataDir, 1)

	holder := startWrapper(t, wrapOptions{dataDir: dataDir, log: logPath, id: "a", sleep: time.Minute})
	waitFor(t, 10*time.Second, "a running", func() bool { return logHas(t, logPath, "start a ") })
	next := startWrapper(t, wrapOptions{dataDir: dataDir, log: logPath, id: "b"})
	waitFor(t, 10*time.Second, "b in line", func() bool { return hasTicket(dataDir, next.cmd.Process.Pid) })

	killed := time.Now()
	if err := holder.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "b running after a was killed", func() bool { return logHas(t, logPath, "start b ") })
	t.Logf("b started %s after a was killed", time.Since(killed).Round(time.Millisecond))
	childOfA := childPID(t, logPath, "a")
	assertChildEnds(t, childOfA)
}

// A waiter that died leaves a ticket nobody holds; the line skips it.
func TestLadoTurnSkipsDeadWaiter(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "log")
	release := filepath.Join(t.TempDir(), "release")
	writePolicy(t, dataDir, 1)

	startWrapper(t, wrapOptions{dataDir: dataDir, log: logPath, id: "a", waitFile: release})
	waitFor(t, 10*time.Second, "a running", func() bool { return logHas(t, logPath, "start a ") })
	dead := startWrapper(t, wrapOptions{dataDir: dataDir, log: logPath, id: "b"})
	waitFor(t, 10*time.Second, "b in line", func() bool { return hasTicket(dataDir, dead.cmd.Process.Pid) })
	last := startWrapper(t, wrapOptions{dataDir: dataDir, log: logPath, id: "c"})
	waitFor(t, 10*time.Second, "c in line", func() bool { return hasTicket(dataDir, last.cmd.Process.Pid) })

	if err := dead.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-dead.done
	dead.done <- nil
	if !hasTicket(dataDir, dead.cmd.Process.Pid) {
		t.Fatal("a killed waiter's ticket should stay until someone meets it")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, deadTicketAge+5*time.Second, "c running past the dead ticket", func() bool { return logHas(t, logPath, "start c ") })
	if logHas(t, logPath, "start b ") {
		t.Fatal("the killed waiter's command ran")
	}
	if hasTicket(dataDir, dead.cmd.Process.Pid) {
		t.Fatal("the dead ticket was not removed")
	}
}

// A signal while waiting ends the wait with 128 plus its number and leaves
// the line clean.
func TestLadoTurnSignalWhileWaiting(t *testing.T) {
	if !signalsReachChild() {
		t.Skip("no SIGTERM on this OS")
	}
	t.Parallel()
	dataDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "log")
	release := filepath.Join(t.TempDir(), "release")
	writePolicy(t, dataDir, 1)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	startWrapper(t, wrapOptions{dataDir: dataDir, log: logPath, id: "a", waitFile: release})
	waitFor(t, 10*time.Second, "a running", func() bool { return logHas(t, logPath, "start a ") })
	waiting := startWrapper(t, wrapOptions{dataDir: dataDir, session: "w", log: logPath, id: "b"})
	waitFor(t, 10*time.Second, "b in line", func() bool { return hasTicket(dataDir, waiting.cmd.Process.Pid) })

	terminate(t, waiting.cmd.Process)
	select {
	case <-waiting.done:
		waiting.done <- nil
	case <-time.After(10 * time.Second):
		t.Fatal("the waiter did not stop on SIGTERM")
	}
	if code := waiting.cmd.ProcessState.ExitCode(); code != 143 {
		t.Fatalf("exit code %d, want 143\n%s", code, waiting.out.String())
	}
	if hasTicket(dataDir, waiting.cmd.Process.Pid) {
		t.Fatal("the waiter left its ticket")
	}
	if logHas(t, logPath, "start b ") {
		t.Fatal("the command ran after the wait was cancelled")
	}
	if got := (Board{DataDir: dataDir}).Waited("w"); got <= 0 {
		t.Fatalf("Waited = %s, want the cancelled wait recorded", got)
	}
}

func childPID(t *testing.T, logPath, id string) int {
	t.Helper()
	for _, line := range logLines(t, logPath) {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "start" && fields[1] == id {
			pid, err := strconv.Atoi(fields[2])
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
	}
	t.Fatalf("no start line for %s", id)
	return 0
}
