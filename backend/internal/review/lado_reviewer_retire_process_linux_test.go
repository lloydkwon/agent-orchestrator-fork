//go:build linux

package review

// LADO fork (#101): closing a LADO worker's reviewer ends its processes. The
// test binary plays AO's pty-host and Chat host, which re-execute it, and the
// fake agent processes under them, shaped as a reviewer runs:
//
//   - terminal: pty-host -> `ao agent-process supervise` -> claude, with an
//     MCP server in claude's process group and a Bash tool in a session of
//     its own;
//   - Chat: ao-chat-host -> acp-runtime node -> claude, with an MCP server in
//     their process group.
//
// The fake claude, its MCP server and its tool ignore hangup and SIGTERM.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/persistenthost"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/runtime/conpty"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/runtime/conpty/ptyregistry"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

const (
	fakeReviewerRoleEnv = "AO_LADO_FAKE_REVIEWER_ROLE"
	fakeReviewerPIDsEnv = "AO_LADO_FAKE_REVIEWER_PIDS"
	fakeReviewerToolEnv = "AO_LADO_FAKE_REVIEWER_TOOL"
	// ladoRetireProcessLimit is how long after the closing starts the
	// reviewer's processes may still exist.
	ladoRetireProcessLimit = 10 * time.Second
)

// TestMain lets the test binary run as AO's pty-host and Chat host, as the
// AO binary does.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "pty-host":
			os.Exit(conpty.RunHost(os.Args[2:], os.Stdout))
		case "chat-host":
			if err := persistenthost.RunCommand(context.Background(), os.Args[2:]); err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// TestLadoFakeReviewerProcess is the fake agent process the tests start; it
// does nothing in a normal test run.
func TestLadoFakeReviewerProcess(t *testing.T) {
	if role := os.Getenv(fakeReviewerRoleEnv); role != "" {
		runFakeReviewerRole(role)
	}
}

func runFakeReviewerRole(role string) {
	record := func() {
		file, err := os.OpenFile(os.Getenv(fakeReviewerPIDsEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(3)
		}
		_, _ = fmt.Fprintf(file, "%s %d %d\n", role, os.Getpid(), os.Getppid())
		_ = file.Close()
	}
	start := func(child string, attr *syscall.SysProcAttr, terminal bool) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLadoFakeReviewerProcess$")
		cmd.Env = append(os.Environ(), fakeReviewerRoleEnv+"="+child)
		cmd.SysProcAttr = attr
		if terminal {
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		}
		if err := cmd.Start(); err != nil {
			os.Exit(4)
		}
		if terminal {
			_ = cmd.Wait()
			os.Exit(0)
		}
	}
	switch role {
	case "supervisor":
		// `ao agent-process supervise` runs the agent on its terminal and
		// waits for it.
		record()
		start("agent", nil, true)
	case "node":
		// The ACP runtime starts the agent in its process group and exits
		// when its stdin closes.
		record()
		start("agent", nil, false)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "agent":
		signal.Ignore(syscall.SIGHUP, syscall.SIGTERM)
		record()
		start("mcp", nil, false)
		if os.Getenv(fakeReviewerToolEnv) == "1" {
			start("tool", &syscall.SysProcAttr{Setsid: true}, false)
		}
	case "mcp", "tool":
		signal.Ignore(syscall.SIGHUP, syscall.SIGTERM)
		record()
	default:
		os.Exit(5)
	}
	time.Sleep(10 * time.Minute)
	os.Exit(0)
}

type fakeReviewerProcess struct {
	role string
	pid  int
	ppid int
}

// waitForFakeReviewer reads the fake processes' records until every role in
// roles started.
func waitForFakeReviewer(t *testing.T, pidFile string, roles ...string) []fakeReviewerProcess {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		procs := readFakeReviewer(pidFile)
		started := map[string]bool{}
		for _, p := range procs {
			started[p.role] = true
		}
		all := true
		for _, role := range roles {
			all = all && started[role]
		}
		if all {
			return procs
		}
		if time.Now().After(deadline) {
			t.Fatalf("fake reviewer processes %v never all started: %+v", roles, procs)
		}
	}
}

func readFakeReviewer(pidFile string) []fakeReviewerProcess {
	file, err := os.Open(pidFile) //nolint:gosec // the test's own temp file
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	var procs []fakeReviewerProcess
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 {
			continue
		}
		pid, _ := strconv.Atoi(fields[1])
		ppid, _ := strconv.Atoi(fields[2])
		procs = append(procs, fakeReviewerProcess{role: fields[0], pid: pid, ppid: ppid})
	}
	return procs
}

// processLive reports whether pid runs; a zombie waiting for its parent to
// reap it has ended.
func processLive(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	end := strings.LastIndexByte(string(data), ')')
	return end < 0 || end+2 >= len(data) || data[end+2] != 'Z'
}

// killFakeReviewerOnCleanup kills whatever the test leaves behind.
func killFakeReviewerOnCleanup(t *testing.T, pidFile string, hostPID *int) {
	t.Cleanup(func() {
		for _, p := range readFakeReviewer(pidFile) {
			_ = syscall.Kill(p.pid, syscall.SIGKILL)
		}
		if *hostPID > 0 {
			_ = syscall.Kill(*hostPID, syscall.SIGKILL)
		}
	})
}

// requireProcessesEnd fails unless every process ends before deadline.
func requireProcessesEnd(t *testing.T, procs []fakeReviewerProcess, deadline time.Time) {
	t.Helper()
	for ; ; time.Sleep(50 * time.Millisecond) {
		var live []fakeReviewerProcess
		for _, p := range procs {
			if processLive(p.pid) {
				live = append(live, p)
			}
		}
		if len(live) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("reviewer processes still running %s after the closing started: %+v", ladoRetireProcessLimit, live)
		}
	}
}

// seedClosableReviewer records a LADO worker whose pass ended with a verdict
// and whose reviewer runs on handle.
func seedClosableReviewer(t *testing.T, worker domain.SessionRecord, review domain.Review) *sqlite.Store {
	t.Helper()
	ctx := context.Background()
	st := newSQLiteReviewStore(t)
	seedReviewWorker(t, st, worker)
	now := time.Now().UTC()
	review.SessionID, review.ProjectID, review.Harness = worker.ID, worker.ProjectID, domain.ReviewerClaudeCode
	review.AgentSessionID, review.CreatedAt, review.UpdatedAt = "agent-1", now, now
	if err := st.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	run := domain.ReviewRun{
		ID: "run-1", ReviewID: review.ID, SessionID: worker.ID, BatchID: "batch-1", Harness: domain.ReviewerClaudeCode,
		TriggerSource: domain.ReviewTriggerAgent, PRURL: ladoRetirePRURL, TargetSHA: "sha1",
		Status: domain.ReviewRunCompleted, Verdict: domain.VerdictApproved, CreatedAt: now, EndedAt: &now,
	}
	if err := st.InsertReviewRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestLadoRetireEndsATerminalReviewersProcesses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	pidFile := filepath.Join(dir, "pids")
	hostPID := 0
	killFakeReviewerOnCleanup(t, pidFile, &hostPID)
	worker := ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1))

	rt := conpty.New(conpty.Options{RunFilePath: filepath.Join(dir, "running.json")})
	t.Cleanup(func() { ptyregistry.SetRunFilePath("") })
	handle, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID: domain.SessionID(reviewerHandleID(worker.ID)), WorkspacePath: dir,
		Argv: []string{os.Args[0], "-test.run=^TestLadoFakeReviewerProcess$"},
		Env:  map[string]string{fakeReviewerRoleEnv: "supervisor", fakeReviewerPIDsEnv: pidFile, fakeReviewerToolEnv: "1"},
	})
	if err != nil {
		t.Fatalf("create reviewer pane: %v", err)
	}
	t.Cleanup(func() { _ = rt.Destroy(context.Background(), handle) })
	procs := waitForFakeReviewer(t, pidFile, "supervisor", "agent", "mcp", "tool")
	for _, p := range procs {
		if p.role == "supervisor" {
			hostPID = p.ppid
			procs = append(procs, fakeReviewerProcess{role: "pty-host", pid: p.ppid})
		}
	}

	st := seedClosableReviewer(t, worker, domain.Review{ID: "rev-1", ReviewerHandleID: handle.ID, InterfaceMode: domain.ReviewerInterfaceTUI})
	eng := New(Deps{Store: st, Sessions: st, Launcher: NewLauncher(nil, rt, dir)})

	started := time.Now()
	closed, err := eng.ladoRetireIdleReviewer(ctx, worker.ID)
	if err != nil || len(closed) != 1 || closed[0] != handle.ID {
		t.Fatalf("closed = %v err = %v, want the reviewer pane %s", closed, err, handle.ID)
	}
	requireProcessesEnd(t, procs, started.Add(ladoRetireProcessLimit))
	t.Logf("terminal reviewer's %d processes ended %s after the closing started", len(procs), time.Since(started).Round(time.Millisecond))
}

// hostChat is the end of AO's reviewer Chat stop: the ACP provider closes its
// stdin to the Chat host and shuts the host down (acp persistentTerminate).
// Like the Chat service it reports the reviewer gone once that stop returned
// (its controller ended); whether the processes ended the test checks itself.
type hostChat struct {
	dataDir   string
	session   string
	transport *persistenthost.Transport
	stopped   bool
}

func (c *hostChat) SupportsReviewChat(domain.AgentHarness) bool { return true }
func (c *hostChat) PreflightReviewChat(context.Context, domain.AgentHarness, string) error {
	return nil
}
func (c *hostChat) StartReviewChat(context.Context, ReviewerChatStart) (string, error) {
	return "", errors.New("not started by this test")
}
func (c *hostChat) RestoreReviewChat(context.Context, ReviewerChatStart) (string, error) {
	return "", errors.New("not restored by this test")
}
func (c *hostChat) SendReviewChat(context.Context, string, string, string) error { return nil }
func (c *hostChat) ReviewChatAlive(string) bool                                  { return !c.stopped }
func (c *hostChat) InterruptReviewChat(context.Context, string) error            { return nil }
func (c *hostChat) StopReviewChat(ctx context.Context, _ string) error {
	_ = c.transport.Stdin.Close()
	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := persistenthost.Shutdown(shutdownCtx, c.dataDir, c.session); err != nil {
		return err
	}
	c.stopped = true
	return nil
}

func TestLadoRetireEndsAChatReviewersProcesses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pids")
	hostPID := 0
	killFakeReviewerOnCleanup(t, pidFile, &hostPID)
	worker := ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1))
	review := domain.Review{ID: "rev-chat", InterfaceMode: domain.ReviewerInterfaceChat}
	review.ReviewerHandleID = reviewerChatHandlePrefix + review.ID
	session := "review-" + review.ID

	transport, err := persistenthost.ConnectOrStart(ctx, persistenthost.Config{
		SessionID: session, DataDir: dir, Workdir: dir,
		Env:  append(os.Environ(), fakeReviewerRoleEnv+"=node", fakeReviewerPIDsEnv+"="+pidFile),
		Argv: []string{os.Args[0], "-test.run=^TestLadoFakeReviewerProcess$"},
	})
	if err != nil {
		t.Fatalf("start Chat host: %v", err)
	}
	t.Cleanup(func() { _ = persistenthost.Shutdown(context.Background(), dir, session) })
	procs := waitForFakeReviewer(t, pidFile, "node", "agent", "mcp")
	for _, p := range procs {
		if p.role == "node" {
			hostPID = p.ppid
			procs = append(procs, fakeReviewerProcess{role: "chat-host", pid: p.ppid})
		}
	}

	st := seedClosableReviewer(t, worker, review)
	chat := &hostChat{dataDir: dir, session: session, transport: transport}
	eng := New(Deps{Store: st, Sessions: st, Launcher: NewLauncher(nil, nil, dir, WithReviewerChat(chat))})

	started := time.Now()
	closed, err := eng.ladoRetireIdleReviewer(ctx, worker.ID)
	if err != nil || len(closed) != 1 || closed[0] != review.ReviewerHandleID {
		t.Fatalf("closed = %v err = %v, want the reviewer Chat %s", closed, err, review.ReviewerHandleID)
	}
	requireProcessesEnd(t, procs, started.Add(ladoRetireProcessLimit))
	if row, _, _ := st.GetReviewBySessionAndHarness(ctx, worker.ID, domain.ReviewerClaudeCode); row.ReviewerHandleID != "" || row.AgentSessionID != "agent-1" {
		t.Fatalf("reviewer row = %+v, want the handle cleared and the agent session kept", row)
	}
	t.Logf("Chat reviewer's %d processes ended %s after the closing started", len(procs), time.Since(started).Round(time.Millisecond))
}
