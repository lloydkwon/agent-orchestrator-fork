package ladoheavy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// The test binary doubles as the processes the tests start:
//
//	wrap   calls Run like `ao lado heavy -- <this binary in child mode>`
//	child  logs "turn <id> <unix ns>" when its wrapper holds a slot, then
//	       "start <id> <pid>", waits, logs "end <id>", exits
const (
	envMode     = "LADOHEAVY_TEST_MODE"
	envData     = "LADOHEAVY_TEST_DATA"
	envSession  = "LADOHEAVY_TEST_SESSION"
	envLog      = "LADOHEAVY_TEST_LOG"
	envID       = "LADOHEAVY_TEST_ID"
	envSleep    = "LADOHEAVY_TEST_SLEEP"
	envWaitFile = "LADOHEAVY_TEST_WAIT_FILE"
	envExit     = "LADOHEAVY_TEST_EXIT"
)

func TestMain(m *testing.M) {
	mode := os.Getenv(envMode)
	_ = os.Unsetenv(envMode)
	switch mode {
	case "wrap":
		os.Exit(helperWrap())
	case "child":
		os.Exit(helperChild())
	case "echo":
		os.Exit(helperEcho())
	}
	// A LADO worker running these tests passes its own marks on.
	_ = os.Unsetenv(domain.LadoHeavyEnv)
	_ = os.Unsetenv(domain.LadoHeavyTurnEnv)
	os.Exit(m.Run())
}

func helperWrap() int {
	_ = os.Unsetenv(domain.LadoHeavyTurnEnv)
	_ = os.Setenv(envMode, "child")
	code, err := Run(context.Background(), Request{
		DataDir: os.Getenv(envData),
		Session: domain.SessionID(os.Getenv(envSession)),
		Argv:    []string{os.Args[0]},
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return code
}

func helperChild() int {
	id := os.Getenv(envID)
	for _, h := range runningHolders(os.Getenv(envData)) {
		if h.PID == os.Getppid() {
			appendLog(fmt.Sprintf("turn %s %d", id, h.Since.UnixNano()))
		}
	}
	appendLog(fmt.Sprintf("start %s %d", id, os.Getpid()))
	if file := os.Getenv(envWaitFile); file != "" {
		for {
			if _, err := os.Stat(file); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if d, err := time.ParseDuration(os.Getenv(envSleep)); err == nil {
		time.Sleep(d)
	}
	appendLog("end " + id)
	code, _ := strconv.Atoi(os.Getenv(envExit))
	return code
}

// helperEcho copies stdin to stdout, reports the turn mark on stderr and
// exits with envExit.
func helperEcho() int {
	_, _ = io.Copy(os.Stdout, os.Stdin)
	fmt.Fprintf(os.Stderr, "turn=%s\n", os.Getenv(domain.LadoHeavyTurnEnv))
	code, _ := strconv.Atoi(os.Getenv(envExit))
	return code
}

func appendLog(line string) {
	path := os.Getenv(envLog)
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString(line + "\n")
	_ = file.Close()
}

// logLines are the log's lines.
func logLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// wrapper is one `ao lado heavy` stand-in started by a test.
type wrapper struct {
	cmd  *exec.Cmd
	done chan error
	out  *syncBuffer
}

type wrapOptions struct {
	dataDir, session, log, id string
	sleep                     time.Duration
	waitFile                  string
	dir                       string
}

func startWrapper(t *testing.T, o wrapOptions) *wrapper {
	t.Helper()
	cmd := exec.Command(os.Args[0]) //nolint:forbidigo // test helper process
	cmd.Dir = o.dir
	cmd.Env = append(os.Environ(),
		envMode+"=wrap", envData+"="+o.dataDir, envSession+"="+o.session, envLog+"="+o.log,
		envID+"="+o.id, envSleep+"="+o.sleep.String(), envWaitFile+"="+o.waitFile)
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := &wrapper{cmd: cmd, done: make(chan error, 1), out: out}
	go func() { w.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-w.done
	})
	return w
}

// waitFor polls cond until it holds or timeout passes.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// hasTicket reports whether pid holds a ticket in dataDir.
func hasTicket(dataDir string, pid int) bool {
	entries, err := os.ReadDir(filepath.Join(Dir(dataDir), ticketsDir))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if _, ok := ticketTime(entry.Name()); ok && strings.HasSuffix(entry.Name(), "-"+strconv.Itoa(pid)) {
			return true
		}
	}
	return false
}

func logHas(t *testing.T, path, prefix string) bool {
	t.Helper()
	for _, line := range logLines(t, path) {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func writePolicy(t *testing.T, dataDir string, maxRuns int) {
	t.Helper()
	if err := WritePolicy(dataDir, Policy{MaxRuns: maxRuns}); err != nil {
		t.Fatal(err)
	}
}

// syncBuffer is a bytes.Buffer safe for the writers Run and exec use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
