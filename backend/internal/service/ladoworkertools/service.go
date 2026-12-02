// Package ladoworkertools 는 LADO 워커 도구 설정(#67)을 맡는다: LADO 가
// 시작하는 Claude Code 워커가 엄격 MCP 모드로 시작하는지와, 그때 받는 MCP
// 서버의 허용 목록.
//
// 설정은 데이터베이스 열이 아니라 <DataDir>/lado/worker-tools.json 파일에 있어
// LADO 마이그레이션이 필요 없다(ladochrome 과 같은 꼴). 넓히는 변경(이름 더하기,
// 줄이기 끄기)은 데스크톱 확인 증명이 있어야 한다. 이 기계의 에이전트는 누구나
// /api/v1/lado 를 부를 수 있어, 그렇지 않으면 워커가 제 도구를 스스로 넓힌다.
package ladoworkertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopresence"
)

// AuditAction 은 설정 변경마다 남는 감사 이벤트의 action 이다.
const AuditAction = "lado.worker_tools.changed"

// trimOffSubject 는 줄이기를 끄는 변경을 증명 subject 에 적는 이름이다.
const trimOffSubject = "trim_off"

// Store 는 서비스가 데이터베이스에서 쓰는 것이다.
type Store interface {
	RecordLadoWorkerToolsChange(ctx context.Context, proof *domain.LadoPresenceProof, event domain.LadoAuditEvent) error
}

// Presence 는 요청의 데스크톱 확인 증명을 action 과 subject 로 검증한다.
// 서비스는 넓히는 변경에서만 부른다.
type Presence = func(action, subject string) (domain.LadoPresenceProof, error)

// Options 로 Service 를 만든다.
type Options struct {
	// DataDir 는 AO 의 데이터 폴더다. 설정 파일은 <DataDir>/lado/worker-tools.json 이다.
	DataDir string
	Store   Store
	Log     *slog.Logger
	Now     func() time.Time
}

// Service 는 설정을 읽고 바꾼다.
type Service struct {
	path  string
	store Store
	log   *slog.Logger
	now   func() time.Time

	// mu 는 변경을 한 줄로 세워, 증명이 필요한지의 판단과 쓰기가 같은 지금 값을
	// 보게 한다. 겨루는 두 요청이 함께 확인을 건너뛰지 못한다.
	mu sync.Mutex
}

// New 는 Service 를 돌려준다.
func New(opts Options) *Service {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		path:  filepath.Join(opts.DataDir, "lado", "worker-tools.json"),
		store: opts.Store,
		log:   log,
		now:   now,
	}
}

// Path 는 설정 파일의 경로다.
func (s *Service) Path() string { return s.path }

// Settings 는 지금 설정을 돌려준다. MCPServers 는 nil 이 아닌 새 슬라이스다.
// 파일이 없으면 기본값이고, 깨졌거나 읽을 수 없으면 가장 좁은 값이다. 오류를
// 내지 않으므로 설정 파일이 세션 시작을 막지 않는다.
func (s *Service) Settings(context.Context) (domain.LadoWorkerToolsSettings, error) {
	return s.read(), nil
}

// narrowest 는 깨진 파일 대신 쓰는 값이다: 줄이기 켬, 허용 서버 없음. 깨진 파일이
// 넓은 기본값으로 돌아가 확인 없이 넓어지는 일을 막는다.
func narrowest() domain.LadoWorkerToolsSettings {
	return domain.LadoWorkerToolsSettings{Trim: true, MCPServers: []string{}}
}

func (s *Service) read() domain.LadoWorkerToolsSettings {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.DefaultLadoWorkerToolsSettings()
	}
	if err != nil {
		s.log.Error("lado worker tools: read settings; using trim on with no MCP servers", "path", s.path, "error", err)
		return narrowest()
	}
	var file struct {
		Trim       *bool     `json:"trim"`
		MCPServers *[]string `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil || file.Trim == nil || file.MCPServers == nil {
		s.log.Error("lado worker tools: settings file is damaged; using trim on with no MCP servers", "path", s.path, "error", err)
		return narrowest()
	}
	settings := domain.LadoWorkerToolsSettings{Trim: *file.Trim, MCPServers: cloneServers(*file.MCPServers)}
	if err := settings.Validate(); err != nil {
		s.log.Error("lado worker tools: settings file is invalid; using trim on with no MCP servers", "path", s.path, "error", err)
		return narrowest()
	}
	return settings
}

// SetSettings 는 설정을 바꾼다. 검증에 걸리면 400 LADO_WORKER_TOOLS_INVALID 다.
// 넓히는 변경은 먼저 증명을 받고, 거절되면 아무것도 쓰지 않는다. 증명(있을 때)과
// 감사 이벤트를 남긴 뒤 파일을 쓴다. 이미 쓴 증명은 ladopresence.Replayed() 다.
func (s *Service) SetSettings(ctx context.Context, next domain.LadoWorkerToolsSettings, presence Presence) (domain.LadoWorkerToolsSettings, error) {
	next = domain.LadoWorkerToolsSettings{Trim: next.Trim, MCPServers: cloneServers(next.MCPServers)}
	if err := next.Validate(); err != nil {
		return domain.LadoWorkerToolsSettings{}, apierr.Invalid("LADO_WORKER_TOOLS_INVALID", err.Error(), nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.read()
	if current.Trim == next.Trim && slices.Equal(current.MCPServers, next.MCPServers) {
		return current, nil
	}
	proof, err := s.widenProof(current, next, presence)
	if err != nil {
		return current, err
	}
	if err := s.record(ctx, current, next, proof); err != nil {
		return current, err
	}
	if err := s.write(next); err != nil {
		s.log.Error("lado worker tools: write settings", "path", s.path, "error", err)
		return current, apierr.Internal("LADO_WORKER_TOOLS_SAVE_FAILED", "Failed to save the LADO worker tools setting")
	}
	return domain.LadoWorkerToolsSettings{Trim: next.Trim, MCPServers: cloneServers(next.MCPServers)}, nil
}

// widenProof 는 넓히는 변경이면 증명을 받아 돌려주고, 좁히는 변경이면 nil 이다.
func (s *Service) widenProof(current, next domain.LadoWorkerToolsSettings, presence Presence) (*domain.LadoPresenceProof, error) {
	added, trimOff := current.Widening(next)
	if len(added) == 0 && !trimOff {
		return nil, nil
	}
	if presence == nil {
		return nil, apierr.Forbidden("LADO_PRESENCE_REQUIRED",
			"Add MCP servers for LADO workers, or turn trimming off, in the AO desktop app. It asks you to confirm.")
	}
	subject := slices.Clone(added)
	if trimOff {
		subject = append(subject, trimOffSubject)
	}
	got, err := presence(domain.LadoPresenceWorkerToolsWiden, strings.Join(subject, ","))
	if err != nil {
		return nil, err
	}
	return &got, nil
}

// record 는 증명과 감사 이벤트를 한 트랜잭션으로 남긴다.
func (s *Service) record(ctx context.Context, current, next domain.LadoWorkerToolsSettings, proof *domain.LadoPresenceProof) error {
	actor := "api"
	payload := map[string]any{"from": current, "to": next}
	if proof != nil {
		actor = proof.Actor()
		payload["proof"] = proof.Nonce
		payload["dev"] = proof.Dev
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return apierr.InternalCause("LADO_WORKER_TOOLS_SAVE_FAILED", "Failed to record the LADO worker tools change", err)
	}
	err = s.store.RecordLadoWorkerToolsChange(ctx, proof, domain.LadoAuditEvent{
		At:          s.now().UTC(),
		Actor:       actor,
		Action:      AuditAction,
		SubjectKind: "daemon",
		SubjectID:   "worker_tools",
		Payload:     encoded,
	})
	if errors.Is(err, domain.ErrLadoPresenceReplayed) {
		return ladopresence.Replayed()
	}
	if err != nil {
		s.log.Error("lado worker tools: record change", "error", err)
		return apierr.Internal("LADO_WORKER_TOOLS_SAVE_FAILED", "Failed to record the LADO worker tools change")
	}
	return nil
}

// write 는 임시 파일과 rename 으로 파일을 바꿔, 중간에 죽어도 옛 값이나 새 값 중
// 하나가 남게 한다. os.CreateTemp 가 파일을 0600 으로 만든다.
func (s *Service) write(settings domain.LadoWorkerToolsSettings) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create settings folder: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".worker-tools-*.json")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(append(data, '\n'))
	if err := errors.Join(writeErr, tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write temporary settings file: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("replace settings file: %w", err)
	}
	return nil
}

// cloneServers 는 nil 이 아닌 새 슬라이스를 돌려준다. JSON 으로 쓸 때 null 이
// 아니라 [] 가 되고, 부른 쪽의 슬라이스를 서비스가 붙잡지 않는다.
func cloneServers(servers []string) []string {
	return append(make([]string, 0, len(servers)), servers...)
}
