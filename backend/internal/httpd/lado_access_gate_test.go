package httpd

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/access"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
)

// No agent token reaches LADO's routes, however wide its grant: approvals are
// a person's (LADO fork, #108). The gate refuses what the action catalog does
// not name.
func TestLadoRoutesRefuseEveryAgentToken(t *testing.T) {
	registry, err := access.LoadRegistry(access.TokensPath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouterWithControl(config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, APIDeps{Access: registry}, ControlDeps{})
	var routes [][2]string
	parameter := regexp.MustCompile(`\{[^}]+\}`)
	if err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(path, "/api/v1/lado") {
			routes = append(routes, [2]string{method, parameter.ReplaceAllString(path, "x")})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(routes) < 50 {
		t.Fatalf("the router serves %d LADO routes, want all of them", len(routes))
	}
	for _, level := range access.Levels() {
		grant, _ := access.NewGrant(level, nil, time.Time{})
		_, token, err := registry.Create(level, grant, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, route := range routes {
			req := httptest.NewRequest(route[0], route[1], strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "GRANT_REFUSED") {
				t.Errorf("a %s token on %s %s: %d %s, want 403 GRANT_REFUSED", level, route[0], route[1], w.Code, w.Body)
			}
		}
	}
}
