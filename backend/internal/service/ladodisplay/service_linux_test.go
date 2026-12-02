//go:build linux

package ladodisplay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestPickDisplay(t *testing.T) {
	t.Parallel()
	livePID := strconv.Itoa(os.Getpid())
	cases := []struct {
		name      string
		preferred int
		setup     func(t *testing.T, f *fakeXvfb)
		want      int
		wantErr   bool
	}{
		{name: "empty range starts at :90", want: 90},
		{
			name: "skips a live lock, a socket and takes a stale lock",
			setup: func(t *testing.T, f *fakeXvfb) {
				f.writeLock(t, 90, fmt.Sprintf("%10s\n", livePID))
				f.writeSocket(t, 91)
				f.writeLock(t, 92, fmt.Sprintf("%10d\n", deadPID(t)))
			},
			want: 92,
		},
		{
			name: "an unreadable lock counts as held",
			setup: func(t *testing.T, f *fakeXvfb) {
				f.writeLock(t, 90, "garbage")
			},
			want: 91,
		},
		{name: "state display comes first", preferred: 100, want: 100},
		{
			name:      "state display with a stale lock and socket is reused",
			preferred: 100,
			setup: func(t *testing.T, f *fakeXvfb) {
				f.writeLock(t, 100, fmt.Sprintf("%10d\n", deadPID(t)))
				f.writeSocket(t, 100)
			},
			want: 100,
		},
		{
			name:      "state display held by a live process falls back to the scan",
			preferred: 100,
			setup: func(t *testing.T, f *fakeXvfb) {
				f.writeLock(t, 100, livePID)
			},
			want: 90,
		},
		{name: "state display outside the range is ignored", preferred: 5, want: 90},
		{
			name: "a full range is an error",
			setup: func(t *testing.T, f *fakeXvfb) {
				for n := firstDisplay; n <= lastDisplay; n++ {
					if n%2 == 0 {
						f.writeLock(t, n, livePID)
					} else {
						f.writeSocket(t, n)
					}
				}
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeXvfb(t)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			got, err := New(f.options(t.TempDir())).pickDisplay(tc.preferred)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("pickDisplay = %d, want an error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("pickDisplay = %d, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestPIDAliveReadsProcessState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeStat := func(pid int, stat string) {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeStat(100, "100 (Xvfb) S 1 100 100 0 -1")
	writeStat(101, "101 (odd) Z name) Z 1 101 101 0 -1")
	writeStat(102, "102 (Xvfb) X 1 102 102 0 -1")
	s := New(Options{ProcRoot: root})
	for pid, want := range map[int]bool{100: true, 101: false, 102: false, 103: false, 0: false} {
		if got := s.pidAlive(pid); got != want {
			t.Errorf("pidAlive(%d) = %v, want %v", pid, got, want)
		}
	}
}

func TestXvfbCmdlineMatches(t *testing.T) {
	t.Parallel()
	const cookie = "/data/lado/worker-display/xauthority"
	good := append([]string{"/usr/bin/Xvfb"}, xvfbArgs(93, cookie)...)
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "our Xvfb", args: good, want: true},
		{name: "other display", args: append([]string{"/usr/bin/Xvfb"}, xvfbArgs(94, cookie)...)},
		{name: "other cookie", args: append([]string{"/usr/bin/Xvfb"}, xvfbArgs(93, "/other/xauthority")...)},
		{name: "not Xvfb", args: append([]string{"/usr/bin/Xorg"}, xvfbArgs(93, cookie)...)},
		{name: "-auth without a value", args: []string{"Xvfb", ":93", "-auth"}},
		{name: "empty", args: nil},
	}
	for _, tc := range cases {
		if got := xvfbCmdlineMatches(tc.args, 93, cookie); got != tc.want {
			t.Errorf("%s: xvfbCmdlineMatches = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWorkerDisplayStartsXvfbWithCookieAndState(t *testing.T) {
	t.Parallel()
	f := newFakeXvfb(t)
	dataDir := t.TempDir()
	s := New(f.options(dataDir))

	display, xauthority, err := s.WorkerDisplay(context.Background())
	if err != nil {
		t.Fatalf("WorkerDisplay: %v", err)
	}
	wantCookie := filepath.Join(dataDir, "lado", "worker-display", "xauthority")
	if display != ":90" || xauthority != wantCookie {
		t.Fatalf("WorkerDisplay = %q, %q; want :90, %q", display, xauthority, wantCookie)
	}
	pid := f.lastPID(t)
	if st := readStateFile(t, dataDir); st != (workerXvfb{Display: 90, PID: pid}) {
		t.Fatalf("state.json = %+v, want display 90 pid %d", st, pid)
	}

	// 쿠키: FamilyWild, 빈 주소, 번호 "90", MIT-MAGIC-COOKIE-1, 16바이트, 0600.
	data, err := os.ReadFile(xauthority)
	if err != nil {
		t.Fatalf("read cookie: %v", err)
	}
	prefix := append([]byte{0xFF, 0xFF, 0, 0, 0, 2, '9', '0', 0, 18}, []byte("MIT-MAGIC-COOKIE-1")...)
	prefix = append(prefix, 0, 16)
	if !bytes.HasPrefix(data, prefix) || len(data) != len(prefix)+16 {
		t.Fatalf("cookie bytes = %x, want prefix %x and 16 cookie bytes", data, prefix)
	}
	if bytes.Equal(data[len(prefix):], make([]byte, 16)) {
		t.Fatal("cookie is all zero")
	}
	assertMode(t, xauthority, 0o600)

	// Xvfb 인자와 Setsid(세션 id 가 자기 pid).
	args := s.cmdline(pid)
	wantArgs := append([]string{f.path}, xvfbArgs(90, wantCookie)...)
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("Xvfb argv = %q, want %q", args, wantArgs)
	}
	if !slices.Contains(args, "-nolisten") || !slices.Contains(args, "1920x1080x24") {
		t.Fatalf("Xvfb argv = %q", args)
	}
	if sid := sessionID(t, pid); sid != pid {
		t.Fatalf("Xvfb session id = %d, want its own pid %d (Setsid)", sid, pid)
	}
	logData, _ := os.ReadFile(filepath.Join(dataDir, "lado", "worker-display", "xvfb.log"))
	if !strings.Contains(string(logData), fmt.Sprintf("fake Xvfb pid=%d", pid)) {
		t.Fatalf("xvfb.log = %q, want the fake's stderr", logData)
	}

	// 살아 있는 동안 다시 불러도 다시 띄우지 않는다.
	again, _, err := s.WorkerDisplay(context.Background())
	if err != nil || again != display || f.startCount() != 1 {
		t.Fatalf("second WorkerDisplay = %q, %v with %d starts; want %q and 1 start", again, err, f.startCount(), display)
	}
}

func TestWorkerDisplayReusesStateDisplayWithStaleLock(t *testing.T) {
	t.Parallel()
	f := newFakeXvfb(t)
	dataDir := t.TempDir()
	dead := deadPID(t)
	writeStateFile(t, dataDir, workerXvfb{Display: 95, PID: dead})
	f.writeLock(t, 95, fmt.Sprintf("%10d\n", dead))
	f.writeSocket(t, 95)

	display, _, err := New(f.options(dataDir)).WorkerDisplay(context.Background())
	if err != nil || display != ":95" {
		t.Fatalf("WorkerDisplay = %q, %v; want :95 (the state display, its lock is stale)", display, err)
	}
	if st := readStateFile(t, dataDir); st.Display != 95 || st.PID != f.lastPID(t) {
		t.Fatalf("state.json = %+v, want display 95 and the new pid", st)
	}
}

func TestWorkerDisplayAdoptsRunningXvfbWithoutRewritingCookie(t *testing.T) {
	t.Parallel()
	f := newFakeXvfb(t)
	dataDir := t.TempDir()
	first := New(f.options(dataDir))
	display, cookie, err := first.WorkerDisplay(context.Background())
	if err != nil {
		t.Fatalf("first WorkerDisplay: %v", err)
	}
	pid := f.lastPID(t)
	before := readFileAndModTime(t, cookie)

	// 다시 뜬 데몬의 Service.
	second := New(f.options(dataDir))
	gotDisplay, gotCookie, err := second.WorkerDisplay(context.Background())
	if err != nil || gotDisplay != display || gotCookie != cookie {
		t.Fatalf("adopting WorkerDisplay = %q, %q, %v; want %q, %q", gotDisplay, gotCookie, err, display, cookie)
	}
	if f.startCount() != 1 || second.current == nil || second.current.PID != pid {
		t.Fatalf("adopt started %d Xvfb, current %+v; want 1 start and pid %d", f.startCount(), second.current, pid)
	}
	if after := readFileAndModTime(t, cookie); after != before {
		t.Fatal("adopting rewrote the cookie file")
	}
}

func TestWorkerDisplayDoesNotAdoptOtherProcesses(t *testing.T) {
	t.Parallel()
	t.Run("live process that is not Xvfb", func(t *testing.T) {
		t.Parallel()
		f := newFakeXvfb(t)
		dataDir := t.TempDir()
		writeStateFile(t, dataDir, workerXvfb{Display: 90, PID: os.Getpid()})
		display, _, err := New(f.options(dataDir)).WorkerDisplay(context.Background())
		if err != nil || display != ":90" || f.startCount() != 1 {
			t.Fatalf("WorkerDisplay = %q, %v with %d starts; want a new Xvfb on :90", display, err, f.startCount())
		}
	})
	t.Run("dead pid", func(t *testing.T) {
		t.Parallel()
		f := newFakeXvfb(t)
		dataDir := t.TempDir()
		writeStateFile(t, dataDir, workerXvfb{Display: 90, PID: deadPID(t)})
		display, _, err := New(f.options(dataDir)).WorkerDisplay(context.Background())
		if err != nil || display != ":90" || f.startCount() != 1 {
			t.Fatalf("WorkerDisplay = %q, %v with %d starts; want a new Xvfb on :90", display, err, f.startCount())
		}
	})
	t.Run("Xvfb with another cookie", func(t *testing.T) {
		t.Parallel()
		f := newFakeXvfb(t)
		other := New(f.options(t.TempDir()))
		if _, _, err := other.WorkerDisplay(context.Background()); err != nil {
			t.Fatalf("other WorkerDisplay: %v", err)
		}
		otherPID := f.lastPID(t)
		dataDir := t.TempDir()
		writeStateFile(t, dataDir, workerXvfb{Display: 90, PID: otherPID})
		s := New(f.options(dataDir))
		display, _, err := s.WorkerDisplay(context.Background())
		// :90 은 다른 Xvfb 가 살아서 잠갔으니 다음 번호로 새로 띄운다.
		if err != nil || display != ":91" || f.startCount() != 2 || s.current.PID == otherPID {
			t.Fatalf("WorkerDisplay = %q, %v with %d starts, current %+v; want a new Xvfb on :91",
				display, err, f.startCount(), s.current)
		}
	})
}

func TestWorkerDisplayRestartsDeadXvfbOnSameDisplay(t *testing.T) {
	t.Parallel()
	for _, adopted := range []bool{false, true} {
		t.Run(fmt.Sprintf("adopted=%v", adopted), func(t *testing.T) {
			t.Parallel()
			f := newFakeXvfb(t)
			dataDir := t.TempDir()
			s := New(f.options(dataDir))
			display, cookie, err := s.WorkerDisplay(context.Background())
			if err != nil {
				t.Fatalf("WorkerDisplay: %v", err)
			}
			if adopted {
				s = New(f.options(dataDir))
				if _, _, err := s.WorkerDisplay(context.Background()); err != nil || f.startCount() != 1 {
					t.Fatalf("adopt: %v with %d starts", err, f.startCount())
				}
			}
			oldPID := f.lastPID(t)
			oldCookie, _ := os.ReadFile(cookie)

			// SIGKILL 이라 가짜가 쓴 잠금(죽은 pid)이 남는다.
			if err := syscall.Kill(oldPID, syscall.SIGKILL); err != nil {
				t.Fatalf("kill: %v", err)
			}
			waitGone(t, s, oldPID)

			again, _, err := s.WorkerDisplay(context.Background())
			if err != nil || again != display {
				t.Fatalf("WorkerDisplay after the Xvfb died = %q, %v; want %q", again, err, display)
			}
			newPID := f.lastPID(t)
			if f.startCount() != 2 || newPID == oldPID {
				t.Fatalf("restart: %d starts, pid %d -> %d", f.startCount(), oldPID, newPID)
			}
			if st := readStateFile(t, dataDir); st.PID != newPID {
				t.Fatalf("state.json = %+v, want pid %d", st, newPID)
			}
			if newCookie, _ := os.ReadFile(cookie); bytes.Equal(newCookie, oldCookie) {
				t.Fatal("a new Xvfb must get a new cookie")
			}
			logData, _ := os.ReadFile(filepath.Join(dataDir, "lado", "worker-display", "xvfb.log"))
			if strings.Contains(string(logData), fmt.Sprintf("pid=%d ", oldPID)) ||
				!strings.Contains(string(logData), fmt.Sprintf("pid=%d ", newPID)) {
				t.Fatalf("xvfb.log = %q, want only the new Xvfb's output", logData)
			}
		})
	}
}

func TestWorkerDisplayWithoutXvfbIsUnavailable(t *testing.T) {
	t.Parallel()
	t.Run("LookPath fails", func(t *testing.T) {
		t.Parallel()
		f := newFakeXvfb(t)
		opts := f.options(t.TempDir())
		opts.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
		_, _, err := New(opts).WorkerDisplay(context.Background())
		if !errors.Is(err, ErrXvfbUnavailable) || f.startCount() != 0 {
			t.Fatalf("WorkerDisplay error = %v with %d starts; want ErrXvfbUnavailable and no start", err, f.startCount())
		}
	})
	t.Run("missing executable", func(t *testing.T) {
		t.Parallel()
		opts := Options{DataDir: t.TempDir(), XvfbPath: filepath.Join(t.TempDir(), "Xvfb")}
		_, _, err := New(opts).WorkerDisplay(context.Background())
		if !errors.Is(err, ErrXvfbUnavailable) {
			t.Fatalf("WorkerDisplay error = %v, want ErrXvfbUnavailable", err)
		}
	})
}

func TestWorkerDisplayStartFailuresLeaveNoXvfb(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mode    string
		timeout time.Duration
		want    []string
	}{
		{mode: fakeModeHang, timeout: 300 * time.Millisecond, want: []string{"no display reported within 300ms", "fake Xvfb pid="}},
		{mode: fakeModeExit, timeout: 5 * time.Second, want: []string{"exited before reporting its display", "Fatal server error: fake failure"}},
		{mode: fakeModeWrong, timeout: 5 * time.Second, want: []string{"reported display :7 instead of :90"}},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := newFakeXvfb(t)
			f.setMode(tc.mode)
			dataDir := t.TempDir()
			opts := f.options(dataDir)
			opts.ReadyTimeout = tc.timeout
			s := New(opts)
			_, _, err := s.WorkerDisplay(context.Background())
			if err == nil {
				t.Fatal("WorkerDisplay succeeded, want an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
			if pid := f.lastPID(t); !procGone(pid) {
				t.Errorf("the failed Xvfb (pid %d) is still there", pid)
			}
			if _, err := os.Stat(filepath.Join(dataDir, "lado", "worker-display", "state.json")); !os.IsNotExist(err) {
				t.Errorf("state.json after a failed start: %v", err)
			}

			// 다음 호출은 다시 띄운다.
			f.setMode(fakeModeOK)
			if display, _, err := s.WorkerDisplay(context.Background()); err != nil || display != ":90" {
				t.Fatalf("WorkerDisplay after the failure = %q, %v", display, err)
			}
		})
	}
}

func TestWorkerDisplayConcurrentCallsStartOnce(t *testing.T) {
	t.Parallel()
	f := newFakeXvfb(t)
	s := New(f.options(t.TempDir()))
	const callers = 10
	var wg sync.WaitGroup
	displays := make([]string, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Go(func() {
			displays[i], _, errs[i] = s.WorkerDisplay(context.Background())
		})
	}
	wg.Wait()
	for i := range callers {
		if errs[i] != nil || displays[i] != ":90" {
			t.Fatalf("caller %d: %q, %v", i, displays[i], errs[i])
		}
	}
	if f.startCount() != 1 {
		t.Fatalf("%d concurrent calls started %d Xvfb, want 1", callers, f.startCount())
	}
}

func TestWorkerDisplayInputErrors(t *testing.T) {
	t.Parallel()
	f := newFakeXvfb(t)
	if _, _, err := New(f.options("")).WorkerDisplay(context.Background()); err == nil {
		t.Error("WorkerDisplay with an empty DataDir succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := New(f.options(t.TempDir())).WorkerDisplay(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("WorkerDisplay with a canceled ctx = %v, want context.Canceled", err)
	}
	if f.startCount() != 0 {
		t.Errorf("%d Xvfb started, want 0", f.startCount())
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %o, want %o", path, got, want)
	}
}

type fileSnapshot struct {
	data    string
	modTime time.Time
}

func readFileAndModTime(t *testing.T, path string) fileSnapshot {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return fileSnapshot{data: string(data), modTime: info.ModTime()}
}

// sessionID 는 /proc/<pid>/stat 의 session 칸이다.
func sessionID(t *testing.T, pid int) int {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatalf("read stat: %v", err)
	}
	rest := string(data[bytes.LastIndexByte(data, ')')+1:])
	fields := strings.Fields(rest) // state ppid pgrp session ...
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		t.Fatalf("parse session from %q: %v", data, err)
	}
	return sid
}
