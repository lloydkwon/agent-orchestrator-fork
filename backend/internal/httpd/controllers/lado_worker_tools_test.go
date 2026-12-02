package controllers_test

// LADO fork (#67): LADO 워커 도구 설정 경로의 시험.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoworkertools"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

const ladoWorkerToolsPath = "/api/v1/lado/worker-tools"

// recordingWorkerToolsStore 는 실제 저장소에 넘기면서 남긴 감사 이벤트를 기억한다.
// 이미 쓴 증명으로 거절된 기록은 남기지 않는다.
type recordingWorkerToolsStore struct {
	inner  ladoworkertools.Store
	mu     sync.Mutex
	events []domain.LadoAuditEvent
	proofs []*domain.LadoPresenceProof
}

func (s *recordingWorkerToolsStore) RecordLadoWorkerToolsChange(ctx context.Context, proof *domain.LadoPresenceProof, event domain.LadoAuditEvent) error {
	if err := s.inner.RecordLadoWorkerToolsChange(ctx, proof, event); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	s.proofs = append(s.proofs, proof)
	return nil
}

func (s *recordingWorkerToolsStore) recorded() ([]domain.LadoAuditEvent, []*domain.LadoPresenceProof) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events), slices.Clone(s.proofs)
}

func newLadoWorkerToolsService(t *testing.T) (*ladoworkertools.Service, *recordingWorkerToolsStore) {
	t.Helper()
	store := &recordingWorkerToolsStore{inner: sqlitetest.MustOpenAt(t, t.TempDir())}
	return ladoworkertools.New(ladoworkertools.Options{DataDir: t.TempDir(), Store: store}), store
}

func decodeLadoWorkerTools(t *testing.T, body []byte) controllers.LadoWorkerToolsSettingsResponse {
	t.Helper()
	var resp controllers.LadoWorkerToolsSettingsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return resp
}

func wantLadoWorkerTools(t *testing.T, got controllers.LadoWorkerToolsSettingsResponse, trim bool, servers ...string) {
	t.Helper()
	if servers == nil {
		servers = []string{}
	}
	if got.Trim != trim || got.MCPServers == nil || !slices.Equal(got.MCPServers, servers) {
		t.Fatalf("settings = %+v, want trim %v servers %q", got, trim, servers)
	}
}

func wantStoredLadoWorkerTools(t *testing.T, svc *ladoworkertools.Service, trim bool, servers ...string) {
	t.Helper()
	got, err := svc.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantLadoWorkerTools(t, controllers.LadoWorkerToolsSettingsResponse{Trim: got.Trim, MCPServers: got.MCPServers}, trim, servers...)
}

func TestLadoAPI_WorkerToolsDefaults(t *testing.T) {
	svc, _ := newLadoWorkerToolsService(t)
	srv := newLadoTestServer(t, httpd.APIDeps{LadoWorkerTools: svc})

	body, status, _ := doRequest(t, srv, "GET", ladoWorkerToolsPath, "")
	if status != http.StatusOK {
		t.Fatalf("GET status = %d, body %s", status, body)
	}
	wantLadoWorkerTools(t, decodeLadoWorkerTools(t, body), true, "atuin", "claude-in-chrome", "cua-driver")
}

func TestLadoAPI_WorkerToolsRefusesAnInvalidBody(t *testing.T) {
	svc, store := newLadoWorkerToolsService(t)
	srv := newLadoTestServer(t, httpd.APIDeps{LadoWorkerTools: svc, LadoPresence: &recordingPresence{}})
	header := map[string]string{"X-LADO-Presence": "v1.proof-from-the-app"}

	for _, tc := range []struct{ name, body, code string }{
		{"no mcpServers", `{"trim":true}`, "LADO_WORKER_TOOLS_INVALID"},
		{"no trim", `{"mcpServers":["atuin"]}`, "LADO_WORKER_TOOLS_INVALID"},
		{"null mcpServers", `{"trim":true,"mcpServers":null}`, "LADO_WORKER_TOOLS_INVALID"},
		{"null trim", `{"trim":null,"mcpServers":[]}`, "LADO_WORKER_TOOLS_INVALID"},
		{"empty object", `{}`, "LADO_WORKER_TOOLS_INVALID"},
		{"ao is reserved", `{"trim":true,"mcpServers":["atuin","ao"]}`, "LADO_WORKER_TOOLS_INVALID"},
		{"bad name", `{"trim":true,"mcpServers":["bad name"]}`, "LADO_WORKER_TOOLS_INVALID"},
		{"empty name", `{"trim":true,"mcpServers":[""]}`, "LADO_WORKER_TOOLS_INVALID"},
		{"duplicate ignoring case", `{"trim":true,"mcpServers":["atuin","Atuin"]}`, "LADO_WORKER_TOOLS_INVALID"},
		{"unknown field", `{"trim":true,"mcpServers":[],"skills":[]}`, "INVALID_JSON"},
		{"not JSON", `{"trim":`, "INVALID_JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, status := ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, tc.body, header)
			wantLadoErrorCode(t, body, status, http.StatusBadRequest, tc.code)
		})
	}
	wantStoredLadoWorkerTools(t, svc, true, "atuin", "claude-in-chrome", "cua-driver")
	if events, _ := store.recorded(); len(events) != 0 {
		t.Fatalf("refused bodies left audit events: %+v", events)
	}
}

func TestLadoAPI_WorkerToolsNarrowsWithoutProof(t *testing.T) {
	svc, store := newLadoWorkerToolsService(t)
	// 확인 검사기가 없어도 좁히는 변경은 된다.
	srv := newLadoTestServer(t, httpd.APIDeps{LadoWorkerTools: svc})

	body, status := ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, `{"trim":true,"mcpServers":["cua-driver"]}`, nil)
	if status != http.StatusOK {
		t.Fatalf("narrow status = %d, body %s", status, body)
	}
	wantLadoWorkerTools(t, decodeLadoWorkerTools(t, body), true, "cua-driver")
	wantStoredLadoWorkerTools(t, svc, true, "cua-driver")

	body, status = ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, `{"trim":true,"mcpServers":[]}`, nil)
	if status != http.StatusOK {
		t.Fatalf("empty list status = %d, body %s", status, body)
	}
	wantLadoWorkerTools(t, decodeLadoWorkerTools(t, body), true)

	body, status, _ = doRequest(t, srv, "GET", ladoWorkerToolsPath, "")
	if status != http.StatusOK {
		t.Fatalf("GET status = %d, body %s", status, body)
	}
	wantLadoWorkerTools(t, decodeLadoWorkerTools(t, body), true)

	events, proofs := store.recorded()
	if len(events) != 2 {
		t.Fatalf("audit events = %+v, want 2", events)
	}
	for i, ev := range events {
		if ev.Action != ladoworkertools.AuditAction || ev.Actor != "api" || proofs[i] != nil {
			t.Fatalf("narrowing event %d = %+v with proof %+v", i, ev, proofs[i])
		}
	}
}

func TestLadoAPI_WorkerToolsWideningNeedsPresence(t *testing.T) {
	svc, store := newLadoWorkerToolsService(t)
	// 확인 검사기가 없다: 넓히는 변경은 모두 거절된다.
	srv := newLadoTestServer(t, httpd.APIDeps{LadoWorkerTools: svc})

	for _, tc := range []struct{ name, body string }{
		{"add a server", `{"trim":true,"mcpServers":["atuin","claude-in-chrome","cua-driver","rea"]}`},
		{"swap a server", `{"trim":true,"mcpServers":["atuin","rea"]}`},
		{"turn trimming off", `{"trim":false,"mcpServers":["atuin","claude-in-chrome","cua-driver"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, status := ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, tc.body, nil)
			wantLadoErrorCode(t, body, status, http.StatusForbidden, "LADO_PRESENCE_UNAVAILABLE")
		})
	}
	wantStoredLadoWorkerTools(t, svc, true, "atuin", "claude-in-chrome", "cua-driver")
	if events, _ := store.recorded(); len(events) != 0 {
		t.Fatalf("refused widening left audit events: %+v", events)
	}
}

func TestLadoAPI_WorkerToolsWideningSignsTheBodyAndRefusesAReplay(t *testing.T) {
	svc, store := newLadoWorkerToolsService(t)
	presence := &recordingPresence{}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoWorkerTools: svc, LadoPresence: presence})
	header := map[string]string{"X-LADO-Presence": "v1.proof-from-the-app"}

	if _, status := ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, `{"trim":true,"mcpServers":["atuin"]}`, nil); status != http.StatusOK {
		t.Fatalf("narrow status = %d", status)
	}
	if presence.action != "" {
		t.Fatalf("narrowing asked for presence: %+v", presence)
	}

	sent := `{"trim":false,"mcpServers":["atuin","rea","cua-driver"]}`
	body, status := ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, sent, header)
	if status != http.StatusOK {
		t.Fatalf("widen status = %d, body %s", status, body)
	}
	wantLadoWorkerTools(t, decodeLadoWorkerTools(t, body), false, "atuin", "rea", "cua-driver")
	if presence.action != domain.LadoPresenceWorkerToolsWiden || presence.subject != "rea,cua-driver,trim_off" ||
		presence.header != header["X-LADO-Presence"] || presence.method != "PUT" ||
		presence.path != ladoWorkerToolsPath || string(presence.body) != sent {
		t.Fatalf("presence saw %+v", presence)
	}
	events, proofs := store.recorded()
	if len(events) != 2 || events[1].Action != ladoworkertools.AuditAction || events[1].Actor != "human" ||
		proofs[1] == nil || proofs[1].Action != domain.LadoPresenceWorkerToolsWiden || proofs[1].SubjectID != "rea,cua-driver,trim_off" {
		t.Fatalf("widening recorded %+v with proofs %+v", events, proofs)
	}

	// 줄이기를 다시 켜는 것은 좁히는 변경이다.
	if _, status := ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, `{"trim":true,"mcpServers":["atuin"]}`, nil); status != http.StatusOK {
		t.Fatalf("narrow again status = %d", status)
	}
	// recordingPresence 는 늘 같은 nonce 를 준다: 두 번째 넓히기는 증명을 다시 쓴다.
	body, status = ladoHeaderRequest(t, srv, "PUT", ladoWorkerToolsPath, sent, header)
	wantLadoErrorCode(t, body, status, http.StatusForbidden, "LADO_PRESENCE_REPLAYED")
	wantStoredLadoWorkerTools(t, svc, true, "atuin")
	if events, _ := store.recorded(); len(events) != 3 {
		t.Fatalf("replayed widening changed the audit log: %+v", events)
	}
}

func TestLadoAPI_WorkerToolsIsNotImplementedWithoutAService(t *testing.T) {
	srv := newLadoTestServer(t, httpd.APIDeps{})
	for _, req := range []struct{ method, body string }{
		{"GET", ""},
		{"PUT", `{"trim":true,"mcpServers":[]}`},
	} {
		if _, status := ladoHeaderRequest(t, srv, req.method, ladoWorkerToolsPath, req.body, nil); status != http.StatusNotImplemented {
			t.Errorf("%s %s = %d, want 501", req.method, ladoWorkerToolsPath, status)
		}
	}
}
