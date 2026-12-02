package ladompx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	testUID        = 4242
	testDisplay    = ":1"
	testXAuthority = "/home/u/.Xauthority"
	testXinputPath = "/usr/bin/xinput"
)

// fakeProc 는 가짜 proc 루트의 프로세스 하나다.
type fakeProc struct {
	pid     int
	uid     int
	exe     string   // exe 링크 대상. 비면 링크를 만들지 않는다(읽지 못함).
	cmdline []string // 비면 cmdline 파일을 만들지 않는다.
	environ []string // nil 이면 environ 파일을 만들지 않는다(읽지 못함).
}

func cuaDriver(pid int, environ ...string) fakeProc {
	exe := "/home/u/.cua-driver/packages/releases/0.70.7-x86_64-unknown-linux-gnu/cua-driver"
	return fakeProc{pid: pid, uid: testUID, exe: exe, cmdline: []string{exe, "mcp"}, environ: environ}
}

// writeProcRoot 는 <pid>/exe 심볼릭 링크, cmdline, environ, status 로 된 가짜 proc 루트를 만든다.
func writeProcRoot(t *testing.T, procs ...fakeProc) string {
	t.Helper()
	root := t.TempDir()
	// 숫자가 아닌 항목(self 등)은 건너뛰어야 한다.
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range procs {
		dir := filepath.Join(root, fmt.Sprint(p.pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		status := fmt.Sprintf("Name:\tproc\nState:\tS (sleeping)\nUid:\t%d\t%d\t%d\t%d\nGid:\t100\t100\t100\t100\n", p.uid, p.uid, p.uid, p.uid)
		writeFile(t, filepath.Join(dir, "status"), status)
		if p.exe != "" {
			if err := os.Symlink(p.exe, filepath.Join(dir, "exe")); err != nil {
				t.Fatal(err)
			}
		}
		if len(p.cmdline) > 0 {
			writeFile(t, filepath.Join(dir, "cmdline"), strings.Join(p.cmdline, "\x00")+"\x00")
		}
		if p.environ != nil {
			writeFile(t, filepath.Join(dir, "environ"), strings.Join(p.environ, "\x00")+"\x00")
		}
	}
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeXinput 은 xinput 을 흉내 낸다. list 는 고정 출력을 돌려주고 remove-master 는 기록한다.
type fakeXinput struct {
	mu        sync.Mutex
	list      string
	listErr   error
	removeErr map[string]error
	calls     [][]string
	envs      [][]string
}

func (f *fakeXinput) run(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{name}, args...))
	f.envs = append(f.envs, env)
	switch {
	case len(args) == 2 && args[0] == "list" && args[1] == "--short":
		return []byte(f.list), f.listErr
	case len(args) == 2 && args[0] == "remove-master":
		return nil, f.removeErr[args[1]]
	default:
		return nil, fmt.Errorf("unexpected xinput call %v", args)
	}
}

func (f *fakeXinput) setList(list string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = list
}

// removed 는 remove-master 로 지운 포인터 id 들이다.
func (f *fakeXinput) removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for _, c := range f.calls {
		if len(c) == 3 && c[1] == "remove-master" {
			ids = append(ids, c[2])
		}
	}
	return ids
}

func (f *fakeXinput) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// logBuffer 는 JSON slog 줄을 모은다.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

// recordsWithLevel 은 주어진 수준의 줄만 고른다.
func (b *logBuffer) recordsWithLevel(t *testing.T, level string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range b.records(t) {
		if rec["level"] == level {
			out = append(out, rec)
		}
	}
	return out
}

type harness struct {
	sweeper *Sweeper
	xinput  *fakeXinput
	logs    *logBuffer
}

func newHarness(t *testing.T, list, procRoot string) harness {
	t.Helper()
	x := &fakeXinput{list: list}
	logs := &logBuffer{}
	s := New(Options{
		Display:    testDisplay,
		XAuthority: testXAuthority,
		Log:        slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Run:        x.run,
		LookPath:   func(string) (string, error) { return testXinputPath, nil },
		ProcRoot:   procRoot,
		UID:        testUID,
	})
	return harness{sweeper: s, xinput: x, logs: logs}
}

var cuaList = humanList + cuaPair("CUA v1 4821", 16)

// 판정 표: 사람 화면을 쓸 수 있는 cua-driver 가 하나라도 있으면 남기고, 없으면 지운다.
func TestSweepDecisionTable(t *testing.T) {
	zsh := fakeProc{pid: 300, uid: testUID, exe: "/usr/bin/zsh", cmdline: []string{"/usr/bin/zsh"}, environ: []string{"DISPLAY=:1"}}
	claude := fakeProc{pid: 301, uid: testUID, exe: "/home/u/.local/share/claude/versions/2.1.334", cmdline: []string{"claude"}, environ: []string{"DISPLAY=:1"}}
	cases := []struct {
		name       string
		procs      []fakeProc
		wantRemove bool
	}{
		{"human cua-driver alive keeps", []fakeProc{zsh, cuaDriver(1650, "HOME=/home/u", "DISPLAY=:1")}, false},
		{"human cua-driver with :1.0 keeps", []fakeProc{cuaDriver(1650, "DISPLAY=:1.0")}, false},
		{"human cua-driver with unix:1 keeps", []fakeProc{cuaDriver(1650, "DISPLAY=unix:1")}, false},
		{"worker display :90 only removes", []fakeProc{zsh, cuaDriver(2001, "DISPLAY=:90", "XAUTHORITY=/x/cookie")}, true},
		{"no cua-driver removes", []fakeProc{zsh, claude}, true},
		{"no processes at all removes", nil, true},
		{"cua-driver without DISPLAY keeps", []fakeProc{cuaDriver(1650, "HOME=/home/u")}, false},
		{"cua-driver with empty DISPLAY keeps", []fakeProc{cuaDriver(1650, "DISPLAY=")}, false},
		{"cua-driver environ unreadable keeps", []fakeProc{cuaDriver(1650)}, false},
		{"cua-driver unparsable DISPLAY keeps", []fakeProc{cuaDriver(1650, "DISPLAY=garbage")}, false},
		{"cua-driver remote DISPLAY removes", []fakeProc{cuaDriver(1650, "DISPLAY=otherhost:1")}, true},
		{"other uid's cua-driver is not counted", []fakeProc{func() fakeProc { p := cuaDriver(1650, "DISPLAY=:1"); p.uid = testUID + 1; return p }()}, true},
		{"exe unreadable falls back to cmdline", []fakeProc{{pid: 1650, uid: testUID, cmdline: []string{"/opt/cua/cua-driver", "mcp"}, environ: []string{"DISPLAY=:1"}}}, false},
		{"deleted cua-driver exe still counts", []fakeProc{{pid: 1650, uid: testUID, exe: "/opt/cua/cua-driver (deleted)", environ: []string{"DISPLAY=:1"}}}, false},
		{"exe decides over cmdline", []fakeProc{{pid: 1650, uid: testUID, exe: "/usr/bin/node", cmdline: []string{"cua-driver"}, environ: []string{"DISPLAY=:1"}}}, true},
		{"human and worker cua-drivers keep", []fakeProc{cuaDriver(2001, "DISPLAY=:90"), cuaDriver(1650, "DISPLAY=:1")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, cuaList, writeProcRoot(t, tc.procs...))
			if err := h.sweeper.Sweep(context.Background()); err != nil {
				t.Fatalf("Sweep: %v", err)
			}
			var want []string
			if tc.wantRemove {
				want = []string{"16"}
			}
			if got := h.xinput.removed(); !slices.Equal(got, want) {
				t.Fatalf("removed = %v, want %v", got, want)
			}
		})
	}
}

// CUA 가 아닌 마스터는 cua-driver 가 없어도 손대지 않는다.
func TestSweepLeavesNonCUAMasters(t *testing.T) {
	list := humanList + cuaPair("Second seat", 30) + cuaPair("CUA v1 7", 50)
	h := newHarness(t, list, writeProcRoot(t))
	if err := h.sweeper.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if got := h.xinput.removed(); !slices.Equal(got, []string{"50"}) {
		t.Fatalf("removed = %v, want [50]", got)
	}
}

// CUA 묶음이 없으면 프로세스를 훑지 않고 끝난다(없는 proc 루트도 오류가 아니다).
func TestSweepWithoutCUAMasterDoesNotScan(t *testing.T) {
	h := newHarness(t, humanList+cuaPair("Second seat", 30), filepath.Join(t.TempDir(), "missing-proc"))
	if err := h.sweeper.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if n := h.xinput.callCount(); n != 1 {
		t.Fatalf("xinput calls = %d, want only the list call", n)
	}
	if recs := h.logs.records(t); len(recs) != 0 {
		t.Fatalf("logs = %v, want none", recs)
	}
}

// 프로세스를 훑지 못하면 지우지 않고 오류를 돌려준다(확신이 없으면 남긴다).
func TestSweepScanFailureKeeps(t *testing.T) {
	h := newHarness(t, cuaList, filepath.Join(t.TempDir(), "missing-proc"))
	if err := h.sweeper.Sweep(context.Background()); err == nil {
		t.Fatal("Sweep succeeded without a readable proc root")
	}
	if got := h.xinput.removed(); len(got) != 0 {
		t.Fatalf("removed = %v, want none", got)
	}
}

func TestSweepListFailureReturnsError(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t))
	h.xinput.listErr = errors.New("unable to connect to X server")
	err := h.sweeper.Sweep(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unable to connect to X server") {
		t.Fatalf("Sweep error = %v, want the list failure", err)
	}
	if got := h.xinput.removed(); len(got) != 0 {
		t.Fatalf("removed = %v, want none", got)
	}
}

// 한 묶음을 지우지 못해도 나머지는 지우고, 실패를 돌려준다.
func TestSweepRemoveFailureContinues(t *testing.T) {
	h := newHarness(t, humanList+cuaPair("CUA v1 1", 16)+cuaPair("CUA v1 2", 20), writeProcRoot(t))
	h.xinput.removeErr = map[string]error{"16": errors.New("BadDevice")}
	err := h.sweeper.Sweep(context.Background())
	if err == nil || !strings.Contains(err.Error(), "CUA v1 1 pointer") || !strings.Contains(err.Error(), "BadDevice") {
		t.Fatalf("Sweep error = %v, want the failed group", err)
	}
	if got := h.xinput.removed(); !slices.Equal(got, []string{"16", "20"}) {
		t.Fatalf("removed = %v, want [16 20]", got)
	}
	warns := h.logs.recordsWithLevel(t, "WARN")
	if len(warns) != 1 || warns[0]["name"] != "CUA v1 2 pointer" {
		t.Fatalf("warn logs = %v, want one for the removed group", warns)
	}
}

// 지울 때마다 Warn 한 줄에 장치 이름·id·짝 키보드 id·까닭이 있다.
func TestSweepRemoveLogsWarnLine(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t, cuaDriver(2001, "DISPLAY=:90")))
	if err := h.sweeper.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	warns := h.logs.recordsWithLevel(t, "WARN")
	if len(warns) != 1 {
		t.Fatalf("warn logs = %v, want one", warns)
	}
	assertGroupLog(t, warns[0], reasonOrphaned)
	if got := warns[0]["cuaDrivers"]; got != "pid 2001 DISPLAY=:90" {
		t.Fatalf("cuaDrivers = %v, want the worker-display process", got)
	}
}

// 남길 때 Info 한 줄을 쓰고, 다음 Sweep 에서 같은 묶음·까닭이면 다시 쓰지 않는다.
func TestSweepKeepLogsInfoOnce(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t, cuaDriver(1650, "DISPLAY=:1"), cuaDriver(1651)))
	for range 2 {
		if err := h.sweeper.Sweep(context.Background()); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
	}
	infos := h.logs.recordsWithLevel(t, "INFO")
	if len(infos) != 1 {
		t.Fatalf("info logs = %v, want exactly one across two sweeps", infos)
	}
	assertGroupLog(t, infos[0], reasonInUse)
	if got := infos[0]["cuaDrivers"]; got != "pid 1650 DISPLAY=:1; pid 1651 environ unreadable" {
		t.Fatalf("cuaDrivers = %v", got)
	}
	if got := h.xinput.removed(); len(got) != 0 {
		t.Fatalf("removed = %v, want none", got)
	}
}

// 묶음이 사라졌다가 같은 id 로 다시 생기면 «남김» 을 다시 쓴다.
func TestSweepKeepLogsAgainAfterGroupReturns(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t, cuaDriver(1650, "DISPLAY=:1")))
	for _, list := range []string{cuaList, humanList, cuaList} {
		h.xinput.setList(list)
		if err := h.sweeper.Sweep(context.Background()); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
	}
	if infos := h.logs.recordsWithLevel(t, "INFO"); len(infos) != 2 {
		t.Fatalf("info logs = %v, want two", infos)
	}
}

func assertGroupLog(t *testing.T, rec map[string]any, reason string) {
	t.Helper()
	want := map[string]any{
		"name":       "CUA v1 4821 pointer",
		"id":         float64(16),
		"keyboardId": float64(17),
		"reason":     reason,
		"display":    testDisplay,
	}
	for key, value := range want {
		if !reflect.DeepEqual(rec[key], value) {
			t.Fatalf("log %s = %v, want %v (record %v)", key, rec[key], value, rec)
		}
	}
}

// xinput 이 없으면 처음 한 번만 Info 를 쓰고 nil 을 돌려준다.
func TestSweepWithoutXinput(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t))
	h.sweeper.lookPath = func(string) (string, error) { return "", errors.New("executable file not found in $PATH") }
	for range 3 {
		if err := h.sweeper.Sweep(context.Background()); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
	}
	if n := h.xinput.callCount(); n != 0 {
		t.Fatalf("xinput calls = %d, want none", n)
	}
	infos := h.logs.recordsWithLevel(t, "INFO")
	if len(infos) != 1 || !strings.Contains(fmt.Sprint(infos[0]["msg"]), "xinput not found") {
		t.Fatalf("info logs = %v, want one xinput-missing line", infos)
	}
}

// xinput 은 사람 화면 env 로 돈다: 데몬 env 의 DISPLAY·XAUTHORITY 는 Options 값으로 바뀐다.
func TestSweepRunsXinputOnHumanDisplay(t *testing.T) {
	t.Setenv("DISPLAY", ":7")
	t.Setenv("XAUTHORITY", "/tmp/daemon-cookie")
	h := newHarness(t, cuaList, writeProcRoot(t))
	if err := h.sweeper.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if len(h.xinput.calls) != 2 {
		t.Fatalf("calls = %v, want list and remove-master", h.xinput.calls)
	}
	for i, call := range h.xinput.calls {
		if call[0] != testXinputPath {
			t.Fatalf("call %d ran %q, want the looked-up xinput", i, call[0])
		}
		env := h.xinput.envs[i]
		if got := envValues(env, "DISPLAY"); !slices.Equal(got, []string{testDisplay}) {
			t.Fatalf("call %d DISPLAY = %v, want [%s]", i, got, testDisplay)
		}
		if got := envValues(env, "XAUTHORITY"); !slices.Equal(got, []string{testXAuthority}) {
			t.Fatalf("call %d XAUTHORITY = %v, want [%s]", i, got, testXAuthority)
		}
	}
}

// XAuthority 가 비면 XAUTHORITY 를 두지 않아 X 라이브러리 기본 쿠키를 쓴다.
func TestHumanEnvWithoutXAuthority(t *testing.T) {
	t.Setenv("XAUTHORITY", "/tmp/daemon-cookie")
	s := New(Options{Display: ":3"})
	env := s.humanEnv()
	if got := envValues(env, "XAUTHORITY"); len(got) != 0 {
		t.Fatalf("XAUTHORITY = %v, want none", got)
	}
	if got := envValues(env, "DISPLAY"); !slices.Equal(got, []string{":3"}) {
		t.Fatalf("DISPLAY = %v, want [:3]", got)
	}
}

func TestSweepWithoutDisplayFails(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t))
	h.sweeper.display = " "
	if err := h.sweeper.Sweep(context.Background()); err == nil {
		t.Fatal("Sweep succeeded without a human display")
	}
	if n := h.xinput.callCount(); n != 0 {
		t.Fatalf("xinput calls = %d, want none", n)
	}
}

// 동시에 불러도 한 번에 하나씩 돈다(-race 로 본다).
func TestSweepConcurrentCalls(t *testing.T) {
	h := newHarness(t, cuaList, writeProcRoot(t, cuaDriver(1650, "DISPLAY=:1")))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := h.sweeper.Sweep(context.Background()); err != nil {
				t.Errorf("Sweep: %v", err)
			}
		})
	}
	wg.Wait()
	if infos := h.logs.recordsWithLevel(t, "INFO"); len(infos) != 1 {
		t.Fatalf("info logs = %v, want one", infos)
	}
}

func TestNewDefaults(t *testing.T) {
	s := New(Options{Display: ":1"})
	if s.procRoot != defaultProcRoot || s.uid != os.Getuid() || s.log == nil || s.run == nil || s.lookPath == nil {
		t.Fatalf("defaults not filled: procRoot=%q uid=%d", s.procRoot, s.uid)
	}
}

func envValues(env []string, key string) []string {
	var values []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			values = append(values, v)
		}
	}
	return values
}
