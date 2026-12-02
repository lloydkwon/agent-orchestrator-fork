package sessionmanager

// LADO fork (#72): LADO 가 시작하는 워커는 사람이 쓰는 X 화면이 아니라 LADO 가
// 띄운 가상 X 화면(Xvfb)에서 화면 시험을 한다. 워커의 셸·시험 앱과 Claude Code
// 가 stdio 로 띄우는 cua-driver 는 시작 env 의 DISPLAY 를 따르므로, 그 env 에
// 워커 화면의 DISPLAY·XAUTHORITY 를 넣으면 cua-driver 가 만드는 MPX 입력 장치도
// 워커 화면에 생기고 사람 화면의 키 입력은 그대로다.
//
// 화면 소스(SetLadoWorkerDisplay)는 데몬 배선이 Linux X11 일 때만 둔다. 세션 env
// 맵에는 데몬의 DISPLAY 가 없고 런타임이 os.Environ() 과 합칠 때 들어가므로,
// X11 여부는 이 훅이 아니라 배선이 데몬 env 로 정한다. 소스가 있으면 LADO
// 워커마다 무조건 적용한다(프로젝트 env 의 DISPLAY 도 덮는다).
//
// 같은 까닭으로 소스가 있을 때 LADO 워커에게는 AO 의 computer-use 도구와 그
// 지시문 절을 주지 않는다. 그 도구는 데몬이 데몬 env(사람 화면)로 cua-driver
// 를 부르므로 워커 화면 격리를 우회한다.

import (
	"context"
	"maps"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// ladoDisplayEnv·ladoXAuthorityEnv 는 X 클라이언트가 붙을 화면과 그 화면의
// 인증 쿠키 파일을 고르는 변수다.
const (
	ladoDisplayEnv    = "DISPLAY"
	ladoXAuthorityEnv = "XAUTHORITY"
)

// LadoWorkerDisplay 는 LADO 워커가 쓸 가상 X 화면을 돌려준다. 처음 부를 때
// 화면을 띄울 수 있고, 띄우지 못하면 오류다.
type LadoWorkerDisplay interface {
	WorkerDisplay(ctx context.Context) (display, xauthority string, err error)
}

// SetLadoWorkerDisplay 는 LADO 워커 화면의 소스를 둔다. 데몬이 무엇이든
// 시작하기 전에 부른다. nil 이면 기준 동작 그대로다.
func (m *Manager) SetLadoWorkerDisplay(display LadoWorkerDisplay) {
	m.ladoWorkerDisplay = display
}

// applyLadoWorkerDisplay 는 rec 가 LADO 워커이면 시작 env 의 DISPLAY·XAUTHORITY
// 를 워커 화면으로 둔다. 화면을 얻지 못하면 DISPLAY 를 빈 값으로 덮는다: 키를
// 지우면 런타임이 데몬 env 와 합칠 때 사람 화면이 되살아난다. 워커는 화면 없이
// 일을 이어 가고, 화면 시험만 하지 못한다.
func (m *Manager) applyLadoWorkerDisplay(ctx context.Context, rec domain.SessionRecord, env map[string]string) {
	if m.ladoWorkerDisplay == nil || env == nil || !domain.IsLadoWorkerClientRequestID(rec.ClientRequestID) {
		return
	}
	display, xauthority, err := m.ladoWorkerDisplay.WorkerDisplay(ctx)
	if err != nil {
		setProtectedEnv(env, ladoDisplayEnv, "", envKeysCaseInsensitive)
		m.logger.Warn("LADO could not give a worker its own X display; it starts with no display",
			"sessionID", rec.ID, "err", err)
		return
	}
	setProtectedEnv(env, ladoDisplayEnv, display, envKeysCaseInsensitive)
	setProtectedEnv(env, ladoXAuthorityEnv, xauthority, envKeysCaseInsensitive)
}

// applyLadoWorkerDisplayFor 는 세션 id 로 기록을 읽어 applyLadoWorkerDisplay 를
// 한다. 기록 없이 시작하는 자리(Codex 시작)가 쓴다. 기록을 읽지 못하면 env 를
// 건드리지 않고 Warn 을 남긴다.
func (m *Manager) applyLadoWorkerDisplayFor(ctx context.Context, id domain.SessionID, env map[string]string) {
	if m.ladoWorkerDisplay == nil || env == nil {
		return
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		m.logger.Warn("LADO could not read a session to give it the worker display; it starts with the environment it has",
			"sessionID", id, "err", err)
		return
	}
	m.applyLadoWorkerDisplay(ctx, rec, env)
}

// ladoWithholdsComputerUse 는 rec 에게 AO 의 computer-use 를 주지 않을지다.
// 워커 화면 소스가 있고 rec 가 LADO 워커일 때만 true 다.
func (m *Manager) ladoWithholdsComputerUse(rec domain.SessionRecord) bool {
	return m.ladoWorkerDisplay != nil && domain.IsLadoWorkerClientRequestID(rec.ClientRequestID)
}

// ladoWithholdsComputerUseFor 는 세션 id 로 기록을 읽어 ladoWithholdsComputerUse
// 를 판단한다. 기록을 읽지 못하면 false, 곧 지금대로다.
func (m *Manager) ladoWithholdsComputerUseFor(ctx context.Context, id domain.SessionID) bool {
	if m.ladoWorkerDisplay == nil || id == "" {
		return false
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		return false
	}
	return m.ladoWithholdsComputerUse(rec)
}

// withoutAOComputerUse 는 servers 에서 이름이 ao 인 서버의 env 를 새 맵으로
// 복사해 computer-use 변수를 뺀다. 받은 슬라이스와 맵은 바꾸지 않는다.
func withoutAOComputerUse(servers []ports.ChatMCPServerConfig) []ports.ChatMCPServerConfig {
	out := make([]ports.ChatMCPServerConfig, 0, len(servers))
	for _, server := range servers {
		if server.Name == "ao" {
			env := maps.Clone(server.Env)
			delete(env, config.EnvComputerUse)
			server.Env = env
		}
		out = append(out, server)
	}
	return out
}
