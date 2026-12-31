//go:build linux

package ladoreap

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// requirePidfd skips on kernels without pidfd (before 5.3).
func requirePidfd(t *testing.T) {
	t.Helper()
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		t.Skipf("no pidfd on this kernel: %v", err)
	}
	_ = unix.Close(fd)
}

// baseEnv is the test's environment without any owner mark of its own.
func baseEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, domain.LadoOwnerEnv+"=") {
			out = append(out, kv)
		}
	}
	return out
}

func markedEnv(id domain.SessionID, extra ...string) []string {
	env := append(baseEnv(), domain.LadoOwnerEnv+"="+mark(testKey, id))
	return append(env, extra...)
}

func randomSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "lado-reap-test-secret-" + hex.EncodeToString(b)
}

// realProc is a process a test started, named by pid and start time.
type realProc struct {
	pid   int
	start uint64
}

// alive reports whether the process still runs (a zombie counts as ended).
func (p realProc) alive() bool {
	st, err := readStat(p.pid)
	return err == nil && st.start == p.start && st.state != 'Z' && st.state != 'X'
}

func (p realProc) stat(t *testing.T) procStat {
	t.Helper()
	st, err := readStat(p.pid)
	if err != nil {
		t.Fatalf("stat %d: %v", p.pid, err)
	}
	return st
}

// waitForExec waits until pid runs comm and returns its identity.
func waitForExec(t *testing.T, pid int, comm string) realProc {
	t.Helper()
	waitFor(t, 5*time.Second, "pid "+strconv.Itoa(pid)+" to exec "+comm, func() bool {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
		return err == nil && strings.TrimSpace(string(data)) == comm
	})
	st, err := readStat(pid)
	if err != nil {
		t.Fatalf("stat %d: %v", pid, err)
	}
	return realProc{pid: pid, start: st.start}
}

// killOnCleanup ends p when the test ends, if it still runs.
func killOnCleanup(t *testing.T, p realProc) {
	t.Cleanup(func() {
		if p.alive() {
			_ = syscall.Kill(p.pid, syscall.SIGKILL)
		}
	})
}

// spawnSetsidServer starts, through a shell, a server that leaves the
// shell's session with setsid and is left to init, as a worker's dev
// server would be.
func spawnSetsidServer(t *testing.T, env []string) realProc {
	t.Helper()
	cmd := exec.Command("sh", "-c", "setsid sleep 1000 </dev/null >/dev/null 2>&1 & echo $!")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("start a setsid server: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("server pid %q: %v", out, err)
	}
	p := waitForExec(t, pid, "sleep")
	killOnCleanup(t, p)
	return p
}

// child is a process the test started as its own child in a new session.
type child struct {
	realProc
	done  chan struct{}
	state *os.ProcessState
}

func startChild(t *testing.T, env []string, script string) *child {
	t.Helper()
	return startArgv(t, env, "sh", "-c", script)
}

// startArgv starts argv without a shell, so env reaches it in its order.
func startArgv(t *testing.T, env []string, argv ...string) *child {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...) //nolint:gosec // test commands.
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %v: %v", argv, err)
	}
	return watchChild(t, cmd)
}

func watchChild(t *testing.T, cmd *exec.Cmd) *child {
	t.Helper()
	c := &child{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		_ = cmd.Wait()
		c.state = cmd.ProcessState
	}()
	t.Cleanup(func() {
		select {
		case <-c.done:
		default:
			_ = cmd.Process.Kill()
			<-c.done
		}
	})
	c.realProc = waitForExec(t, cmd.Process.Pid, "sleep")
	return c
}

func (c *child) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// signaledBy reports the signal that ended the child.
func (c *child) signaledBy(t *testing.T) syscall.Signal {
	t.Helper()
	<-c.done
	ws, ok := c.state.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		t.Fatalf("child ended without a signal: %v", c.state)
	}
	return ws.Signal()
}

// A server a marked worker left with setsid ends within the recheck and
// grace times after the notification, with no periodic pass; a server
// started at the same time without the mark keeps running. The log names
// the process and holds no environment value.
func TestSetsidServerOfAnEndedWorkerEnds(t *testing.T) {
	requirePidfd(t)
	secret := randomSecret(t)
	marked := spawnSetsidServer(t, markedEnv("w1", "LADO_REAP_TEST_SECRET="+secret))
	unmarked := spawnSetsidServer(t, append(baseEnv(), "LADO_REAP_TEST_SECRET="+secret))

	const recheck, grace = 100 * time.Millisecond, 2 * time.Second
	tr := newTestReaper(t, DefaultProcesses(), func(c *Config) { c.Recheck, c.Grace = recheck, grace })
	tr.selfPID = os.Getpid()
	tr.sessions.live("w1")
	tr.start(t)
	if !marked.alive() {
		t.Fatal("the server of a live worker was ended")
	}

	tr.sessions.ended("w1")
	began := time.Now()
	tr.Notify("w1")
	waitFor(t, recheck+grace, "the marked server to end", func() bool { return !marked.alive() })
	t.Logf("ended %v after the notification", time.Since(began))

	if !unmarked.alive() {
		t.Fatal("the unmarked server was ended")
	}
	if n := tr.passes.full(); n != 1 {
		t.Fatalf("full passes = %d, want only the first", n)
	}
	text := tr.logs.String()
	if strings.Contains(text, secret) || strings.Contains(text, mark(testKey, "w1")) {
		t.Fatal("the log holds an environment value")
	}
	if got := tr.logs.results(t, marked.pid); got[resultSigterm] != 1 {
		t.Fatalf("log results for the server = %v, want a sigterm line", got)
	}
	if got := tr.logs.results(t, unmarked.pid); len(got) != 0 {
		t.Fatalf("log results for the unmarked server = %v, want none", got)
	}
}

// A process that ignores SIGTERM ends by SIGKILL after the grace period.
func TestProcessIgnoringSigtermGetsSigkill(t *testing.T) {
	requirePidfd(t)
	c := startChild(t, markedEnv("w4"), `trap "" TERM; exec sleep 1000`)
	const grace = 300 * time.Millisecond
	tr := newTestReaper(t, DefaultProcesses(), func(cfg *Config) { cfg.Grace = grace })
	tr.selfPID = os.Getpid()
	tr.sessions.ended("w4")
	began := time.Now()
	tr.start(t)

	waitFor(t, 5*time.Second, "the process to end", c.ended)
	if took := time.Since(began); took < grace {
		t.Fatalf("ended after %v, before the grace period", took)
	}
	if sig := c.signaledBy(t); sig != syscall.SIGKILL {
		t.Fatalf("ended by %v, want SIGKILL", sig)
	}
	got := tr.logs.results(t, c.pid)
	if !reflect.DeepEqual(got, map[string]int{resultSigterm: 1, resultSigkill: 1}) {
		t.Fatalf("log results = %v", got)
	}
}

// A marked process holding an open pty as its controlling terminal is left
// alone; once the pty's master closes the kernel takes the terminal away,
// and the same process, ignoring SIGHUP, is ended.
func TestControllingTerminalProtectsUntilThePtyCloses(t *testing.T) {
	requirePidfd(t)
	cmd := exec.Command("sh", "-c", `trap "" HUP; exec sleep 1000`)
	cmd.Env = markedEnv("w6")
	ptmx, err := pty.Start(cmd)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = ptmx.Close()
		}
	})
	c := watchChild(t, cmd)
	if c.stat(t).tty == 0 {
		t.Fatal("the process has no controlling terminal")
	}

	tr := newTestReaper(t, DefaultProcesses(), func(cfg *Config) { cfg.Recheck = 50 * time.Millisecond })
	tr.selfPID = os.Getpid()
	tr.sessions.ended("w6")
	tr.start(t)
	if c.ended() {
		t.Fatal("a process with an open terminal was ended")
	}
	if got := tr.logs.results(t, c.pid); got[resultProtected] != 1 {
		t.Fatalf("log results = %v, want a protected line", got)
	}

	if err := ptmx.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	waitFor(t, 5*time.Second, "the terminal to be taken away", func() bool {
		st, err := readStat(c.pid)
		return err == nil && st.tty == 0
	})
	if c.ended() {
		t.Fatal("the process ended on the hangup it ignores")
	}
	tr.Notify("w6")
	waitFor(t, 5*time.Second, "the process to end", c.ended)
	if sig := c.signaledBy(t); sig != syscall.SIGTERM {
		t.Fatalf("ended by %v, want SIGTERM", sig)
	}
}

// Signal holds the process by pidfd and refuses a pid whose start time or
// mark is not the scanned one.
func TestSignalChecksTheProcessAgain(t *testing.T) {
	requirePidfd(t)
	c := startChild(t, markedEnv("w7"), "exec sleep 1000")
	procs := DefaultProcesses()
	own := mark(testKey, "w7")

	if err := procs.Signal(Target{PID: c.pid, Start: c.start + 1, Mark: own}, SigTerm); !errors.Is(err, ErrChanged) {
		t.Fatalf("Signal with another start time = %v, want ErrChanged", err)
	}
	if err := procs.Signal(Target{PID: c.pid, Start: c.start, Mark: mark(testKey, "other")}, SigTerm); !errors.Is(err, ErrChanged) {
		t.Fatalf("Signal with another mark = %v, want ErrChanged", err)
	}
	if c.ended() {
		t.Fatal("a refused signal ended the process")
	}
	if err := procs.Signal(Target{PID: c.pid, Start: c.start, Mark: own}, SigTerm); err != nil {
		t.Fatalf("Signal: %v", err)
	}
	if sig := c.signaledBy(t); sig != syscall.SIGTERM {
		t.Fatalf("ended by %v", sig)
	}
	if err := procs.Signal(Target{PID: c.pid, Start: c.start, Mark: own}, SigKill); !errors.Is(err, ErrGone) {
		t.Fatalf("Signal after the end = %v, want ErrGone", err)
	}
}

// A scan reads the mark of the daemon user's processes and says when an
// environment was too large to read up to a mark.
func TestScanReadsMarks(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	marked := startArgv(t, markedEnv("w8"), sleep, "1000")
	unmarked := startArgv(t, baseEnv(), sleep, "1000")
	big := strings.Repeat("x", 100<<10)
	hugeEnv := append(baseEnv(), "BIG1="+big, "BIG2="+big, "BIG3="+big, domain.LadoOwnerEnv+"="+mark(testKey, "w8"))
	huge := startArgv(t, hugeEnv, sleep, "1000")
	markFirst := startArgv(t, append([]string{domain.LadoOwnerEnv + "=" + mark(testKey, "w8")}, hugeEnv[:len(hugeEnv)-1]...), sleep, "1000")

	procs, err := DefaultProcesses().Scan(t.Context())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	byPID := map[int]Proc{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	check := func(name string, c *child, wantMark string, wantRead bool) {
		t.Helper()
		p, ok := byPID[c.pid]
		if !ok {
			t.Fatalf("%s: not scanned", name)
		}
		if !p.Owned || p.EnvRead != wantRead || p.Mark != wantMark || p.Start != c.start || p.PPID != os.Getpid() || p.TTY != 0 {
			t.Fatalf("%s: scanned owned=%v read=%v mark-match=%v start=%v ppid=%v tty=%v",
				name, p.Owned, p.EnvRead, p.Mark == wantMark, p.Start == c.start, p.PPID, p.TTY)
		}
	}
	check("marked", marked, mark(testKey, "w8"), true)
	check("unmarked", unmarked, "", true)
	check("mark past the limit", huge, "", false)
	check("mark before the limit", markFirst, mark(testKey, "w8"), true)
	if self, ok := byPID[os.Getpid()]; !ok || !self.Owned {
		t.Fatal("the scan misses the test process")
	}
}

func TestParseStatReadsPastTheCommand(t *testing.T) {
	line := "1234 (a) b (c)) S 1 1234 1234 34816 1234 4194304 1 0 0 0 0 0 0 0 20 0 1 0 987654 1000 100 18446744073709551615\n"
	st, err := parseStat(line)
	if err != nil {
		t.Fatal(err)
	}
	if st != (procStat{state: 'S', ppid: 1, tty: 34816, start: 987654}) {
		t.Fatalf("parseStat = %+v", st)
	}
	for _, bad := range []string{"", "1234 no parens", "1234 (x) S 1"} {
		if _, err := parseStat(bad); err == nil {
			t.Errorf("parseStat(%q) succeeded", bad)
		}
	}
}

func TestMarkInFindsWholeEntriesOnly(t *testing.T) {
	entry := func(kv string) string { return kv + "\x00" }
	cases := []struct {
		data string
		want string
		ok   bool
	}{
		{entry("A=1") + entry(domain.LadoOwnerEnv+"=k:s") + entry("B=2"), "k:s", true},
		{entry(domain.LadoOwnerEnv+"=first") + entry(domain.LadoOwnerEnv+"=second"), "first", true},
		{entry("X" + domain.LadoOwnerEnv + "=k:s"), "", false},
		{entry("A=1") + domain.LadoOwnerEnv + "=cut", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := markIn([]byte(tc.data))
		if got != tc.want || ok != tc.ok {
			t.Errorf("markIn(%q) = %q, %v; want %q, %v", tc.data, got, ok, tc.want, tc.ok)
		}
	}
}

// BenchmarkScan is one scan of this machine's /proc, what every pass pays
// (issue #249: the scan must not add visible daemon CPU). It reports the
// process count alongside.
func BenchmarkScan(b *testing.B) {
	procs := DefaultProcesses()
	n := 0
	for b.Loop() {
		got, err := procs.Scan(b.Context())
		if err != nil {
			b.Fatal(err)
		}
		n = len(got)
	}
	b.ReportMetric(float64(n), "procs")
}
