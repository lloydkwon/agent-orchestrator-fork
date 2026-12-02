//go:build linux

package ladodisplay

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestWorkerDisplayRealXvfb 는 이 기계의 진짜 Xvfb 를 띄워, 쿠키로만 붙을 수
// 있고 같은 DataDir 의 두 번째 Service 가 같은 프로세스를 되찾는지 본다.
// Xvfb·xprop 이 없으면 이유를 적고 건너뛴다.
func TestWorkerDisplayRealXvfb(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skipf("Xvfb is not installed (sudo apt install xvfb): %v", err)
	}
	if _, err := exec.LookPath("xprop"); err != nil {
		t.Skipf("xprop is not installed (sudo apt install x11-utils): %v", err)
	}
	dataDir := t.TempDir()
	first := New(Options{DataDir: dataDir})
	display, cookie, err := first.WorkerDisplay(context.Background())
	if err != nil {
		t.Fatalf("WorkerDisplay: %v", err)
	}
	pid := first.current.PID
	t.Cleanup(func() { stopRealXvfb(t, first, pid) })
	t.Logf("worker display %s, pid %d, xauthority %s", display, pid, cookie)

	if out, err := runXprop(display, cookie); err != nil {
		t.Fatalf("xprop -root with the cookie failed: %v\n%s", err, out)
	}
	if out, err := runXprop(display, "/dev/null"); err == nil {
		t.Fatalf("xprop -root without the cookie succeeded; the display is not access controlled\n%s", out)
	}

	second := New(Options{DataDir: dataDir})
	gotDisplay, gotCookie, err := second.WorkerDisplay(context.Background())
	if err != nil || gotDisplay != display || gotCookie != cookie {
		t.Fatalf("second Service WorkerDisplay = %q, %q, %v; want %q, %q", gotDisplay, gotCookie, err, display, cookie)
	}
	if second.current == nil || second.current.PID != pid {
		t.Fatalf("second Service current = %+v, want the adopted pid %d", second.current, pid)
	}
	if out, err := runXprop(gotDisplay, gotCookie); err != nil {
		t.Fatalf("xprop -root after adopting failed: %v\n%s", err, out)
	}
}

func runXprop(display, xauthority string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xprop", "-root")
	// 같은 키는 뒤 값이 쓰인다.
	cmd.Env = append(os.Environ(), "DISPLAY="+display, "XAUTHORITY="+xauthority)
	return cmd.CombinedOutput()
}

// stopRealXvfb 는 시험이 띄운 Xvfb 를 SIGTERM 으로 끝내 잠금과 소켓을 지우게
// 하고, 끝나지 않으면 SIGKILL 한다.
func stopRealXvfb(t *testing.T, s *Service, pid int) {
	t.Helper()
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for s.pidAlive(pid) {
		if time.Now().After(deadline) {
			t.Errorf("Xvfb pid %d did not exit on SIGTERM; killing it", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
