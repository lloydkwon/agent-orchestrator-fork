//go:build !windows

package e2e

// LADO fork: since #3 a newly registered project starts in LADO mode, where
// workers start only from approved tasks. The suites here spawn workers
// directly, so seedProject turns the mode off the way a person does in the
// desktop app (#20): the app shows a native confirmation, then signs the
// request with a key it derives from the token it handed the daemon over
// stdin. startDaemon hands over a token the same way and keeps the key, so
// the harness takes the path the app takes. It needs no development switch
// and no daemon setting a real daemon could have on.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopresence"
)

// newProjectMaxConcurrent is how many executions a newly registered project
// runs at once (#3).
const newProjectMaxConcurrent = 3

// newDesktopToken makes the token a daemon gets from the desktop app.
func newDesktopToken(t *testing.T) string {
	t.Helper()
	return randomBase64URL(t, 32)
}

func randomBase64URL(t *testing.T, n int) string {
	t.Helper()
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("random bytes: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

type ladoSettings struct {
	LadoMode      bool `json:"ladoMode"`
	MaxConcurrent int  `json:"maxConcurrent"`
}

func ladoSettingsPath(projectID string) string {
	return "/lado/projects/" + url.PathEscape(projectID) + "/settings"
}

// presentCall is mustCall with the human-presence proof the desktop app signs
// over the request after its native confirmation.
func (d *daemon) presentCall(method, path string, want int, body, out any) {
	d.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		d.t.Fatalf("%s %s: encode body: %v", method, path, err)
	}
	target, err := url.Parse(d.baseURL + path)
	if err != nil {
		d.t.Fatalf("%s %s: %v", method, path, err)
	}
	// The proof's nonce is used once; 16 random bytes make 22 characters,
	// within the 16 to 64 a proof allows.
	nonce := randomBase64URL(d.t, 16)
	proof := ladopresence.Sign(d.presenceKey, method, target.EscapedPath(), encoded, nonce, time.Now().Add(time.Minute))
	d.mustSend(method, path, want, encoded, http.Header{ladopresence.Header: {proof}}, out)
}

// turnOffLadoMode turns the project's LADO mode off, as a person does in the
// desktop app, so a test can spawn its workers directly.
func turnOffLadoMode(t *testing.T, d *daemon, projectID string) {
	t.Helper()
	var settings ladoSettings
	d.presentCall("PUT", ladoSettingsPath(projectID), http.StatusOK, map[string]any{"ladoMode": false}, &settings)
	if settings.LadoMode {
		t.Fatalf("project %s is still in LADO mode after turning it off: %+v", projectID, settings)
	}
}

// TestNewProjectLadoModeOnRealDaemon checks, on the built daemon, what
// seedProject undoes: a newly registered project starts in LADO mode with
// newProjectMaxConcurrent executions at once (#3) and starts no worker without
// a task (#108). Turning the mode off still
// needs the desktop app's presence proof, so the harness's way of turning it
// off opens nothing a request without the app's key could use (#20).
func TestNewProjectLadoModeOnRealDaemon(t *testing.T) {
	// A developer's shell may have development presence on, which lets a
	// request without a proof through and would hide a refusal below.
	t.Setenv("AO_LADO_DEV_PRESENCE", "")
	d := startDaemon(t, t.TempDir())
	project := registerProject(t, d, "lado-mode")
	path := ladoSettingsPath(project)

	var settings ladoSettings
	d.mustCall("GET", path, http.StatusOK, nil, &settings)
	if !settings.LadoMode || settings.MaxConcurrent != newProjectMaxConcurrent {
		t.Fatalf("new project settings = %+v, want LADO mode on and maxConcurrent %d", settings, newProjectMaxConcurrent)
	}

	status, refused := d.callExpectingError("PUT", path, map[string]any{"ladoMode": false})
	if status != http.StatusForbidden || refused.Code != "LADO_PRESENCE_REQUIRED" {
		t.Fatalf("turning LADO mode off without a proof = %d %+v, want 403 LADO_PRESENCE_REQUIRED", status, refused)
	}
	d.mustCall("GET", path, http.StatusOK, nil, &settings)
	if !settings.LadoMode {
		t.Fatalf("a refused change turned LADO mode off: %+v", settings)
	}

	// A Cloud session that starts work on this computer (upstream #11369), the
	// CLI and a phone all come through this route, so its refusal covers them.
	status, refused = d.callExpectingError("POST", "/sessions", map[string]any{
		"projectId": project, "kind": "worker", "prompt": "start without a task", "clientRequestId": "cloud-child-1",
	})
	if status != http.StatusConflict || refused.Code != "LADO_TASK_REQUIRED" {
		t.Fatalf("starting a worker in LADO mode = %d %+v, want 409 LADO_TASK_REQUIRED", status, refused)
	}

	turnOffLadoMode(t, d, project)
	d.mustCall("GET", path, http.StatusOK, nil, &settings)
	if settings.LadoMode || settings.MaxConcurrent != newProjectMaxConcurrent {
		t.Fatalf("settings after turning LADO mode off = %+v, want it off and maxConcurrent %d", settings, newProjectMaxConcurrent)
	}
}
