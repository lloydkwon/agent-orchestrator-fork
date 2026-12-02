package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodisplay"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladompx"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

// ladoDisplaySink 는 세션 관리자 대신 워커 화면 훅을 받아 둔다.
type ladoDisplaySink struct {
	calls   int
	display sessionmanager.LadoWorkerDisplay
}

func (s *ladoDisplaySink) SetLadoWorkerDisplay(d sessionmanager.LadoWorkerDisplay) {
	s.calls++
	s.display = d
}

// mapEnv 는 getenv 대역이다.
func mapEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// 워커 화면 훅과 MPX 정리기는 데몬 env 가 Linux X11 일 때만 함께 생긴다.
// macOS·Windows, Wayland, 화면 없는 데몬에서는 둘 다 없다.
func TestWireLadoWorkerDisplayOnlyOnLinuxX11(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		env   map[string]string
		wired bool
	}{
		{name: "linux X11", goos: "linux", env: map[string]string{"DISPLAY": ":1", "XAUTHORITY": "/run/user/1000/gdm/Xauthority"}, wired: true},
		{name: "linux X11 without XAUTHORITY", goos: "linux", env: map[string]string{"DISPLAY": ":0"}, wired: true},
		{name: "darwin with DISPLAY", goos: "darwin", env: map[string]string{"DISPLAY": ":1"}},
		{name: "windows with DISPLAY", goos: "windows", env: map[string]string{"DISPLAY": ":1"}},
		{name: "linux Wayland", goos: "linux", env: map[string]string{"DISPLAY": ":0", "WAYLAND_DISPLAY": "wayland-0"}},
		{name: "linux Wayland without Xwayland", goos: "linux", env: map[string]string{"WAYLAND_DISPLAY": "wayland-0"}},
		{name: "linux without a display", goos: "linux", env: map[string]string{}},
		{name: "linux blank DISPLAY", goos: "linux", env: map[string]string{"DISPLAY": "  "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &ladoDisplaySink{}
			cfg := config.Config{DataDir: t.TempDir()}
			sweeper := wireLadoWorkerDisplay(cfg, sink, mapEnv(tc.env), tc.goos, slog.New(slog.DiscardHandler))
			if !tc.wired {
				if sink.calls != 0 || sweeper != nil {
					t.Fatalf("display hook calls %d, sweeper %v; want neither", sink.calls, sweeper)
				}
				return
			}
			if sink.calls != 1 || sweeper == nil {
				t.Fatalf("display hook calls %d, sweeper %v; want both", sink.calls, sweeper)
			}
			if svc, ok := sink.display.(*ladodisplay.Service); !ok || svc == nil {
				t.Fatalf("display hook got %T, want a *ladodisplay.Service", sink.display)
			}
		})
	}
}

// 세션 관리자가 아닌 값(훅이 없는 대역, nil)을 받아도 정리기는 생기고 멈추지 않는다.
func TestWireLadoWorkerDisplayWithoutTheSessionHook(t *testing.T) {
	for _, sessions := range []any{nil, struct{}{}} {
		sweeper := wireLadoWorkerDisplay(config.Config{DataDir: t.TempDir()}, sessions, mapEnv(map[string]string{"DISPLAY": ":1"}), "linux", slog.New(slog.DiscardHandler))
		if sweeper == nil {
			t.Fatalf("sessions %T: no sweeper on linux X11", sessions)
		}
	}
}

// 정리 루프는 주기마다 Sweep 을 부르고, 실패해도 이어 가며 Warn 을 남기고,
// ctx 가 끝나면 멈춰 채널을 닫는다.
func TestStartLadoMPXSweepRunsUntilTheContextEnds(t *testing.T) {
	var runs atomic.Int32
	called := make(chan struct{}, 16)
	sweeper := ladompx.New(ladompx.Options{
		Display:  ":1",
		Log:      slog.New(slog.DiscardHandler),
		LookPath: func(string) (string, error) { return "/usr/bin/xinput", nil },
		Run: func(context.Context, []string, string, ...string) ([]byte, error) {
			runs.Add(1)
			select {
			case called <- struct{}{}:
			default:
			}
			return nil, errors.New("xinput: unable to connect to X server")
		},
	})
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := startLadoMPXSweep(ctx, sweeper, time.Millisecond, log)
	for range 2 {
		select {
		case <-called:
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatalf("the sweep loop ran %d times in 10s, want at least 2", runs.Load())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep loop did not stop after its context ended")
	}
	after := runs.Load()
	time.Sleep(20 * time.Millisecond)
	if got := runs.Load(); got != after {
		t.Fatalf("the sweep loop ran %d more times after it stopped", got-after)
	}
	if !strings.Contains(logs.String(), "LADO CUA MPX sweep failed") || !strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("no Warn line for the failed sweep:\n%s", logs.String())
	}
}

// 정리기가 없으면(Linux X11 이 아님) 루프는 돌지 않고 채널은 이미 닫혀 있다.
func TestStartLadoMPXSweepWithoutASweeper(t *testing.T) {
	select {
	case <-startLadoMPXSweep(context.Background(), nil, time.Millisecond, slog.New(slog.DiscardHandler)):
	default:
		t.Fatal("the channel of a nil sweeper is not closed")
	}
}
