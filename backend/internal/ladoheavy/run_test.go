package ladoheavy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/datadirlock"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// runEcho runs the echo helper through Run with stdin as its input.
func runEcho(t *testing.T, dataDir, stdin, exit string) (code int, stdout, stderr string, err error) {
	t.Helper()
	t.Setenv(envMode, "echo")
	t.Setenv(envExit, exit)
	out, errOut := &syncBuffer{}, &syncBuffer{}
	code, err = Run(context.Background(), Request{
		DataDir: dataDir,
		Session: "sess-1",
		Argv:    []string{os.Args[0]},
		Stdin:   strings.NewReader(stdin),
		Stdout:  out,
		Stderr:  errOut,
	})
	return code, out.String(), errOut.String(), err
}

func TestLadoRunPassesStreamsAndExitCode(t *testing.T) {
	dataDir := t.TempDir()
	writePolicy(t, dataDir, 1)
	code, stdout, stderr, err := runEcho(t, dataDir, "hello\nworld\n", "3")
	if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Fatalf("exit code %d, want 3", code)
	}
	if stdout != "hello\nworld\n" {
		t.Fatalf("stdout %q", stdout)
	}
	if stderr != "turn=1\n" {
		t.Fatalf("stderr %q, want the child to see the turn mark and nothing else", stderr)
	}
	slots, _ := filepath.Glob(filepath.Join(Dir(dataDir), slotsDir, "*.json"))
	if len(slots) != 0 {
		t.Fatalf("slot notes left: %v", slots)
	}
}

func TestLadoRunWithoutPolicyRunsAtOnce(t *testing.T) {
	dataDir := t.TempDir()
	code, stdout, stderr, err := runEcho(t, dataDir, "x", "0")
	if err != nil || code != 0 || stdout != "x" {
		t.Fatalf("Run = %d, %q, %v", code, stdout, err)
	}
	if stderr != "turn=\n" {
		t.Fatalf("stderr %q: a run without a turn must not set the mark", stderr)
	}
	writePolicy(t, dataDir, 0)
	if _, _, stderr, _ = runEcho(t, dataDir, "", "0"); stderr != "turn=\n" {
		t.Fatalf("maxRuns 0: stderr %q", stderr)
	}
}

func TestLadoRunNotFound(t *testing.T) {
	code, err := Run(context.Background(), Request{DataDir: t.TempDir(), Argv: []string{"ladoheavy-no-such-program"}})
	if code != ExitNotFound || err == nil {
		t.Fatalf("Run = %d, %v; want 127 and an error", code, err)
	}
}

// A command started inside a turn does not wait again, even when every
// turn is taken (its own included).
func TestLadoRunNestedDoesNotWait(t *testing.T) {
	dataDir := t.TempDir()
	writePolicy(t, dataDir, 1)
	lock := holdSlot(t, dataDir, 0, holder{Session: "other", Command: "gradlew build", PID: 1, Since: time.Now()})
	defer func() { _ = lock.Release() }()
	t.Setenv(domain.LadoHeavyTurnEnv, domain.LadoHeavyTurnOn)

	t.Setenv(envMode, "echo")
	t.Setenv(envExit, "0")
	done := make(chan int, 1)
	go func() {
		code, _ := Run(context.Background(), Request{DataDir: dataDir, Argv: []string{os.Args[0]}, Stdin: strings.NewReader("")})
		done <- code
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a nested run waited for a turn")
	}
}

// When the tickets cannot be written, the failure goes to errors.log and
// the command runs without a turn.
func TestLadoRunLogsBrokenTurnAndRuns(t *testing.T) {
	dataDir := t.TempDir()
	writePolicy(t, dataDir, 1)
	if err := os.WriteFile(filepath.Join(Dir(dataDir), ticketsDir), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr, err := runEcho(t, dataDir, "ran", "0")
	if err != nil || code != 0 || stdout != "ran" {
		t.Fatalf("Run = %d, %q, %v", code, stdout, err)
	}
	if stderr != "turn=\n" {
		t.Fatalf("stderr %q: the failure belongs in errors.log", stderr)
	}
	logged, err := os.ReadFile(filepath.Join(Dir(dataDir), errorsLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "session=sess-1") || !strings.Contains(string(logged), "ticket") {
		t.Fatalf("errors.log %q", logged)
	}
}

// When even errors.log cannot be written, the failure goes to stderr and
// the command still runs.
func TestLadoRunReportsOnStderrWhenFolderIsBroken(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "lado"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Dir(dataDir), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr, err := runEcho(t, dataDir, "ran", "0")
	if err != nil || code != 0 || stdout != "ran" {
		t.Fatalf("Run = %d, %q, %v", code, stdout, err)
	}
	if !strings.Contains(stderr, "ao lado heavy:") || !strings.Contains(stderr, "without a turn") {
		t.Fatalf("stderr %q, want the failure reported", stderr)
	}
}

func TestLadoErrorsLogIsCapped(t *testing.T) {
	dataDir := t.TempDir()
	path := filepath.Join(Dir(dataDir), errorsLogFile)
	if err := os.MkdirAll(Dir(dataDir), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, errorsLogMax-10), 0o600); err != nil {
		t.Fatal(err)
	}
	if !logFailure(dataDir, "s", os.ErrPermission) {
		t.Fatal("logFailure failed")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 200 {
		t.Fatalf("errors.log is %d bytes; it should have started over", info.Size())
	}
}

// While it waits, Run says on stderr where it stands and what runs ahead,
// and the wait is recorded after.
func TestLadoRunTellsWhatItWaitsFor(t *testing.T) {
	dataDir := t.TempDir()
	writePolicy(t, dataDir, 1)
	lock := holdSlot(t, dataDir, 0, holder{Session: "other-7", Command: "gradlew build", PID: 1, Since: time.Now().Add(-90 * time.Second)})
	t.Setenv(envMode, "echo")
	t.Setenv(envExit, "0")
	stderr := &syncBuffer{}
	done := make(chan int, 1)
	go func() {
		code, _ := Run(context.Background(), Request{
			DataDir: dataDir, Session: "sess-w", Argv: []string{os.Args[0], "--secret=x"},
			Stdin: strings.NewReader(""), Stdout: &syncBuffer{}, Stderr: stderr,
		})
		done <- code
	}()
	waitFor(t, 10*time.Second, "the waiting line", func() bool { return strings.Contains(stderr.String(), "waiting") })
	line := stderr.String()
	for _, want := range []string{"number 1 in line", "1 of 1 turns in use", "gradlew build", "session other-7", "for 1m3"} {
		if !strings.Contains(line, want) {
			t.Fatalf("waiting line %q lacks %q", line, want)
		}
	}
	if strings.Contains(line, "secret") {
		t.Fatalf("waiting line %q shows an argument", line)
	}
	time.Sleep(200 * time.Millisecond)
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not take the freed turn")
	}
	if !strings.Contains(stderr.String(), "got a turn after") {
		t.Fatalf("stderr %q lacks the turn line", stderr.String())
	}
	if waited := (Board{DataDir: dataDir}).Waited("sess-w"); waited < 200*time.Millisecond {
		t.Fatalf("Waited = %s", waited)
	}
}

// holdSlot takes slot index the way a running command does.
func holdSlot(t *testing.T, dataDir string, index int, h holder) *datadirlock.Lock {
	t.Helper()
	dir := filepath.Join(Dir(dataDir), slotsDir)
	lock, err := datadirlock.AcquireNamed(context.Background(), dir, slotName(index), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeHolder(filepath.Join(dir, slotName(index)+".json"), h); err != nil {
		t.Fatal(err)
	}
	return lock
}
