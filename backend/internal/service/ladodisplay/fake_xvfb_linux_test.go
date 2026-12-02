//go:build linux

package ladodisplay

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// 가짜 Xvfb 는 Go 시험 helper process 꼴이다. 시험 실행 파일(os.Args[0])을
// 가리키는 "Xvfb" 심볼릭 링크를 GO_WANT_HELPER_PROCESS=1 로 부르면 TestMain 이
// 시험 대신 runFakeXvfb 를 돈다. argv[0] 이 ".../Xvfb" 라 /proc 의 cmdline 은
// 진짜 Xvfb 와 같은 꼴이다.
const (
	helperProcessEnv = "GO_WANT_HELPER_PROCESS"
	fakeModeEnv      = "LADODISPLAY_FAKE_XVFB_MODE"
	fakeLockDirEnv   = "LADODISPLAY_FAKE_XVFB_LOCK_DIR"

	fakeModeOK    = "ok"    // 잠금을 쓰고 번호를 알린 뒤 남는다.
	fakeModeHang  = "hang"  // 번호를 알리지 않고 남는다.
	fakeModeExit  = "exit"  // stderr 에 오류를 쓰고 바로 끝난다.
	fakeModeWrong = "wrong" // 다른 번호를 알린다.
)

func TestMain(m *testing.M) {
	if os.Getenv(helperProcessEnv) == "1" {
		os.Exit(runFakeXvfb(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// runFakeXvfb 는 진짜 Xvfb 의 인자(:N, -displayfd 3 …)를 받아 흉내 낸다.
func runFakeXvfb(args []string) int {
	display := ""
	for _, arg := range args {
		if strings.HasPrefix(arg, ":") {
			display = strings.TrimPrefix(arg, ":")
		}
	}
	fmt.Fprintf(os.Stderr, "fake Xvfb pid=%d display=:%s\n", os.Getpid(), display)
	mode := os.Getenv(fakeModeEnv)
	switch mode {
	case fakeModeExit:
		fmt.Fprintln(os.Stderr, "Fatal server error: fake failure")
		return 1
	case fakeModeHang:
		sleepForever()
	}
	if dir := os.Getenv(fakeLockDirEnv); dir != "" {
		// 진짜 X 서버처럼 "%10d\n" 꼴로 잠금을 쓴다. SIGKILL 로 죽으면 낡은
		// 잠금이 남는다.
		lock := filepath.Join(dir, ".X"+display+"-lock")
		_ = os.WriteFile(lock, fmt.Appendf(nil, "%10d\n", os.Getpid()), 0o444)
	}
	reported := display
	if mode == fakeModeWrong {
		reported = "7"
	}
	ready := os.NewFile(readyFD, "displayfd")
	fmt.Fprintf(ready, "%s\n", reported)
	_ = ready.Close()
	sleepForever()
	return 0
}

func sleepForever() {
	for {
		time.Sleep(time.Hour)
	}
}

// fakeXvfb 는 가짜 Xvfb 를 띄우는 Options 를 만들고, 띄운 프로세스를 세고
// 시험이 끝나면 죽인다.
type fakeXvfb struct {
	path   string // 시험 실행 파일을 가리키는 ".../Xvfb"
	x11Dir string // 가짜 /tmp (잠금·.X11-unix)

	mu     sync.Mutex
	mode   string
	starts int
	pids   []int
}

func newFakeXvfb(t *testing.T) *fakeXvfb {
	t.Helper()
	exe, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatalf("test binary path: %v", err)
	}
	path := filepath.Join(t.TempDir(), "Xvfb")
	if err := os.Symlink(exe, path); err != nil {
		t.Fatalf("symlink fake Xvfb: %v", err)
	}
	x11Dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(x11Dir, ".X11-unix"), 0o700); err != nil {
		t.Fatalf("make fake .X11-unix: %v", err)
	}
	f := &fakeXvfb{path: path, x11Dir: x11Dir, mode: fakeModeOK}
	t.Cleanup(f.killAll)
	return f
}

func (f *fakeXvfb) setMode(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode = mode
}

func (f *fakeXvfb) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func (f *fakeXvfb) lastPID(t *testing.T) int {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pids) == 0 {
		t.Fatal("no fake Xvfb was started")
	}
	return f.pids[len(f.pids)-1]
}

// start 는 Options.StartCommand 다. 가짜로 돌게 env 를 더하고 시작한다.
func (f *fakeXvfb) start(cmd *exec.Cmd) error {
	f.mu.Lock()
	mode := f.mode
	f.mu.Unlock()
	cmd.Env = append(os.Environ(),
		helperProcessEnv+"=1", fakeModeEnv+"="+mode, fakeLockDirEnv+"="+f.x11Dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	f.mu.Lock()
	f.starts++
	f.pids = append(f.pids, cmd.Process.Pid)
	f.mu.Unlock()
	return nil
}

// killAll 은 시험이 띄운 가짜를 모두 죽인다. Setsid 라 시험이 끝나도 남기
// 때문이다. 거두기는 Service 의 Wait 고루틴이 한다.
func (f *fakeXvfb) killAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pid := range f.pids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func (f *fakeXvfb) options(dataDir string) Options {
	return Options{
		DataDir:      dataDir,
		XvfbPath:     f.path,
		StartCommand: f.start,
		X11TmpDir:    f.x11Dir,
		ReadyTimeout: 5 * time.Second,
	}
}

// writeLock 은 가짜 /tmp 에 화면 display 의 잠금을 쓴다.
func (f *fakeXvfb) writeLock(t *testing.T, display int, content string) {
	t.Helper()
	path := filepath.Join(f.x11Dir, fmt.Sprintf(".X%d-lock", display))
	if err := os.WriteFile(path, []byte(content), 0o444); err != nil {
		t.Fatalf("write lock: %v", err)
	}
}

// writeSocket 은 가짜 /tmp 에 화면 display 의 소켓 자리를 만든다.
func (f *fakeXvfb) writeSocket(t *testing.T, display int) {
	t.Helper()
	path := filepath.Join(f.x11Dir, ".X11-unix", fmt.Sprintf("X%d", display))
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write socket: %v", err)
	}
}

// writeStateFile 은 dataDir 에 state.json 을 손으로 쓴다.
func writeStateFile(t *testing.T, dataDir string, st workerXvfb) {
	t.Helper()
	dir := filepath.Join(dataDir, "lado", "worker-display")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make state dir: %v", err)
	}
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("encode state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

// readStateFile 은 dataDir 의 state.json 을 읽는다.
func readStateFile(t *testing.T, dataDir string) workerXvfb {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dataDir, "lado", "worker-display", "state.json"))
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var st workerXvfb
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode state %q: %v", data, err)
	}
	return st
}

// deadPID 는 이미 끝나고 거둬진 프로세스의 pid 다.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	return cmd.Process.Pid
}

// waitGone 은 pid 가 죽거나 좀비가 될 때까지 기다린다.
func waitGone(t *testing.T, s *Service, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.pidAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d is still alive", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// procGone 은 /proc/<pid> 가 없어졌는지(거둬졌는지) 본다.
func procGone(pid int) bool {
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return os.IsNotExist(err)
}
