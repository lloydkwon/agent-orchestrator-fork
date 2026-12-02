package ladompx

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 시험용 Xvfb 번호 범위. 사람 화면(:0·:1)과 LADO 워커 화면(:90~:129)에서 떨어져 있다.
const (
	testDisplayFirst = 160
	testDisplayLast  = 199
	xvfbReadyTimeout = 10 * time.Second
)

// 실제 X 서버에서 «CUA» 묶음을 만들고, 그 화면을 쓰는 cua-driver 가 있으면 남고
// 없으면 지워져 기본 한 벌만 남는지 본다. 사람 화면은 건드리지 않는다: 쿠키를 준
// 임시 Xvfb 를 사람 화면으로 삼는다.
func TestSweepRealXvfb(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux X11 tools (Xvfb, xinput)")
	}
	for _, bin := range []string{"Xvfb", "xinput"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed: %v", bin, err)
		}
	}
	display, cookie := startTestXvfb(t)
	env := testXEnv(display, cookie)
	before := xinputList(t, env)

	// xinput 은 늘 시험 Xvfb 의 env 로 돌린다. cmd.Env 가 비면 시험 프로세스의
	// env(사람 화면)를 써서 사람 화면에 묶음을 만든다.
	withCUA := xinputListEnv(t, env, "create-master", "CUA v1 probe")
	if !strings.Contains(withCUA, "CUA v1 probe pointer") {
		t.Fatalf("CUA master was not created:\n%s", withCUA)
	}

	logs := &logBuffer{}
	newSweeper := func(procRoot string) *Sweeper {
		return New(Options{
			Display:    display,
			XAuthority: cookie,
			Log:        slog.New(slog.NewJSONHandler(logs, nil)),
			ProcRoot:   procRoot,
		})
	}
	uid := os.Getuid()
	exe := "/home/u/.cua-driver/packages/releases/0.70.7-x86_64-unknown-linux-gnu/cua-driver"
	inUse := writeProcRoot(t, fakeProc{pid: 1650, uid: uid, exe: exe, environ: []string{"DISPLAY=" + display}})
	if err := newSweeper(inUse).Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep with a cua-driver on the display: %v", err)
	}
	if got := xinputList(t, env); got != withCUA {
		t.Fatalf("Sweep changed the devices while a cua-driver used the display:\nbefore:\n%s\nafter:\n%s", withCUA, got)
	}
	if infos := logs.recordsWithLevel(t, "INFO"); len(infos) != 1 || infos[0]["name"] != "CUA v1 probe pointer" {
		t.Fatalf("info logs = %v, want one kept line", infos)
	}

	elsewhere := writeProcRoot(t, fakeProc{pid: 2001, uid: uid, exe: exe, environ: []string{"DISPLAY=:90"}})
	if err := newSweeper(elsewhere).Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep without a cua-driver on the display: %v", err)
	}
	if got := xinputList(t, env); got != before {
		t.Fatalf("devices after Sweep differ from the default pair:\nwant:\n%s\ngot:\n%s", before, got)
	}
	masters := parseMasters(before)
	if len(masters) != 2 || masters[0].name != "Virtual core pointer" || masters[1].name != "Virtual core keyboard" {
		t.Fatalf("default masters = %+v, want the Virtual core pair", masters)
	}
	if warns := logs.recordsWithLevel(t, "WARN"); len(warns) != 1 || warns[0]["name"] != "CUA v1 probe pointer" {
		t.Fatalf("warn logs = %v, want one removed line", warns)
	}
}

// testXEnv 는 시험 Xvfb 에 붙는 env 다. 시험 프로세스의 DISPLAY·XAUTHORITY 는 버린다.
func testXEnv(display, cookie string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "DISPLAY=") || strings.HasPrefix(kv, "XAUTHORITY=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "DISPLAY="+display, "XAUTHORITY="+cookie, "LC_ALL=C")
}

func xinputList(t *testing.T, env []string) string {
	t.Helper()
	return xinputListEnv(t, env)
}

// xinputListEnv 는 env 로 xinput 명령(있으면)을 먼저 돌리고 list --short 를 돌려준다.
func xinputListEnv(t *testing.T, env []string, args ...string) string {
	t.Helper()
	displays := envValues(env, "DISPLAY")
	if len(displays) != 1 || displays[0] == os.Getenv("DISPLAY") {
		t.Fatalf("refusing to run xinput with DISPLAY %v: not the test Xvfb", displays)
	}
	if len(args) > 0 {
		cmd := exec.Command("xinput", args...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("xinput %v: %v: %s", args, err, out)
		}
	}
	cmd := exec.Command("xinput", "list", "--short")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("xinput list --short: %v", err)
	}
	return string(out)
}

// startTestXvfb 는 쿠키를 준 임시 Xvfb 를 띄우고 DISPLAY 와 쿠키 경로를 돌려준다.
// -noreset 이 없으면 마지막 클라이언트가 끊길 때 서버가 재설정되어 만든 마스터가 사라진다.
func startTestXvfb(t *testing.T) (display, cookie string) {
	t.Helper()
	dir := t.TempDir()
	for n := testDisplayFirst; n <= testDisplayLast; n++ {
		if displayTaken(n) {
			continue
		}
		cookie = filepath.Join(dir, fmt.Sprintf("xauthority-%d", n))
		writeCookie(t, cookie, n)
		if startXvfbOn(t, n, cookie, filepath.Join(dir, fmt.Sprintf("xvfb-%d.log", n))) {
			return ":" + strconv.Itoa(n), cookie
		}
	}
	t.Skipf("no free X display in :%d..:%d", testDisplayFirst, testDisplayLast)
	return "", ""
}

func displayTaken(n int) bool {
	for _, p := range []string{fmt.Sprintf("/tmp/.X%d-lock", n), fmt.Sprintf("/tmp/.X11-unix/X%d", n)} {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

// startXvfbOn 은 :n 에 Xvfb 를 띄우고 -displayfd 로 준비를 기다린다. 뜨지 못하면 false 다.
func startXvfbOn(t *testing.T, n int, cookie, logPath string) bool {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logFile.Close() }()
	cmd := exec.Command("Xvfb", ":"+strconv.Itoa(n), "-displayfd", "3", "-auth", cookie,
		"-nolisten", "tcp", "-noreset", "-screen", "0", "640x480x24")
	cmd.ExtraFiles = []*os.File{w}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		t.Fatalf("start Xvfb: %v", err)
	}
	_ = w.Close()
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	stop := func() {
		_ = cmd.Process.Kill()
		<-exited
	}

	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(r).ReadString('\n')
		ready <- strings.TrimSpace(line)
	}()
	select {
	case got := <-ready:
		if got != strconv.Itoa(n) {
			stop()
			logText, _ := os.ReadFile(logPath)
			t.Logf("Xvfb :%d did not start (displayfd %q): %s", n, got, tail(string(logText)))
			return false
		}
		t.Cleanup(stop)
		return true
	case <-time.After(xvfbReadyTimeout):
		stop()
		t.Fatalf("Xvfb :%d not ready within %s", n, xvfbReadyTimeout)
		return false
	}
}

// writeCookie 는 MIT-MAGIC-COOKIE-1 항목 하나(FamilyWild, 빈 주소, 번호 n)를 0600 으로 쓴다.
func writeCookie(t *testing.T, path string, n int) {
	t.Helper()
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	var buf []byte
	buf = binary.BigEndian.AppendUint16(buf, 0xFFFF)
	for _, field := range [][]byte{nil, []byte(strconv.Itoa(n)), []byte("MIT-MAGIC-COOKIE-1"), secret} {
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(field)))
		buf = append(buf, field...)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
}

func tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, "\n")
}
