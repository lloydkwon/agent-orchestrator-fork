package ladoheavy

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Request is one command to run in a turn.
type Request struct {
	// DataDir is the daemon's data dir; the turns live under Dir(DataDir).
	DataDir string
	// Session is the worker session that runs the command, for Board; ""
	// runs it without recording a wait.
	Session domain.SessionID
	// Argv is the command; Argv[0] is looked up on PATH.
	Argv []string
	// Stdin, Stdout and Stderr are the command's; nil is the null device.
	// The waiting lines go to Stderr.
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// Exit codes Run returns when the command did not run to its own end.
const (
	// ExitCannotRun is returned when the command was found but could not
	// start.
	ExitCannotRun = 126
	// ExitNotFound is returned when the command's program was not found.
	ExitNotFound = 127
	// exitSignalBase plus a signal number is the code of a command a signal
	// ended, as shells report it.
	exitSignalBase = 128
)

// Run waits for a turn when the policy asks for one, runs r.Argv with the
// request's standard streams, and returns its exit code. A signal Run gets is
// passed to the command; one that arrives while it waits ends the wait and Run
// returns 128 plus its number without running the command. A command a signal
// killed also returns 128 plus the signal's number.
//
// The turn never stops the command: when the turn's files or locks fail, Run
// logs it to errors.log (or r.Stderr when that fails too) and runs the command
// without a turn. A command started inside a turn, which has
// domain.LadoHeavyTurnEnv set, runs at once.
//
// err is non-nil only when the command could not start (exit code 126 or
// 127) or ctx ended first. Cancelling ctx kills the command; callers that
// want the command to see the signal leave ctx alone, since Run passes
// signals itself.
func Run(ctx context.Context, r Request) (int, error) {
	if len(r.Argv) == 0 || r.Argv[0] == "" {
		return ExitNotFound, errors.New("lado heavy: no command to run")
	}
	if r.Stderr == nil {
		r.Stderr = io.Discard
	}
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, passedSignals...)
	defer signal.Stop(signals)

	var held *slot
	if os.Getenv(domain.LadoHeavyTurnEnv) == "" {
		w := waiter{request: r, name: commandName(r.Argv), signals: signals}
		var stop os.Signal
		var err error
		held, stop, err = w.await(ctx)
		if err != nil {
			return exitSignalBase + 2, err
		}
		if stop != nil {
			return signalExitCode(stop), nil
		}
	}
	defer held.release()
	env := os.Environ()
	if held != nil {
		env = append(withoutEnv(env, domain.LadoHeavyTurnEnv), domain.LadoHeavyTurnEnv+"="+domain.LadoHeavyTurnOn)
	}
	return runChild(ctx, r, env, signals)
}

// waiter is one Run waiting in line.
type waiter struct {
	request Request
	name    string
	signals <-chan os.Signal

	printed   bool
	lastKey   string
	lastPrint time.Time
}

// await waits for a slot. It returns a nil slot when the command should run
// without one, the signal that ended the wait, or ctx's error.
func (w *waiter) await(ctx context.Context) (*slot, os.Signal, error) {
	dataDir := w.request.DataDir
	policy, ok := w.policy()
	if !ok {
		return nil, nil, nil
	}
	t, err := newTicket(ctx, dataDir, holder{Session: string(w.request.Session), Command: w.name, PID: os.Getpid()})
	if err != nil {
		w.fail(err)
		return nil, nil, nil
	}
	finish := func() {
		t.drop()
		if err := recordWait(dataDir, string(w.request.Session), t.at, time.Now()); err != nil {
			w.fail(err)
		}
	}
	for {
		ahead, err := liveTickets(ctx, t.dir, t.name, time.Now())
		if err != nil {
			w.fail(err)
			finish()
			return nil, nil, nil
		}
		if len(ahead) == 0 {
			held, err := takeSlot(ctx, dataDir, min(policy.MaxRuns, maxSlots))
			if err != nil {
				w.fail(err)
				finish()
				return nil, nil, nil
			}
			if held != nil {
				info := holder{Session: string(w.request.Session), Command: w.name, PID: os.Getpid(), Since: time.Now()}
				if err := writeHolder(held.infoPath(), info); err != nil {
					w.fail(err)
				}
				finish()
				if w.printed {
					_, _ = fmt.Fprintf(w.request.Stderr, "ao lado heavy: got a turn after %s; running %s\n",
						roundSeconds(time.Since(t.at)), w.name)
				}
				return held, nil, nil
			}
		}
		w.progress(len(ahead), policy.MaxRuns, time.Since(t.at))
		select {
		case <-ctx.Done():
			finish()
			return nil, nil, ctx.Err()
		case sig := <-w.signals:
			finish()
			return nil, sig, nil
		case <-time.After(pollInterval):
		}
		if policy, ok = w.policy(); !ok {
			finish()
			return nil, nil, nil
		}
	}
}

// policy reads the policy; ok is false when the command should run without a
// turn: the waiting is off, the file is missing, or it cannot be read.
func (w *waiter) policy() (Policy, bool) {
	policy, err := ReadPolicy(w.request.DataDir)
	if err != nil {
		if !isNotExist(err) {
			w.fail(err)
		}
		return Policy{}, false
	}
	return policy, policy.MaxRuns > 0
}

// fail records a failure of the turn itself; the command still runs.
func (w *waiter) fail(err error) {
	if logFailure(w.request.DataDir, string(w.request.Session), err) {
		return
	}
	_, _ = fmt.Fprintf(w.request.Stderr, "ao lado heavy: %s; running the command without a turn\n", oneLine(err.Error()))
}

// progress tells the command's stderr why it waits: its place in line and
// what holds the turns. It writes when the picture changes, and once a
// minute otherwise.
func (w *waiter) progress(ahead, maxRuns int, waited time.Duration) {
	running := runningHolders(w.request.DataDir)
	var key strings.Builder
	fmt.Fprintf(&key, "%d/%d", ahead, maxRuns)
	for _, h := range running {
		fmt.Fprintf(&key, "|%d", h.PID)
	}
	now := time.Now()
	if key.String() == w.lastKey && now.Sub(w.lastPrint) < progressEvery {
		return
	}
	w.lastKey, w.lastPrint, w.printed = key.String(), now, true
	var b strings.Builder
	fmt.Fprintf(&b, "ao lado heavy: waiting for a heavy-run turn for %s: number %d in line, %d of %d turns in use, waited %s\n",
		w.name, ahead+1, len(running), maxRuns, roundSeconds(waited))
	for _, h := range running {
		session := h.Session
		if session == "" {
			session = "(none)"
		}
		fmt.Fprintf(&b, "  running: %s (session %s, for %s)\n", h.Command, session, roundSeconds(now.Sub(h.Since)))
	}
	_, _ = io.WriteString(w.request.Stderr, b.String())
}

func roundSeconds(d time.Duration) time.Duration {
	return max(d.Round(time.Second), 0)
}

// runChild runs the command to its end, passing signals to it.
func runChild(ctx context.Context, r Request, env []string, signals <-chan os.Signal) (int, error) {
	cmd := exec.Command(r.Argv[0], r.Argv[1:]...) //nolint:forbidigo // a foreground command needs the caller's console and streams, and childProcess owns its lifetime per OS
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = r.Stdin, r.Stdout, r.Stderr

	started := make(chan *os.Process, 1)
	done := make(chan error, 1)
	go func() { done <- childProcess(cmd, started) }()

	var process *os.Process
	for {
		select {
		case process = <-started:
		case err := <-done:
			return exitCode(err)
		case sig := <-signals:
			if process != nil {
				passSignal(process, sig)
			}
		case <-ctx.Done():
			if process != nil {
				_ = process.Kill()
			}
			err := <-done
			code, _ := exitCode(err)
			return code, ctx.Err()
		}
	}
}

// exitCode turns the result of running the command into its exit code.
func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return exitSignalBase + int(status.Signal()), nil
		}
		return exitErr.ExitCode(), nil
	}
	if errors.Is(err, exec.ErrNotFound) || isNotExist(err) {
		return ExitNotFound, errors.Errorf("lado heavy: %w", err)
	}
	return ExitCannotRun, errors.Errorf("lado heavy: %w", err)
}

func signalExitCode(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return exitSignalBase + int(s)
	}
	return exitSignalBase + 2
}

func withoutEnv(env []string, name string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
