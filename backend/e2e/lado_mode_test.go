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
	"os"
	"path/filepath"
	"strings"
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
	d.mustSend(method, path, want, encoded, d.presenceProof(method, target.EscapedPath(), encoded), out)
}

// presenceProof is the header the desktop app signs over one request.
func (d *daemon) presenceProof(method, escapedPath string, encoded []byte) http.Header {
	d.t.Helper()
	// The proof's nonce is used once; 16 random bytes make 22 characters,
	// within the 16 to 64 a proof allows.
	nonce := randomBase64URL(d.t, 16)
	proof := ladopresence.Sign(d.presenceKey, method, escapedPath, encoded, nonce, time.Now().Add(time.Minute))
	return http.Header{ladopresence.Header: {proof}}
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

// TestLadoApprovalsNeedTheAppsOwnDaemon pins decision 9 of #114 on the built
// binary. Upstream v0.16.3 keeps a daemon that `ao serve` or `ao service`
// started running beside the app, so approvals must stay with the daemon the
// app itself started and handed its token.
//
// The served daemon gets what the app's daemon gets, the stdin marker and a
// token, as a shell that inherited them would pass on. `ao serve` drops the
// marker, the daemon makes up a token it shares with nobody, and a proof
// signed with the handed-over token is refused like a request with none.
func TestLadoApprovalsNeedTheAppsOwnDaemon(t *testing.T) {
	t.Setenv("AO_LADO_DEV_PRESENCE", "")
	for _, boot := range []struct {
		name    string
		args    []string
		refusal map[bool]string // by whether the request carries a proof
	}{
		{"the daemon the app started", []string{"daemon"}, map[bool]string{false: "LADO_PRESENCE_REQUIRED"}},
		{"a daemon ao serve started", []string{"serve", "--foreground"}, map[bool]string{false: "LADO_PRESENCE_UNAVAILABLE", true: "LADO_PRESENCE_UNAVAILABLE"}},
	} {
		t.Run(boot.name, func(t *testing.T) {
			d := startDaemonAs(t, t.TempDir(), boot.args...)
			project := registerProject(t, d, "lado-approvals")
			settingsPath := ladoSettingsPath(project)
			for _, approval := range []struct {
				name, method, path string
				body               map[string]any
			}{
				{"turning LADO mode off", "PUT", settingsPath, map[string]any{"ladoMode": false}},
				{"approving a plan", "POST", "/lado/plans/lado-plan-1/approve", map[string]any{"sha256": strings.Repeat("a", 64)}},
				{"turning database changes on", "PUT", "/lado/projects/" + url.PathEscape(project) + "/db-changes/settings", map[string]any{
					"repo": "", "enabled": true, "paths": []string{"db/*.sql"}, "command": "psql -f {file}", "secretNames": []string{},
				}},
			} {
				encoded, err := json.Marshal(approval.body)
				if err != nil {
					t.Fatalf("%s: encode body: %v", approval.name, err)
				}
				target, err := url.Parse(d.baseURL + approval.path)
				if err != nil {
					t.Fatalf("%s: %v", approval.name, err)
				}
				for signed, want := range boot.refusal {
					var header http.Header
					if signed {
						header = d.presenceProof(approval.method, target.EscapedPath(), encoded)
					}
					var refused apiError
					status, err := d.send(approval.method, approval.path, encoded, header, &refused)
					if err != nil {
						t.Fatalf("%s: %v", approval.name, err)
					}
					if status != http.StatusForbidden || refused.Code != want {
						t.Errorf("%s (signed %t) = %d %+v, want 403 %s", approval.name, signed, status, refused, want)
					}
				}
			}
			var settings ladoSettings
			d.mustCall("GET", settingsPath, http.StatusOK, nil, &settings)
			if !settings.LadoMode {
				t.Fatalf("a refused change turned LADO mode off: %+v", settings)
			}
		})
	}
}

// TestRestartedDaemonRefreshesTheChatOrchestrator pins #121 on the built
// daemon: it reattaches to an orchestrator whose Chat host outlived it, under
// a new controller generation, and still relaunches it once with the
// instructions this build gives it, in the same session and conversation.
func TestRestartedDaemonRefreshesTheChatOrchestrator(t *testing.T) {
	useFakeApprovalAgent(t)
	dataDir := t.TempDir()
	d := startDaemon(t, dataDir)
	project := registerProject(t, d, "lado-refresh")
	lead := spawn(t, d, map[string]any{
		"projectId": project, "kind": "orchestrator", "harness": "opencode", "mode": "chat",
	}).Session.ID
	send(t, d, lead, "Plan the first task.", "before-restart")
	before := d.awaitConversation(lead, 30*time.Second, "the turn to finish", func(s snapshot) bool {
		return len(s.Turns) == 1 && terminal(s.Turns[0].State)
	})
	hostBefore := persistentHostPID(t, dataDir, lead)
	instructions := filepath.Join(dataDir, "prompts", lead, "system.md")
	launched, err := os.ReadFile(instructions)
	if err != nil {
		t.Fatal(err)
	}

	d.stop()
	if !processAlive(hostBefore) {
		t.Fatalf("the orchestrator's host %d died with the daemon", hostBefore)
	}
	if err := os.WriteFile(instructions, []byte("The instructions of the previous build.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := startDaemon(t, dataDir)
	restarted.awaitLiveController(lead, 30*time.Second)

	const relaunched = "orchestrator relaunched with refreshed instructions"
	deadline := time.Now().Add(40 * time.Second)
	for relaunches(t, restarted, relaunched) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the orchestrator still runs on host %d with the previous build's instructions\n%s",
				persistentHostPID(t, dataDir, lead), restarted.tailLog())
		}
		time.Sleep(200 * time.Millisecond)
	}
	after := restarted.awaitLiveController(lead, 30*time.Second)
	if len(after.Turns) != 1 || after.Turns[0].ID != before.Turns[0].ID {
		t.Fatalf("the relaunch left the conversation:\n%s\nwant:\n%s", describe(after), describe(before))
	}
	if host := persistentHostPID(t, dataDir, lead); host == hostBefore {
		t.Fatalf("the orchestrator still runs on host %d, want a new provider", host)
	}
	if got, err := os.ReadFile(instructions); err != nil || string(got) != string(launched) {
		t.Fatalf("recorded instructions after the relaunch (%v) =\n%s\nwant this build's:\n%s", err, got, launched)
	}
}

func relaunches(t *testing.T, d *daemon, line string) int {
	t.Helper()
	log, err := os.ReadFile(d.logPath)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(log), line)
}
