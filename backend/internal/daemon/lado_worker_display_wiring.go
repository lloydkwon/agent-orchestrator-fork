package daemon

// LADO fork (#72): LADO 워커의 가상 X 화면과 사람 화면의 cua-driver MPX 정리.
// Linux X11 에서 LADO 가 시작하는 워커는 데몬이 띄운 Xvfb 화면을 DISPLAY 로 받고
// (세션 관리자 훅, ladodisplay), 데몬은 1분마다 사람 화면에 남은 «CUA» MPX 마스터
// 묶음을 보고 사람 화면을 쓸 수 있는 cua-driver 가 하나도 없을 때만 지운다
// (ladompx). macOS·Windows, Wayland, 화면 없는 데몬에서는 둘 다 두지 않는다.

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodisplay"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladompx"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

// 세션 관리자의 화면 훅과 화면 서비스는 서로 다른 파트가 썼다. 시그니처가
// 어긋나면 배선이 조용히 빠지지 않게 컴파일 때 맞춘다.
var _ sessionmanager.LadoWorkerDisplay = (*ladodisplay.Service)(nil)

// ladoMPXSweepInterval 은 사람 화면의 «CUA» MPX 묶음을 보는 주기다.
const ladoMPXSweepInterval = time.Minute

// ladoWorkerDisplaySessions 는 세션 관리자의 워커 화면 훅이다. 세션 관리자의
// 시험 대역은 이것을 갖지 않아도 된다.
type ladoWorkerDisplaySessions interface {
	SetLadoWorkerDisplay(sessionmanager.LadoWorkerDisplay)
}

// ladoHumanX11Display 는 데몬 env 가 Linux X11 의 사람 화면을 가리키면 그
// DISPLAY 값과 true 를, 아니면 둘 다 두지 않는 까닭을 돌려준다. 세션 env 맵에는
// 데몬의 DISPLAY 가 없으므로 판정은 데몬 env 로 한다.
func ladoHumanX11Display(getenv func(string) string, goos string) (display, reason string) {
	if goos != "linux" {
		return "", "not linux"
	}
	if strings.TrimSpace(getenv("WAYLAND_DISPLAY")) != "" {
		return "", "the daemon runs in a Wayland session"
	}
	display = strings.TrimSpace(getenv("DISPLAY"))
	if display == "" {
		return "", "the daemon has no DISPLAY"
	}
	return display, ""
}

// wireLadoWorkerDisplay 는 데몬 env 가 Linux X11 일 때만 워커 화면 서비스를
// 세션 관리자 훅으로 두고, 사람 화면(그 DISPLAY·XAUTHORITY)의 MPX 정리기를
// 돌려준다. 아니면 둘 다 두지 않고 nil 이다. Xvfb 는 LADO 워커가 처음 시작할
// 때 띄운다.
func wireLadoWorkerDisplay(cfg config.Config, sessions any, getenv func(string) string, goos string, log *slog.Logger) *ladompx.Sweeper {
	display, reason := ladoHumanX11Display(getenv, goos)
	if display == "" {
		if goos == "linux" {
			log.Info("LADO workers use the daemon's display environment; no worker X display and no CUA MPX sweep",
				"reason", reason)
		}
		return nil
	}
	if hook, ok := sessions.(ladoWorkerDisplaySessions); ok {
		hook.SetLadoWorkerDisplay(ladodisplay.New(ladodisplay.Options{DataDir: cfg.DataDir, Log: log}))
	}
	log.Info("LADO workers get their own X display; the human display is swept for CUA MPX masters",
		"humanDisplay", display)
	return ladompx.New(ladompx.Options{Display: display, XAuthority: strings.TrimSpace(getenv("XAUTHORITY")), Log: log})
}

// startLadoMPXSweep 는 interval 마다 sweeper 로 사람 화면을 한 번 보는 루프를
// 시작하고, ctx 가 끝나 루프가 멈추면 닫히는 채널을 돌려준다. sweeper 가 nil
// 이면 이미 닫힌 채널이다.
func startLadoMPXSweep(ctx context.Context, sweeper *ladompx.Sweeper, interval time.Duration, log *slog.Logger) <-chan struct{} {
	done := make(chan struct{})
	if sweeper == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := sweeper.Sweep(ctx); err != nil && ctx.Err() == nil {
					log.Warn("LADO CUA MPX sweep failed", "err", err)
				}
			}
		}
	}()
	return done
}
