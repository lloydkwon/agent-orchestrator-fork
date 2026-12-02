package ladoworkertools_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoworkertools"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// toolsStore 는 증명과 감사 이벤트를 진짜 저장소에 넣고, 남긴 이벤트를 따로 기억한다.
// failWith 가 있으면 기록이 그 오류로 실패한다.
type toolsStore struct {
	*sqlite.Store
	mu       sync.Mutex
	events   []domain.LadoAuditEvent
	failWith error
}

func (s *toolsStore) RecordLadoWorkerToolsChange(ctx context.Context, proof *domain.LadoPresenceProof, event domain.LadoAuditEvent) error {
	if s.failWith != nil {
		return s.failWith
	}
	if err := s.Store.RecordLadoWorkerToolsChange(ctx, proof, event); err != nil {
		return err
	}
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	return nil
}

func (s *toolsStore) auditCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

func (s *toolsStore) lastPayload(t *testing.T) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == 0 {
		t.Fatal("no audit events")
	}
	var payload map[string]any
	if err := json.Unmarshal(s.events[len(s.events)-1].Payload, &payload); err != nil {
		t.Fatalf("decode audit payload: %v", err)
	}
	return payload
}

var toolsNow = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

type fixture struct {
	svc     *ladoworkertools.Service
	store   *toolsStore
	dataDir string
	logs    *bytes.Buffer
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dataDir := t.TempDir()
	st := &toolsStore{Store: sqlitetest.MustOpenAt(t, t.TempDir())}
	logs := &bytes.Buffer{}
	svc := ladoworkertools.New(ladoworkertools.Options{
		DataDir: dataDir, Store: st,
		Log: slog.New(slog.NewTextHandler(logs, nil)),
		Now: func() time.Time { return toolsNow },
	})
	return fixture{svc: svc, store: st, dataDir: dataDir, logs: logs}
}

func (f fixture) path() string { return filepath.Join(f.dataDir, "lado", "worker-tools.json") }

func (f fixture) writeFile(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.path(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func proofFor(nonce string) ladoworkertools.Presence {
	return func(action, subject string) (domain.LadoPresenceProof, error) {
		return domain.LadoPresenceProof{
			Nonce: nonce, Action: action, SubjectID: subject,
			ExpiresAt: toolsNow.Add(time.Minute), UsedAt: toolsNow,
		}, nil
	}
}

func refusePresence(called *int) ladoworkertools.Presence {
	return func(string, string) (domain.LadoPresenceProof, error) {
		*called++
		return domain.LadoPresenceProof{}, apierr.Forbidden("LADO_PRESENCE_REQUIRED", "confirm in the app")
	}
}

func settings(trim bool, servers ...string) domain.LadoWorkerToolsSettings {
	if servers == nil {
		servers = []string{}
	}
	return domain.LadoWorkerToolsSettings{Trim: trim, MCPServers: servers}
}

func same(a, b domain.LadoWorkerToolsSettings) bool {
	return a.Trim == b.Trim && slices.Equal(a.MCPServers, b.MCPServers)
}

func mustSettings(t *testing.T, svc *ladoworkertools.Service) domain.LadoWorkerToolsSettings {
	t.Helper()
	got, err := svc.Settings(context.Background())
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}
	if got.MCPServers == nil {
		t.Fatalf("Settings returned a nil MCPServers: %+v", got)
	}
	return got
}

func wantAPIError(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestSettingsDefaultWithoutAFile(t *testing.T) {
	f := newFixture(t)
	if got := mustSettings(t, f.svc); !same(got, domain.DefaultLadoWorkerToolsSettings()) {
		t.Fatalf("settings without a file = %+v, want the defaults", got)
	}
}

// 깨진 파일·검증에 걸리는 파일·읽을 수 없는 파일은 넓은 기본값이 아니라 가장
// 좁은 값(줄이기 켬, 빈 목록)이 되고 오류 로그를 남긴다.
func TestSettingsNarrowestWhenTheFileIsDamaged(t *testing.T) {
	for _, body := range []string{
		"{not json",
		`{"trim":false}`,
		`{"mcpServers":["atuin"]}`,
		`{"trim":false,"mcpServers":null}`,
		`{"trim":false,"mcpServers":"atuin"}`,
		`{"trim":false,"mcpServers":["ao"]}`,
		`{"trim":false,"mcpServers":["cua driver"]}`,
		`{"trim":false,"mcpServers":["atuin","Atuin"]}`,
	} {
		t.Run(body, func(t *testing.T) {
			f := newFixture(t)
			f.writeFile(t, body)
			if got := mustSettings(t, f.svc); !same(got, settings(true)) {
				t.Fatalf("damaged %q settings = %+v, want trim on and no servers", body, got)
			}
			if !strings.Contains(f.logs.String(), "level=ERROR") {
				t.Fatalf("damaged file logged no error: %s", f.logs.String())
			}
		})
	}

	t.Run("unreadable", func(t *testing.T) {
		f := newFixture(t)
		if err := os.MkdirAll(f.path(), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := mustSettings(t, f.svc); !same(got, settings(true)) {
			t.Fatalf("unreadable settings = %+v, want trim on and no servers", got)
		}
		if !strings.Contains(f.logs.String(), "level=ERROR") {
			t.Fatalf("unreadable file logged no error: %s", f.logs.String())
		}
	})
}

func TestSettingsReadsAnEmptyListAsEmpty(t *testing.T) {
	f := newFixture(t)
	f.writeFile(t, `{"trim":true,"mcpServers":[]}`)
	if got := mustSettings(t, f.svc); !same(got, settings(true)) {
		t.Fatalf("settings = %+v", got)
	}
	if f.logs.Len() != 0 {
		t.Fatalf("a valid file logged: %s", f.logs.String())
	}
}

// 이름을 빼는 것은 증명 없이 되고, 0600 파일로 남아 새 서비스도 읽는다.
func TestRemovingNeedsNoPresenceAndPersistsPrivately(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	called := 0
	next := settings(true, "atuin", "cua-driver")
	got, err := f.svc.SetSettings(ctx, next, refusePresence(&called))
	if err != nil || !same(got, next) {
		t.Fatalf("remove = %+v, %v", got, err)
	}
	if called != 0 {
		t.Fatalf("removing asked for presence %d times", called)
	}
	info, err := os.Stat(f.path())
	if err != nil {
		t.Fatalf("stat settings file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file mode = %v, want 0600", info.Mode().Perm())
	}
	if dir, err := os.Stat(filepath.Dir(f.path())); err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("settings folder = %v, %v; want 0700", dir, err)
	}
	reloaded := ladoworkertools.New(ladoworkertools.Options{DataDir: f.dataDir, Store: f.store})
	if got := mustSettings(t, reloaded); !same(got, next) {
		t.Fatalf("reloaded settings = %+v, want %+v", got, next)
	}
	if f.store.auditCount() != 1 || f.store.events[0].Action != ladoworkertools.AuditAction ||
		f.store.events[0].Actor != "api" || f.store.events[0].SubjectID != "worker_tools" {
		t.Fatalf("audit events = %+v", f.store.events)
	}
	payload := f.store.lastPayload(t)
	if _, ok := payload["proof"]; ok {
		t.Fatalf("narrowing payload names a proof: %v", payload)
	}
	if payload["from"] == nil || payload["to"] == nil {
		t.Fatalf("payload = %v, want from and to", payload)
	}

	// 목록을 다 비우는 것도 좁히기다.
	if got, err := f.svc.SetSettings(ctx, settings(true), nil); err != nil || !same(got, settings(true)) {
		t.Fatalf("remove all = %+v, %v", got, err)
	}
}

func TestSameValueChangesNothing(t *testing.T) {
	f := newFixture(t)
	got, err := f.svc.SetSettings(context.Background(), domain.DefaultLadoWorkerToolsSettings(), nil)
	if err != nil || !same(got, domain.DefaultLadoWorkerToolsSettings()) {
		t.Fatalf("same value = %+v, %v", got, err)
	}
	if f.store.auditCount() != 0 {
		t.Fatalf("audit events = %d, want 0", f.store.auditCount())
	}
	if _, err := os.Stat(f.path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("settings file after no change: %v", err)
	}
}

// 이름을 더하거나 줄이기를 끄는 것은 증명이 있어야 하고, 거절되면 파일도 감사도
// 남지 않는다.
func TestWideningFailsWithoutPresenceAndWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		next domain.LadoWorkerToolsSettings
	}{
		{"add", settings(true, "atuin", "claude-in-chrome", "cua-driver", "rea")},
		{"turn off", settings(false, "atuin", "claude-in-chrome", "cua-driver")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			called := 0
			_, err := f.svc.SetSettings(ctx, tc.next, refusePresence(&called))
			wantAPIError(t, err, "LADO_PRESENCE_REQUIRED")
			if called != 1 {
				t.Fatalf("presence asked %d times, want 1", called)
			}
			_, err = f.svc.SetSettings(ctx, tc.next, nil)
			wantAPIError(t, err, "LADO_PRESENCE_REQUIRED")
			if _, err := os.Stat(f.path()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("settings file after refused change: %v", err)
			}
			if f.store.auditCount() != 0 {
				t.Fatalf("audit events = %d, want 0", f.store.auditCount())
			}
			if got := mustSettings(t, f.svc); !same(got, domain.DefaultLadoWorkerToolsSettings()) {
				t.Fatalf("settings after refused change = %+v", got)
			}
		})
	}
}

// 넓히기의 증명은 action worker_tools.widen 에 더한 이름과 trim_off 를 쉼표로 이은
// subject 로 받고, 증명과 감사 이벤트가 남는다.
func TestWideningStoresProofAndAudit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var action, subject string
	presence := func(a, s string) (domain.LadoPresenceProof, error) {
		action, subject = a, s
		return proofFor("tools-nonce-0001")(a, s)
	}
	next := settings(false, "atuin", "rea", "claude-in-chrome", "agent-desktop")
	got, err := f.svc.SetSettings(ctx, next, presence)
	if err != nil || !same(got, next) {
		t.Fatalf("widen = %+v, %v", got, err)
	}
	if action != domain.LadoPresenceWorkerToolsWiden || subject != "rea,agent-desktop,trim_off" {
		t.Fatalf("presence = %q %q", action, subject)
	}
	if used, err := f.store.LadoPresenceProofUsed(ctx, "tools-nonce-0001"); err != nil || !used {
		t.Fatalf("proof stored = %v, %v", used, err)
	}
	if f.store.auditCount() != 1 || f.store.events[0].Actor != "human" {
		t.Fatalf("audit events = %+v", f.store.events)
	}
	payload := f.store.lastPayload(t)
	if payload["proof"] != "tools-nonce-0001" || payload["dev"] != false {
		t.Fatalf("payload = %v", payload)
	}
	if got := mustSettings(t, f.svc); !same(got, next) {
		t.Fatalf("settings after widening = %+v", got)
	}

	// 증명이 하나라도 있으면 그 증명으로 넓힌 것이고, 줄이기만 끄는 subject 는 trim_off 뿐이다.
	f2 := newFixture(t)
	if _, err := f2.svc.SetSettings(ctx, settings(false, "atuin"), func(a, s string) (domain.LadoPresenceProof, error) {
		subject = s
		proof, _ := proofFor("tools-nonce-0002")(a, s)
		proof.Dev = true
		return proof, nil
	}); err != nil {
		t.Fatalf("turn off: %v", err)
	}
	if subject != "trim_off" {
		t.Fatalf("turn-off subject = %q", subject)
	}
	if f2.store.events[0].Actor != "human:dev-presence" || f2.store.lastPayload(t)["dev"] != true {
		t.Fatalf("dev proof audit = %+v", f2.store.events)
	}
}

// 이미 쓴 증명은 LADO_PRESENCE_REPLAYED 이고 파일과 감사가 그대로다.
func TestWideningRefusesAReplay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	wide := settings(true, "atuin", "claude-in-chrome", "cua-driver", "rea")
	if _, err := f.svc.SetSettings(ctx, wide, proofFor("tools-nonce-0001")); err != nil {
		t.Fatalf("widen: %v", err)
	}
	narrow := settings(true, "atuin")
	if _, err := f.svc.SetSettings(ctx, narrow, nil); err != nil {
		t.Fatalf("narrow: %v", err)
	}
	_, err := f.svc.SetSettings(ctx, wide, proofFor("tools-nonce-0001"))
	wantAPIError(t, err, "LADO_PRESENCE_REPLAYED")
	if got := mustSettings(t, f.svc); !same(got, narrow) {
		t.Fatalf("settings after replay = %+v, want %+v", got, narrow)
	}
	if f.store.auditCount() != 2 {
		t.Fatalf("audit events after replay = %d, want 2", f.store.auditCount())
	}
}

// 깨진 파일에서 넓은 값으로 돌아가는 것도 넓히기라 증명이 있어야 한다.
func TestDamagedFileWidensOnlyWithPresence(t *testing.T) {
	f := newFixture(t)
	f.writeFile(t, "{not json")
	called := 0
	_, err := f.svc.SetSettings(context.Background(), domain.DefaultLadoWorkerToolsSettings(), refusePresence(&called))
	wantAPIError(t, err, "LADO_PRESENCE_REQUIRED")
	if called != 1 {
		t.Fatalf("presence asked %d times, want 1", called)
	}
}

func TestInvalidSettingsAreRefusedBeforePresence(t *testing.T) {
	many := make([]string, 33)
	for i := range many {
		many[i] = "server-" + strings.Repeat("x", i+1)
	}
	for _, tc := range []struct {
		name    string
		servers []string
	}{
		{"ao", []string{"ao"}},
		{"duplicate", []string{"atuin", "ATUIN"}},
		{"bad name", []string{"plugin:slack"}},
		{"too many", many},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			called := 0
			_, err := f.svc.SetSettings(context.Background(), settings(true, tc.servers...), refusePresence(&called))
			wantAPIError(t, err, "LADO_WORKER_TOOLS_INVALID")
			var apiErr *apierr.Error
			if errors.As(err, &apiErr) && apiErr.Kind != apierr.KindInvalid {
				t.Fatalf("kind = %v, want invalid (400)", apiErr.Kind)
			}
			if called != 0 || f.store.auditCount() != 0 {
				t.Fatalf("invalid settings asked presence %d times, audit %d", called, f.store.auditCount())
			}
			if _, err := os.Stat(f.path()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("settings file after invalid change: %v", err)
			}
		})
	}
}

func TestSaveFailures(t *testing.T) {
	t.Run("record", func(t *testing.T) {
		f := newFixture(t)
		f.store.failWith = errors.New("disk full")
		_, err := f.svc.SetSettings(context.Background(), settings(true, "atuin"), nil)
		wantAPIError(t, err, "LADO_WORKER_TOOLS_SAVE_FAILED")
		if _, err := os.Stat(f.path()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("settings file after a failed record: %v", err)
		}
	})
	t.Run("write", func(t *testing.T) {
		f := newFixture(t)
		// lado 가 파일이면 설정 폴더를 만들 수 없다.
		if err := os.WriteFile(filepath.Join(f.dataDir, "lado"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := f.svc.SetSettings(context.Background(), settings(false), proofFor("tools-nonce-0003"))
		wantAPIError(t, err, "LADO_WORKER_TOOLS_SAVE_FAILED")
	})
}

// 돌려준 값을 고쳐도 서비스가 가진 값은 바뀌지 않는다.
func TestSetSettingsDoesNotKeepTheCallersSlice(t *testing.T) {
	f := newFixture(t)
	servers := []string{"atuin"}
	got, err := f.svc.SetSettings(context.Background(), domain.LadoWorkerToolsSettings{Trim: true, MCPServers: servers}, nil)
	if err != nil {
		t.Fatalf("narrow: %v", err)
	}
	servers[0] = "rea"
	got.MCPServers[0] = "rea"
	if now := mustSettings(t, f.svc); !same(now, settings(true, "atuin")) {
		t.Fatalf("settings = %+v", now)
	}
}
