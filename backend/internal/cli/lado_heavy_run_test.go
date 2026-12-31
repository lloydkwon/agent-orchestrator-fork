//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/datadirlock"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
)

// ladoHeavyTestDir is a data folder whose policy gives maxRuns turns.
func ladoHeavyTestDir(t *testing.T, maxRuns int) string {
	t.Helper()
	setConfigEnv(t)
	dataDir := t.TempDir()
	t.Setenv("AO_DATA_DIR", dataDir)
	t.Setenv("AO_SESSION_ID", "demo-1")
	if err := ladoheavy.WritePolicy(dataDir, ladoheavy.Policy{MaxRuns: maxRuns}); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

// holdLadoHeavySlot holds slot 0 as another session's run would, until the
// returned func is called.
func holdLadoHeavySlot(t *testing.T, dataDir string) func() {
	t.Helper()
	dir := filepath.Join(ladoheavy.Dir(dataDir), "slots")
	lock, err := datadirlock.AcquireNamed(context.Background(), dir, "slot-0", 0)
	if err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(dir, "slot-0.json")
	data, err := json.Marshal(map[string]any{
		"session": "other-1", "command": "gradlew build", "pid": os.Getpid(), "since": time.Now().Add(-5 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(info, data, 0o600); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = os.Remove(info)
		_ = lock.Release()
	}
	t.Cleanup(release)
	return release
}

func ladoHeavyExitCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var exit exitError
	if !errors.As(err, &exit) {
		t.Fatalf("error %v is not an exit code", err)
	}
	return exit.code
}

func TestLadoHeavyPassesStreamsAndExitCode(t *testing.T) {
	ladoHeavyTestDir(t, 1)
	script := `cat; echo "turn=$` + domain.LadoHeavyTurnEnv + `"; echo to-stderr >&2; exit 3`
	for _, args := range [][]string{
		{"lado", "heavy", "--", "sh", "-c", script},
		{"lado", "heavy", "sh", "-c", script},
	} {
		out, errOut, err := executeCLI(t, Deps{In: strings.NewReader("from stdin\n")}, args...)
		if code := ladoHeavyExitCode(t, err); code != 3 {
			t.Fatalf("%v: exit code %d (%v), want 3", args, code, err)
		}
		if out != "from stdin\nturn=1\n" {
			t.Fatalf("%v: stdout %q, want the command's input and the turn mark", args, out)
		}
		if !strings.Contains(errOut, "to-stderr\n") {
			t.Fatalf("%v: stderr %q lacks the command's stderr", args, errOut)
		}
	}
	out, _, err := executeCLI(t, Deps{In: strings.NewReader("")}, "lado", "heavy", "--", "sh", "-c", "echo ok")
	if err != nil || out != "ok\n" {
		t.Fatalf("a command that succeeds: out %q, err %v", out, err)
	}
}

func TestLadoHeavyRefusesNoCommand(t *testing.T) {
	ladoHeavyTestDir(t, 1)
	for _, args := range [][]string{{"lado", "heavy"}, {"lado", "heavy", "--"}} {
		_, _, err := executeCLI(t, Deps{In: strings.NewReader("")}, args...)
		var usage usageError
		if !errors.As(err, &usage) {
			t.Fatalf("%v: err %v, want a usage error", args, err)
		}
	}
}

func TestLadoHeavyNotFoundExitCode(t *testing.T) {
	ladoHeavyTestDir(t, 1)
	_, _, err := executeCLI(t, Deps{In: strings.NewReader("")}, "lado", "heavy", "--", "ao-lado-heavy-no-such-program")
	if code := ladoHeavyExitCode(t, err); code != ladoheavy.ExitNotFound {
		t.Fatalf("exit code %d (%v), want %d", code, err, ladoheavy.ExitNotFound)
	}
}

// A heavy command run inside a turn (a script that wraps a build again) runs
// at once, even while every turn is held.
func TestLadoHeavyNestedRunDoesNotWait(t *testing.T) {
	dataDir := ladoHeavyTestDir(t, 1)
	holdLadoHeavySlot(t, dataDir)
	t.Setenv(domain.LadoHeavyTurnEnv, domain.LadoHeavyTurnOn)
	done := make(chan string, 1)
	go func() {
		out, _, _ := executeCLI(t, Deps{In: strings.NewReader("")}, "lado", "heavy", "--", "sh", "-c", "echo inner")
		done <- out
	}()
	select {
	case out := <-done:
		if out != "inner\n" {
			t.Fatalf("stdout %q, want inner", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a run inside a turn waited for another turn")
	}
}

func TestLadoHeavyRunsWhenTurnFolderIsBroken(t *testing.T) {
	dataDir := ladoHeavyTestDir(t, 1)
	heavyDir := ladoheavy.Dir(dataDir)
	// A file where the waiting line's folder belongs: no ticket can be made.
	if err := os.WriteFile(filepath.Join(heavyDir, "tickets"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := executeCLI(t, Deps{In: strings.NewReader("")}, "lado", "heavy", "--", "sh", "-c", "echo ran")
	if err != nil || out != "ran\n" {
		t.Fatalf("the command did not run: out %q, stderr %q, err %v", out, errOut, err)
	}
	logged, readErr := os.ReadFile(filepath.Join(heavyDir, "errors.log"))
	if readErr != nil || !strings.Contains(string(logged), "session=demo-1") {
		t.Fatalf("errors.log = %q (%v), want the failure", logged, readErr)
	}

	// errors.log cannot be written either: the failure goes to stderr.
	if err := os.Remove(filepath.Join(heavyDir, "errors.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(heavyDir, "errors.log"), 0o750); err != nil {
		t.Fatal(err)
	}
	out, errOut, err = executeCLI(t, Deps{In: strings.NewReader("")}, "lado", "heavy", "--", "sh", "-c", "echo ran")
	if err != nil || out != "ran\n" {
		t.Fatalf("the command did not run: out %q, stderr %q, err %v", out, errOut, err)
	}
	if !strings.Contains(errOut, "running the command without a turn") {
		t.Fatalf("stderr %q does not tell the turn failed", errOut)
	}
}

func TestLadoHeavyShowsItsPlaceWhileWaiting(t *testing.T) {
	dataDir := ladoHeavyTestDir(t, 1)
	release := holdLadoHeavySlot(t, dataDir)
	stderr := &lockedBuffer{}
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		var out lockedBuffer
		cmd := NewRootCommand(Deps{In: strings.NewReader(""), Out: &out, Err: stderr, Sleep: func(time.Duration) {}})
		cmd.SetArgs([]string{"lado", "heavy", "--", "sh", "-c", "echo after-wait"})
		err := cmd.Execute()
		done <- result{out.String(), err}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(stderr.String(), "running: gradlew build") {
		select {
		case r := <-done:
			t.Fatalf("the command ran while every turn was held: %+v, stderr %q", r, stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no waiting line on stderr: %q", stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, want := range []string{"waiting for a heavy-run turn for sh", "number 1 in line", "1 of 1 turns in use", "session other-1"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr %q lacks %q", stderr.String(), want)
		}
	}
	// The run ahead started 5 seconds before the test began to wait.
	if !regexp.MustCompile(`running: gradlew build \(session other-1, for ([5-9]|[1-5][0-9])s\)`).MatchString(stderr.String()) {
		t.Fatalf("stderr %q does not show how long the run ahead has run", stderr.String())
	}
	release()
	select {
	case r := <-done:
		if r.err != nil || r.out != "after-wait\n" {
			t.Fatalf("after the turn freed: out %q, err %v", r.out, r.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the command did not start after the turn freed")
	}
}
