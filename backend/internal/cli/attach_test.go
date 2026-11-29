//go:build !windows

package cli

// LADO fork: ao attach 시험. 실제 데몬 터미널 관리자(terminal.Manager)를 httptest
// 웹소켓 뒤에 두고, 가짜 런타임과 실제 의사 터미널(pty)로 명령을 돌린다.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/creack/pty"

	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/terminal"
)

const attachTestHandle = "handle-1"

// attachRuntime is a fake runtime behind the terminal manager: every attach
// gets the current screen, keystrokes from any attach land in one input
// buffer, and ending it closes every attach and reports the runtime dead.
type attachRuntime struct {
	mu      sync.Mutex
	alive   bool
	screen  string
	input   bytes.Buffer
	streams []*attachRuntimeStream
}

func (r *attachRuntime) Attach(ctx context.Context, _ ports.RuntimeHandle, rows, cols uint16) (ports.Stream, error) {
	s := &attachRuntimeStream{rt: r, out: make(chan []byte, 64), closed: make(chan struct{})}
	s.resizes = append(s.resizes, [2]uint16{rows, cols})
	r.mu.Lock()
	if !r.alive {
		r.mu.Unlock()
		return nil, io.EOF
	}
	s.out <- []byte(r.screen)
	r.streams = append(r.streams, s)
	r.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-s.closed:
		}
	}()
	return s, nil
}

func (r *attachRuntime) IsAlive(context.Context, ports.RuntimeHandle) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.alive, nil
}

func (r *attachRuntime) inputString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.input.String()
}

// openStreams is every attach Stream that has not been closed.
func (r *attachRuntime) openStreams() []*attachRuntimeStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	var open []*attachRuntimeStream
	for _, s := range r.streams {
		select {
		case <-s.closed:
		default:
			open = append(open, s)
		}
	}
	return open
}

func (r *attachRuntime) end() {
	r.mu.Lock()
	r.alive = false
	streams := append([]*attachRuntimeStream(nil), r.streams...)
	r.mu.Unlock()
	for _, s := range streams {
		_ = s.Close()
	}
}

type attachRuntimeStream struct {
	rt      *attachRuntime
	out     chan []byte
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	resizes [][2]uint16
}

func (s *attachRuntimeStream) Read(b []byte) (int, error) {
	select {
	case chunk := <-s.out:
		return copy(b, chunk), nil
	case <-s.closed:
		return 0, io.EOF
	}
}

func (s *attachRuntimeStream) Write(b []byte) (int, error) {
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	s.rt.input.Write(b)
	return len(b), nil
}

func (s *attachRuntimeStream) Resize(rows, cols uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resizes = append(s.resizes, [2]uint16{rows, cols})
	return nil
}

func (s *attachRuntimeStream) lastSize() [2]uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resizes[len(s.resizes)-1]
}

func (s *attachRuntimeStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

// attachRecordingConn adapts a server-side websocket to the terminal manager
// and records every client frame, so a test can prove a frame was never sent.
type attachRecordingConn struct {
	c      *websocket.Conn
	mu     sync.Mutex
	frames []attachClientFrame
}

func (a *attachRecordingConn) ReadJSON(ctx context.Context, v any) error {
	_, data, err := a.c.Read(ctx)
	if err != nil {
		return err
	}
	var frame attachClientFrame
	if json.Unmarshal(data, &frame) == nil {
		a.mu.Lock()
		a.frames = append(a.frames, frame)
		a.mu.Unlock()
	}
	return json.Unmarshal(data, v)
}

func (a *attachRecordingConn) WriteJSON(ctx context.Context, v any) error {
	return wsjson.Write(ctx, a.c, v)
}

func (a *attachRecordingConn) Ping(ctx context.Context) error { return a.c.Ping(ctx) }

func (a *attachRecordingConn) Close(reason string) error {
	return a.c.Close(websocket.StatusNormalClosure, reason)
}

func (a *attachRecordingConn) typesSent() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var types []string
	for _, f := range a.frames {
		types = append(types, f.Type)
	}
	return types
}

// attachDaemon is the fake daemon: session and LADO settings reads, and the
// real terminal manager behind /mux.
type attachDaemon struct {
	t        *testing.T
	runtime  *attachRuntime
	mgr      *terminal.Manager
	sessions map[string]attachSessionDTO
	lado     map[string]bool

	mu    sync.Mutex
	paths []string
	conns []*attachRecordingConn
	done  []chan struct{}
}

func newAttachDaemon(t *testing.T, sessions ...attachSessionDTO) *attachDaemon {
	t.Helper()
	d := &attachDaemon{
		t:        t,
		runtime:  &attachRuntime{alive: true, screen: "CURRENT-SCREEN"},
		sessions: map[string]attachSessionDTO{},
		lado:     map[string]bool{},
	}
	for _, s := range sessions {
		d.sessions[s.ID] = s
	}
	d.mgr = terminal.NewManager(d.runtime, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), terminal.WithHeartbeat(0))
	srv := httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(func() {
		srv.Close()
		d.mgr.Close()
	})
	writeRunFileFor(t, setConfigEnv(t), srv)
	return d
}

func (d *attachDaemon) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.paths = append(d.paths, r.Method+" "+r.URL.Path)
	d.mu.Unlock()
	switch {
	case r.URL.Path == "/mux":
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(1 << 20)
		conn := &attachRecordingConn{c: c}
		done := make(chan struct{})
		d.mu.Lock()
		d.conns = append(d.conns, conn)
		d.done = append(d.done, done)
		d.mu.Unlock()
		defer close(done)
		d.mgr.Serve(r.Context(), conn)
	case strings.HasPrefix(r.URL.Path, "/api/v1/sessions/") && r.Method == http.MethodGet:
		s, ok := d.sessions[strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Unknown session","code":"SESSION_NOT_FOUND","requestId":"req-1"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(attachSessionResponse{Session: s})
	case strings.HasPrefix(r.URL.Path, "/api/v1/lado/projects/") && strings.HasSuffix(r.URL.Path, "/settings"):
		project := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/lado/projects/"), "/settings")
		d.mu.Lock()
		on := d.lado[project]
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(attachLadoSettingsResponse{LadoMode: on})
	default:
		http.NotFound(w, r)
	}
}

func (d *attachDaemon) setLadoMode(project string, on bool) {
	d.mu.Lock()
	d.lado[project] = on
	d.mu.Unlock()
}

func (d *attachDaemon) requested() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.paths...)
}

// cliConn is the first /mux connection, the CLI's in a test without a desktop,
// and a channel
// closed once the manager has served it to the end, so every frame it sent has
// been read.
func (d *attachDaemon) cliConn() (*attachRecordingConn, chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.conns) == 0 {
		d.t.Fatal("the CLI never opened /mux")
	}
	return d.conns[0], d.done[0]
}

// attachDesktop is a desktop-app-like primary viewer of the same terminal.
type attachDesktop struct {
	c      *websocket.Conn
	frames chan attachDesktopFrame
}

type attachDesktopFrame struct {
	Ch     string `json:"ch"`
	Type   string `json:"type"`
	Cols   uint16 `json:"cols"`
	Rows   uint16 `json:"rows"`
	Driven bool   `json:"driven"`
	Data   string `json:"data"`
}

func dialAttachDesktop(t *testing.T, cols, rows uint16) *attachDesktop {
	t.Helper()
	c := &commandContext{deps: Deps{HTTPClient: &http.Client{}, ProcessAlive: func(int) bool { return true }}}
	conn, err := c.dialTerminalMux(context.Background())
	if err != nil {
		t.Fatalf("desktop dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	d := &attachDesktop{c: conn, frames: make(chan attachDesktopFrame, 256)}
	go func() {
		for {
			var f attachDesktopFrame
			if err := wsjson.Read(context.Background(), conn, &f); err != nil {
				return
			}
			d.frames <- f
		}
	}()
	open := attachClientFrame{Ch: "terminal", ID: attachTestHandle, Type: "open", Cols: cols, Rows: rows}
	if err := wsjson.Write(context.Background(), conn, open); err != nil {
		t.Fatalf("desktop open: %v", err)
	}
	return d
}

// waitResize waits for the desktop to be told the given grid.
func (d *attachDesktop) waitResize(t *testing.T, cols, rows uint16, driven bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f := <-d.frames:
			if f.Type == "resize" && f.Cols == cols && f.Rows == rows && f.Driven == driven {
				return
			}
		case <-deadline:
			t.Fatalf("desktop was not told %dx%d driven=%v", cols, rows, driven)
		}
	}
}

// waitData waits for the desktop to receive output containing want.
func (d *attachDesktop) waitData(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var got strings.Builder
	for {
		select {
		case f := <-d.frames:
			if f.Type == "data" {
				b, _ := base64.StdEncoding.DecodeString(f.Data)
				got.Write(b)
				if strings.Contains(got.String(), want) {
					return
				}
			}
		case <-deadline:
			t.Fatalf("desktop output %q never contained %q", got.String(), want)
		}
	}
}

type attachSyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *attachSyncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *attachSyncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// attachRun is one ao attach running on a pty.
type attachRun struct {
	ptmx, tty *os.File
	before    *term.State
	out, err  *attachSyncBuffer
	result    chan error
	writes    chan struct{} // attachOutSlow: a value as each write starts
}

func startAttach(t *testing.T, cols, rows uint16, args ...string) *attachRun {
	t.Helper()
	return startAttachRun(t, cols, rows, attachOutBuffer, args...)
}

// attachOut is where a test's ao attach writes the session screen.
type attachOut int

const (
	attachOutBuffer   attachOut = iota // run.out
	attachOutTerminal                  // the pty, played by playTerminal
	attachOutSlow                      // run.out, through attachSlowTerminal
)

// attachSlowTerminal is a local terminal that takes longer than the replay's
// quiet window to write each chunk, like one behind a slow ssh link. writes
// gets a value as each write starts.
type attachSlowTerminal struct {
	screen *attachSyncBuffer
	writes chan struct{}
}

func (w attachSlowTerminal) Write(p []byte) (int, error) {
	select {
	case w.writes <- struct{}{}:
	default:
	}
	time.Sleep(3 * attachReplayQuiet)
	return w.screen.Write(p)
}

// attachTerminalAnswers are the replies startAttachOnTerminal's terminal gives,
// like a real one does, to the queries it reads.
var attachTerminalAnswers = []struct{ query, answer string }{
	{"\x1b[6n", "\x1b[12;1R"},
	{"\x1b]11;?\x07", "\x1b]11;rgb:1e1e/1e1e/1e1e\x07"},
	{"\x1b[c", "\x1b[?62;22c"},
}

// startAttachOnTerminal runs ao attach with the session screen on the pty, the
// way a real terminal shows it. The pty's other side plays the terminal
// emulator: it answers the queries it reads (attachTerminalAnswers), and the
// answer arrives on ao attach's standard input as if typed.
func startAttachOnTerminal(t *testing.T, cols, rows uint16, args ...string) *attachRun {
	t.Helper()
	return startAttachRun(t, cols, rows, attachOutTerminal, args...)
}

func startAttachRun(t *testing.T, cols, rows uint16, where attachOut, args ...string) *attachRun {
	t.Helper()
	t.Setenv("LC_ALL", "C")
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() {
		_ = ptmx.Close()
		_ = tty.Close()
	})
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: cols, Rows: rows}); err != nil {
		t.Fatalf("set pty size: %v", err)
	}
	before, err := term.GetState(tty.Fd())
	if err != nil {
		t.Fatalf("read terminal state: %v", err)
	}
	run := &attachRun{ptmx: ptmx, tty: tty, before: before, out: &attachSyncBuffer{}, err: &attachSyncBuffer{}, result: make(chan error, 1), writes: make(chan struct{}, 16)}
	var out io.Writer = run.out
	switch where {
	case attachOutTerminal:
		out = tty
		go run.playTerminal()
	case attachOutSlow:
		out = attachSlowTerminal{screen: run.out, writes: run.writes}
	}
	if where != attachOutTerminal {
		// Keep the pty's output buffer drained: a full one would block writes.
		go func() { _, _ = io.Copy(io.Discard, ptmx) }()
	}
	cmd := NewRootCommand(Deps{In: tty, Out: out, Err: run.err, ProcessAlive: func(int) bool { return true }})
	cmd.SetArgs(append([]string{"attach"}, args...))
	go func() { run.result <- cmd.Execute() }()
	return run
}

// playTerminal records what reaches the pty's screen in r.out and answers each
// query in it once.
func (r *attachRun) playTerminal() {
	buf := make([]byte, 4096)
	answered := make([]int, len(attachTerminalAnswers))
	for {
		n, err := r.ptmx.Read(buf)
		if n > 0 {
			_, _ = r.out.Write(buf[:n])
			screen := r.out.String()
			for i, qa := range attachTerminalAnswers {
				for ; answered[i] < strings.Count(screen, qa.query); answered[i]++ {
					_, _ = r.ptmx.Write([]byte(qa.answer))
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// waitScreen waits until the session screen reached the local terminal, and
// checks that the terminal is raw meanwhile.
func (r *attachRun) waitScreen(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(r.out.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("screen %q never showed %q (stderr %q)", r.out.String(), want, r.err.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	now, err := term.GetState(r.tty.Fd())
	if err != nil {
		t.Fatalf("read terminal state: %v", err)
	}
	if reflect.DeepEqual(now, r.before) {
		t.Fatal("the terminal is not in raw mode while attached")
	}
}

func (r *attachRun) typeKeys(t *testing.T, keys string) {
	t.Helper()
	if _, err := r.ptmx.Write([]byte(keys)); err != nil {
		t.Fatalf("type: %v", err)
	}
}

// wait waits for the command to end and checks the terminal is back as it was.
func (r *attachRun) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.result:
		after, stateErr := term.GetState(r.tty.Fd())
		if stateErr != nil {
			t.Fatalf("read terminal state: %v", stateErr)
		}
		if !reflect.DeepEqual(after, r.before) {
			t.Fatal("the terminal was left in raw mode")
		}
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("ao attach did not end (stdout %q, stderr %q)", r.out.String(), r.err.String())
		return nil
	}
}

func eventuallyAttach(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func tuiSession(id, kind, project string) attachSessionDTO {
	return attachSessionDTO{ID: id, ProjectID: project, Kind: kind, Mode: "tui", TerminalHandleID: attachTestHandle}
}

// 붙으면 지금 화면이 보이고 키 입력이 PTY 에 들어간다. Ctrl-] 로 떨어지면 0 으로 끝나고,
// 세션의 런타임은 그대로 돌아 다른 화면이 계속 출력을 받는다.
func TestAttachShowsTheScreenSendsKeysAndDetachesWithCtrlBracket(t *testing.T) {
	d := newAttachDaemon(t, tuiSession("orch-1", "orchestrator", "proj"))
	d.setLadoMode("proj", true)
	desktop := dialAttachDesktop(t, 200, 50)
	desktop.waitData(t, "CURRENT-SCREEN")

	run := startAttach(t, 100, 30, "orch-1")
	run.waitScreen(t, "CURRENT-SCREEN")
	run.typeKeys(t, "hello")
	eventuallyAttach(t, "keystrokes reaching the PTY", func() bool { return d.runtime.inputString() == "hello" })

	run.typeKeys(t, "\x1d")
	if err := run.wait(t); err != nil {
		t.Fatalf("detach error = %v, want nil (exit 0)", err)
	}
	if !strings.Contains(run.err.String(), "Press Ctrl-] to detach") || !strings.Contains(run.err.String(), "Detached from session orch-1") {
		t.Fatalf("stderr = %q, want the detach key and the detach notices", run.err.String())
	}
	if strings.Contains(run.err.String(), "Read-only") {
		t.Fatalf("stderr = %q: an orchestrator is not read-only", run.err.String())
	}

	// 세션의 런타임은 그대로 돈다: 데스크톱의 attach 는 열려 있고 출력도 받는다.
	if !d.runtime.IsAliveNow() {
		t.Fatal("the runtime stopped after a detach")
	}
	eventuallyAttach(t, "the CLI's own attach stream closing", func() bool { return len(d.runtime.openStreams()) == 1 })
	d.runtime.openStreams()[0].out <- []byte("AFTER-DETACH")
	desktop.waitData(t, "AFTER-DETACH")
	// 세션을 바꾸는 API 를 부르지 않는다(명령마다 가는 텔레메트리 기록은 /internal 이다).
	for _, p := range d.requested() {
		if strings.Contains(p, " /api/") && !strings.HasPrefix(p, "GET ") {
			t.Fatalf("ao attach changed something on the daemon: %s", p)
		}
	}
}

// pty-host 는 붙는 화면에 지난 출력(replay)을 그대로 보내, TUI 가 예전에 보낸 터미널 질의가
// 섞여 있다. 로컬 터미널이 그 질의에 답하면 답이 키 입력으로 에이전트에 들어가므로, replay 의
// 질의는 로컬 터미널에 쓰지 않는다. 붙은 뒤에 세션이 보낸 질의는 그대로 보내 답이 세션에 간다.
func TestAttachKeepsTheReplayedTerminalQueriesFromTheSession(t *testing.T) {
	d := newAttachDaemon(t, tuiSession("orch-1", "orchestrator", "proj"))
	d.runtime.mu.Lock()
	d.runtime.screen = "CURRENT-SCREEN\x1b[6n\x1b]11;?\x07\x1b[c\x1b[1mBOLD"
	d.runtime.mu.Unlock()

	run := startAttachOnTerminal(t, 100, 30, "orch-1")
	run.waitScreen(t, "BOLD")
	// 질의가 터미널에 갔다면 그 답이 키 입력으로 세션에 닿을 시간을 준다. 이 쉼이 replay 를 끝낸다.
	time.Sleep(3 * attachReplayQuiet)
	if got := d.runtime.inputString(); got != "" {
		t.Fatalf("the session got %q as input: the terminal answered a replayed query", got)
	}
	screen := run.out.String()
	for _, qa := range attachTerminalAnswers {
		if strings.Contains(screen, qa.query) {
			t.Fatalf("the replayed query %q reached the terminal (screen %q)", qa.query, screen)
		}
	}
	if !strings.Contains(screen, "CURRENT-SCREEN\x1b[1mBOLD") {
		t.Fatalf("screen %q lost the replay around the queries", screen)
	}

	streams := d.runtime.openStreams()
	if len(streams) != 1 {
		t.Fatalf("%d attach streams, want the CLI's one", len(streams))
	}
	streams[0].out <- []byte("LIVE\x1b[6n")
	eventuallyAttach(t, "the live query's answer reaching the session", func() bool {
		return d.runtime.inputString() == "\x1b[12;1R"
	})

	run.typeKeys(t, "\x1d")
	if err := run.wait(t); err != nil {
		t.Fatalf("detach error = %v, want nil (exit 0)", err)
	}
	if got := d.runtime.inputString(); got != "\x1b[12;1R" {
		t.Fatalf("the session got %q as input, want only the live query's answer", got)
	}
}

// ssh 너머처럼 느린 터미널에서는 replay 의 첫 프레임을 쓰는 동안 다음 프레임이 소켓에서
// 기다린다. 그 시간은 replay 의 쉼이 아니므로, 둘째 프레임에 든 옛 질의도 빠진다.
func TestAttachLeavesQueriesOutOfAReplayWrittenToASlowTerminal(t *testing.T) {
	d := newAttachDaemon(t, tuiSession("orch-1", "orchestrator", "proj"))
	d.runtime.mu.Lock()
	d.runtime.screen = "REPLAY-ONE"
	d.runtime.mu.Unlock()

	run := startAttachRun(t, 100, 30, attachOutSlow, "orch-1")
	select {
	case <-run.writes:
	case <-time.After(3 * time.Second):
		t.Fatalf("the replay's first frame was never written (stderr %q)", run.err.String())
	}
	// 첫 프레임을 쓰는 동안 replay 의 나머지가 둘째 프레임으로 온다.
	streams := d.runtime.openStreams()
	if len(streams) != 1 {
		t.Fatalf("%d attach streams, want the CLI's one", len(streams))
	}
	streams[0].out <- []byte("REPLAY-TWO\x1b[6n")
	run.waitScreen(t, "REPLAY-TWO")
	if screen := run.out.String(); strings.Contains(screen, "\x1b[6n") {
		t.Fatalf("the query in the replay's second frame reached the terminal (screen %q)", screen)
	}
	run.typeKeys(t, "\x1d")
	if err := run.wait(t); err != nil {
		t.Fatalf("detach error = %v, want nil (exit 0)", err)
	}
}

// IsAliveNow is the runtime's liveness without a context.
func (r *attachRuntime) IsAliveNow() bool {
	alive, _ := r.IsAlive(context.Background(), ports.RuntimeHandle{})
	return alive
}

// 누가 입력할 수 있나: 오케스트레이터와 LADO 모드가 아닌 프로젝트의 워커는 입력이 가고,
// LADO 모드 프로젝트의 워커와 --read-only 는 키 입력이 PTY 에도 데몬에도 가지 않는다.
func TestAttachInputPolicy(t *testing.T) {
	cases := []struct {
		name      string
		session   attachSessionDTO
		ladoMode  bool
		args      []string
		wantInput bool
		wantLine  string
	}{
		{name: "LADO 모드 프로젝트의 오케스트레이터", session: tuiSession("orch-1", "orchestrator", "proj"), ladoMode: true, wantInput: true},
		{name: "LADO 모드 프로젝트의 워커", session: tuiSession("worker-1", "worker", "proj"), ladoMode: true, wantLine: "Read-only: this is a worker of a LADO-mode project"},
		{name: "LADO 모드가 아닌 프로젝트의 워커", session: tuiSession("worker-1", "worker", "proj"), wantInput: true},
		{name: "--read-only 의 오케스트레이터", session: tuiSession("orch-1", "orchestrator", "proj"), args: []string{"--read-only"}, wantLine: "Read-only: attached with --read-only"},
		{name: "--read-only 의 LADO 모드가 아닌 워커", session: tuiSession("worker-1", "worker", "proj"), args: []string{"--read-only"}, wantLine: "Read-only: attached with --read-only"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newAttachDaemon(t, tc.session)
			d.setLadoMode("proj", tc.ladoMode)
			run := startAttach(t, 100, 30, append(append([]string(nil), tc.args...), tc.session.ID)...)
			run.waitScreen(t, "CURRENT-SCREEN")
			run.typeKeys(t, "typed")
			if tc.wantInput {
				eventuallyAttach(t, "keystrokes reaching the PTY", func() bool { return d.runtime.inputString() == "typed" })
			}
			run.typeKeys(t, "\x1d")
			if err := run.wait(t); err != nil {
				t.Fatalf("detach error = %v, want nil", err)
			}
			conn, done := d.cliConn()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("the daemon never finished serving the CLI connection")
			}
			sentData := false
			for _, typ := range conn.typesSent() {
				sentData = sentData || typ == "data"
			}
			if sentData != tc.wantInput {
				t.Fatalf("CLI sent data frames = %v, want %v (frames %v)", sentData, tc.wantInput, conn.typesSent())
			}
			if !tc.wantInput && d.runtime.inputString() != "" {
				t.Fatalf("PTY input = %q, want none", d.runtime.inputString())
			}
			if tc.wantLine != "" && !strings.Contains(run.err.String(), tc.wantLine) {
				t.Fatalf("stderr = %q, want %q", run.err.String(), tc.wantLine)
			}
			if tc.wantLine == "" && strings.Contains(run.err.String(), "Read-only") {
				t.Fatalf("stderr = %q, want no read-only notice", run.err.String())
			}
		})
	}
}

// 데스크톱과 같이 붙어 있으면 PTY 크기는 ao attach 의 터미널 크기를 따르고(창이 바뀌면
// 같이 바뀌고), ao attach 가 떨어지면 데스크톱 크기로 돌아온다.
func TestAttachTerminalSizeHoldsThePTYUntilDetach(t *testing.T) {
	d := newAttachDaemon(t, tuiSession("orch-1", "orchestrator", ""))
	desktop := dialAttachDesktop(t, 200, 50)
	desktop.waitResize(t, 200, 50, false)
	desktop.waitData(t, "CURRENT-SCREEN")

	run := startAttach(t, 100, 30, "orch-1")
	run.waitScreen(t, "CURRENT-SCREEN")
	desktop.waitResize(t, 100, 30, true)
	eventuallyAttach(t, "every attach stream at the ao attach grid", func() bool {
		streams := d.runtime.openStreams()
		if len(streams) != 2 {
			return false
		}
		for _, s := range streams {
			if s.lastSize() != [2]uint16{30, 100} {
				return false
			}
		}
		return true
	})

	if err := pty.Setsize(run.ptmx, &pty.Winsize{Cols: 120, Rows: 40}); err != nil {
		t.Fatalf("resize pty: %v", err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatalf("signal SIGWINCH: %v", err)
	}
	desktop.waitResize(t, 120, 40, true)

	run.typeKeys(t, "\x1d")
	if err := run.wait(t); err != nil {
		t.Fatalf("detach error = %v, want nil", err)
	}
	desktop.waitResize(t, 200, 50, false)
	eventuallyAttach(t, "the desktop's attach back at its own grid", func() bool {
		streams := d.runtime.openStreams()
		return len(streams) == 1 && streams[0].lastSize() == [2]uint16{50, 200}
	})
}

// 세션 터미널이 끝나면 그 사실을 알리고 0 으로 끝나며, 터미널은 원래대로 돌아온다.
func TestAttachEndsWhenTheSessionTerminalEnds(t *testing.T) {
	d := newAttachDaemon(t, tuiSession("orch-1", "orchestrator", ""))
	run := startAttach(t, 100, 30, "orch-1")
	run.waitScreen(t, "CURRENT-SCREEN")
	d.runtime.end()
	if err := run.wait(t); err != nil {
		t.Fatalf("error = %v, want nil (exit 0)", err)
	}
	if !strings.Contains(run.err.String(), "The terminal of session orch-1 has ended.") {
		t.Fatalf("stderr = %q, want the ended notice", run.err.String())
	}
}

// 데몬 연결이 끊기거나 종료 신호를 받아도 로컬 터미널은 원래대로 돌아온다.
func TestAttachRestoresTheTerminalOnLostConnectionAndSignal(t *testing.T) {
	t.Run("데몬 연결이 끊김", func(t *testing.T) {
		d := newAttachDaemon(t, tuiSession("orch-1", "orchestrator", ""))
		run := startAttach(t, 100, 30, "orch-1")
		run.waitScreen(t, "CURRENT-SCREEN")
		conn, _ := d.cliConn()
		_ = conn.c.CloseNow()
		err := run.wait(t)
		if err == nil || ExitCode(err) != 1 || !strings.Contains(err.Error(), "lost the connection to the AO daemon") {
			t.Fatalf("error = %v (exit %d), want a lost-connection error with exit 1", err, ExitCode(err))
		}
	})
	t.Run("SIGTERM", func(t *testing.T) {
		newAttachDaemon(t, tuiSession("orch-1", "orchestrator", ""))
		run := startAttach(t, 100, 30, "orch-1")
		run.waitScreen(t, "CURRENT-SCREEN")
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("signal SIGTERM: %v", err)
		}
		if err := run.wait(t); err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
	})
}

// 붙지 않는 경우: 채팅 모드·끝난 세션·없는 세션·아직 터미널이 없는 세션·표준 입력이 터미널이
// 아님. 이유를 말하고 0 이 아닌 코드로 끝나며, /mux 에 붙지 않는다.
func TestAttachRefusesSessionsItCannotShow(t *testing.T) {
	chat := tuiSession("chat-1", "worker", "")
	chat.Mode = "chat"
	ended := tuiSession("ended-1", "worker", "")
	ended.IsTerminated = true
	starting := tuiSession("starting-1", "worker", "")
	starting.TerminalHandleID = ""
	cases := []struct {
		name, id, want string
		stdinIsFile    bool
	}{
		{name: "채팅 모드", id: "chat-1", want: "session chat-1 is a chat-mode session"},
		{name: "끝난 세션", id: "ended-1", want: "session ended-1 has ended"},
		{name: "없는 세션", id: "missing-1", want: "Unknown session (SESSION_NOT_FOUND) [request req-1]"},
		{name: "터미널이 아직 없음", id: "starting-1", want: "session starting-1 has no terminal"},
		{name: "표준 입력이 터미널이 아님", id: "live-1", want: "standard input is not a terminal", stdinIsFile: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newAttachDaemon(t, chat, ended, starting, tuiSession("live-1", "orchestrator", ""))
			var in io.Reader
			if !tc.stdinIsFile {
				_, tty, err := pty.Open()
				if err != nil {
					t.Skipf("no pty: %v", err)
				}
				t.Cleanup(func() { _ = tty.Close() })
				in = tty
			} else {
				f, err := os.CreateTemp(t.TempDir(), "stdin")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = f.Close() })
				in = f
			}
			var out, errOut bytes.Buffer
			cmd := NewRootCommand(Deps{In: in, Out: &out, Err: &errOut, ProcessAlive: func(int) bool { return true }})
			cmd.SetArgs([]string{"attach", tc.id})
			err := cmd.Execute()
			if err == nil || ExitCode(err) != 1 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v (exit %d), want %q with exit 1", err, ExitCode(err), tc.want)
			}
			for _, p := range d.requested() {
				if p == "GET /mux" {
					t.Fatal("a refused attach opened the terminal socket")
				}
			}
		})
	}
}

func TestAttachRequiresOneSessionID(t *testing.T) {
	_, _, err := executeCLI(t, Deps{}, "attach")
	if ExitCode(err) != 2 {
		t.Fatalf("exit = %d (%v), want the usage exit 2", ExitCode(err), err)
	}
}

func TestAttachDetachIndexFindsEveryCtrlBracketEncoding(t *testing.T) {
	cases := []struct {
		chunk string
		want  int
	}{
		{"abc", -1},
		{"ab\x1dcd", 2},
		{"x\x1b[93;5u", 1},
		{"\x1b[93;5:1u", 0},
		{"yy\x1b[27;5;93~", 2},
		{"\x1b[93;3u", -1}, // Alt-], not Ctrl-]
	}
	for _, tc := range cases {
		if got := attachDetachIndex([]byte(tc.chunk)); got != tc.want {
			t.Errorf("attachDetachIndex(%q) = %d, want %d", tc.chunk, got, tc.want)
		}
	}
}

// 세션이 켜 두고 간 모드만 끈다. 쪼개져 온 이스케이프도 알아본다. pty-host 가 붙을 때
// 다시 켜 주는 커서키(?1)·키패드(?66, ESC =)와 꺼 주는 auto-wrap(?7)도 되돌린다.
func TestAttachTerminalModesResetWhatTheSessionLeftOn(t *testing.T) {
	s := &attachScreen{}
	for _, chunk := range []string{
		"\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[>1u\x1b[?10",
		"06;1000h",
		"\x1b[?1000l",
		"\x1b[?1h\x1b=\x1b[?7l\x1b[>4;2m",
	} {
		if got := s.write([]byte(chunk), false); string(got) != chunk {
			t.Fatalf("live output %q was written as %q, want it unchanged", chunk, got)
		}
	}
	got := string(s.resetSequence())
	for _, want := range []string{"\x1b[?1049l", "\x1b[?1006l", "\x1b[?2004l", "\x1b[?1l", "\x1b>", "\x1b[<u", "\x1b[>4m", "\x1b[?7h", "\x1b[?25h", "\x1b[0m\r\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("reset %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "\x1b[?1000l") {
		t.Errorf("reset %q switches off mouse mode 1000, which the session already switched off", got)
	}
	if plain := string((&attachScreen{}).resetSequence()); plain != "\x1b[0m\r\n" {
		t.Errorf("reset after a quiet session = %q, want only the color reset and a new line", plain)
	}

	// 세션이 스스로 되돌린 것은 다시 되돌리지 않는다: ESC >, ?66l, ?7h, kitty pop, DECSTR, RIS.
	cases := []struct{ output, unwanted string }{
		{"\x1b=\x1b>", "\x1b>"},
		{"\x1b[?66h\x1b[?66l", "\x1b>"},
		{"\x1b[?7l\x1b[?7h", "\x1b[?7h"},
		{"\x1b[>1u\x1b[>5u\x1b[<2u", "\x1b[<"},
		{"\x1b[?1h\x1b[?25l\x1b[!p", "\x1b[?1l"},
		{"\x1b[?1049h\x1b[?1000h\x1bc", "\x1b[?1049l"},
	}
	for _, tc := range cases {
		s := &attachScreen{}
		s.write([]byte(tc.output), false)
		if got := string(s.resetSequence()); strings.Contains(got, tc.unwanted) {
			t.Errorf("after %q the reset %q still writes %q", tc.output, got, tc.unwanted)
		}
	}
	twice := &attachScreen{}
	twice.write([]byte("\x1b[>1u\x1b[>5u"), false)
	if got := string(twice.resetSequence()); !strings.Contains(got, "\x1b[<2u") {
		t.Errorf("reset %q does not pop both kitty keyboard entries", got)
	}
}

// replay 로 쓰는 출력에서는 터미널이 답하는 질의만 빠지고, 화면을 그리는 시퀀스는 남는다.
// 두 프레임에 걸쳐 쪼개진 질의도 빠진다. 붙은 뒤의 출력은 그대로 쓴다.
func TestAttachScreenLeavesTheReplayedQueriesOut(t *testing.T) {
	queries := []string{
		"\x1b[6n", "\x1b[5n", "\x1b[?6n", "\x1b[?996n", // DSR, CPR
		"\x1b[c", "\x1b[0c", "\x1b[>c", "\x1b[>0c", "\x1b[=c", "\x1bZ", // DA
		"\x1b[>q", "\x1b[>0q", // XTVERSION
		"\x1b[?u",                              // kitty keyboard
		"\x1b[?2026$p", "\x1b[4$p", "\x1b[1$w", // DECRQM, DECRQPSR
		"\x1b[?4m", "\x1b[?1;1;0S", "\x1b[14t", "\x1b[18t", "\x1b[x", "\x1b[1;1;1;1;1;1*y",
		"\x1b]11;?\x07", "\x1b]10;?\x1b\\", "\x1b]4;1;?\x07", "\x1b]52;c;?\x07", "\x1b]1337;ReportCellSize\x07",
		"\x1bP$qm\x1b\\", "\x1bP+q544e\x1b\\", // DECRQSS, XTGETTCAP
		"\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\", // kitty graphics query
		"\x05", // ENQ
	}
	for _, q := range queries {
		s := &attachScreen{}
		if got := string(s.write([]byte("A"+q+"B"), true)); got != "AB" {
			t.Errorf("replayed %q was written as %q, want the query left out", q, got)
		}
		if got := string((&attachScreen{}).write([]byte("A"+q+"B"), false)); got != "A"+q+"B" {
			t.Errorf("live %q was written as %q, want it unchanged", q, got)
		}
	}
	kept := []string{
		"\x1b[0m", "\x1b[38;2;1;2;3m", "\x1b[2 q", "\x1b[>1u", "\x1b[<u", "\x1b[=1;1u", "\x1b[?1049h", "\x1b[>4;2m",
		"\x1b[8;30;100t", "\x1b[H\x1b[2J", "\x1b=", "\x1b(B", "\x1b]0;title\x07", "\x1b]8;;https://x?y\x1b\\",
		"\x1b]52;c;aGk=\x07", "\x1bP1$r0m\x1b\\", "\x1b_Ga=T,f=100;AAAA\x1b\\", "한글",
	}
	for _, k := range kept {
		if got := string((&attachScreen{}).write([]byte("A"+k+"B"), true)); got != "A"+k+"B" {
			t.Errorf("replayed %q was written as %q, want it kept", k, got)
		}
	}

	// 쪼개진 질의: 첫 프레임은 끝의 시퀀스를 들고 있다가 다음 프레임과 함께 판정한다.
	s := &attachScreen{}
	var got []byte
	for _, chunk := range []string{"one\x1b", "[6", "ntwo\x1b]11", ";?", "\x07three\x1b[1", "m"} {
		got = append(got, s.write([]byte(chunk), true)...)
	}
	if string(got) != "onetwothree\x1b[1m" {
		t.Fatalf("split replay was written as %q", got)
	}
	// replay 가 시퀀스 중간에서 끝나면, 들고 있던 바이트는 다음 live 출력 앞에 쓴다.
	s = &attachScreen{}
	first := string(s.write([]byte("tail\x1b[3"), true))
	second := string(s.write([]byte("1mlive"), false))
	if first+second != "tail\x1b[31mlive" {
		t.Fatalf("replay then live = %q + %q, want %q", first, second, "tail\x1b[31mlive")
	}
}

// 붙은 뒤 곧 시작해 쉬지 않고 오는 첫 묶음만 replay 다. 쉼과 상한은 소켓을 기다린 시간으로
// 재므로, 느린 터미널에 프레임을 쓰는 동안 다음 프레임이 기다린 시간은 쉼이 아니다.
func TestAttachReplayClockTakesTheFirstBurst(t *testing.T) {
	var idle attachReplayClock
	if idle.replaying(time.Unix(1000, 0)) {
		t.Fatal("data before the open is not replay")
	}
	type frame struct{ wait, write time.Duration }
	replay := func(frames []frame) []bool {
		var c attachReplayClock
		now := time.Unix(1000, 0)
		c.open(now)
		var got []bool
		for _, f := range frames {
			now = now.Add(f.wait)
			got = append(got, c.replaying(now))
			now = now.Add(f.write)
			c.written(now)
		}
		return got
	}
	repeat := func(n int, f frame) []frame {
		frames := make([]frame, n)
		for i := range frames {
			frames[i] = f
		}
		return frames
	}
	slow := repeat(10, frame{wait: time.Millisecond, write: 3 * attachReplayQuiet})
	cases := []struct {
		name   string
		frames []frame
		want   []bool
	}{
		{"쉼이 replay 를 끝낸다", []frame{
			{attachReplayFirstByte - time.Millisecond, 10 * time.Millisecond},
			{attachReplayQuiet - time.Millisecond, 10 * time.Millisecond},
			{attachReplayQuiet + time.Millisecond, 0},
			{0, 0},
		}, []bool{true, true, false, false}},
		{"늦게 시작한 출력은 replay 가 아니다", []frame{{attachReplayFirstByte + time.Millisecond, 0}}, []bool{false}},
		{"느린 터미널에 쓰는 시간은 쉼이 아니다", append(slow, frame{attachReplayQuiet + time.Millisecond, 0}),
			[]bool{true, true, true, true, true, true, true, true, true, true, false}},
		{"쉬지 않는 출력도 기다린 시간이 상한을 넘으면 끝난다", repeat(14, frame{wait: attachReplayQuiet / 2}),
			[]bool{true, true, true, true, true, true, true, true, true, true, true, true, true, false}},
	}
	for _, tc := range cases {
		if got := replay(tc.frames); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: replaying = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAttachNoticesFollowTheLocale(t *testing.T) {
	ko := attachNoticesFor("ko_KR.UTF-8")
	if got := ko.readOnly(attachReadOnlyLadoWorker); !strings.HasPrefix(got, "보기 전용") {
		t.Fatalf("Korean read-only notice = %q", got)
	}
	if got := attachNoticesFor("C").attached("s1"); got != fmt.Sprintf("Attached to session %s. Press Ctrl-] to detach.", "s1") {
		t.Fatalf("English attached notice = %q", got)
	}
	if got := ko.readOnly(attachInputAllowed); got != "" {
		t.Fatalf("notice for an input-allowed attach = %q, want none", got)
	}
}
