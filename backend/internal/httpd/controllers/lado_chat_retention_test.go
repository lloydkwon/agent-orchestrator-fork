package controllers_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoretention"
)

// fakeLadoChatRetention records what it was asked for.
type fakeLadoChatRetention struct {
	view   ladoretention.View
	err    error
	calls  []string
	change ladoretention.SettingsChange
}

func (f *fakeLadoChatRetention) answer(call string) (ladoretention.View, error) {
	f.calls = append(f.calls, call)
	return f.view, f.err
}

func (f *fakeLadoChatRetention) View(context.Context) (ladoretention.View, error) {
	return f.answer("view")
}

func (f *fakeLadoChatRetention) SetSettings(_ context.Context, change ladoretention.SettingsChange) (ladoretention.View, error) {
	f.change = change
	return f.answer("set")
}

func (f *fakeLadoChatRetention) Count(context.Context) (ladoretention.View, error) {
	return f.answer("count")
}

func (f *fakeLadoChatRetention) Clean(_ context.Context, confirm bool) (ladoretention.View, error) {
	return f.confirmed("clean", confirm)
}

func (f *fakeLadoChatRetention) Stop(context.Context) (ladoretention.View, error) {
	return f.answer("stop")
}

func (f *fakeLadoChatRetention) RequestCompact(_ context.Context, confirm bool) (ladoretention.View, error) {
	return f.confirmed("compact", confirm)
}

func (f *fakeLadoChatRetention) CancelCompact(context.Context) (ladoretention.View, error) {
	return f.answer("cancel")
}

func (f *fakeLadoChatRetention) confirmed(call string, confirm bool) (ladoretention.View, error) {
	if confirm {
		call += " confirmed"
	}
	return f.answer(call)
}

func TestLadoAPI_GetChatRetention(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	svc := &fakeLadoChatRetention{view: ladoretention.View{
		Settings: domain.LadoChatRetention{Enabled: true, EventDays: 14, OutputDays: 30, CompactRequestedAt: &at, UpdatedAt: at},
		DB:       domain.LadoDBSize{PageSize: 4096, PageCount: 10, FreelistCount: 3, AutoVacuum: domain.LadoAutoVacuumIncremental},
		Compact:  ladoretention.CompactCheck{Reason: domain.LadoCompactReasonDiskLow, FreeDiskBytes: 5, NeedDiskBytes: 9},
		Job: &ladoretention.JobView{
			Kind: ladoretention.JobClean, StartedBy: domain.LadoRetentionStartedManual, StartedAt: at, Stopping: true,
			Conversations: 4, ConversationsDone: 1,
			Written: domain.LadoRetentionWrite{EventsDeleted: 1, EventsCleared: 2, OutputsCleared: 3, FreedBytes: 4},
		},
		Estimate:  &ladoretention.Estimate{EventRows: 1, EventBytes: 20, OutputRows: 2, OutputBytes: 30, DetailBytes: 40, StartedAt: at},
		LastClean: &domain.LadoRetentionRun{Outcome: domain.LadoRetentionFailed, StartedBy: domain.LadoRetentionStartedAuto, Reason: "disk", StartedAt: at, FinishedAt: at, FreedBytes: 7},
	}}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoChatRetention: svc})
	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/chat-retention", "")
	if status != http.StatusOK {
		t.Fatalf("GET = %d %s", status, body)
	}
	got := decodeLadoJSON[controllers.LadoChatRetentionResponse](t, body)
	want := controllers.LadoChatRetentionResponse{
		Enabled: true, EventDays: 14, OutputDays: 30, MinDays: 7, MaxDays: 365, UpdatedAt: &at,
		Database: controllers.LadoChatRetentionDatabaseResponse{TotalBytes: 40960, LiveBytes: 28672, FreeBytes: 12288, ShrinksItself: true},
		Compact: controllers.LadoChatRetentionCompactResponse{
			RequestedAt: &at, Reason: "disk_low", MaxLiveBytes: 6 << 30, FreeDiskBytes: 5, NeedDiskBytes: 9, TimeoutSeconds: 600,
		},
		Job: &controllers.LadoChatRetentionJobResponse{
			Kind: "clean", StartedBy: "manual", StartedAt: at, Stopping: true, Conversations: 4, ConversationsDone: 1,
			EventsDeleted: 1, EventsCleared: 2, OutputsCleared: 3, FreedBytes: 4,
		},
		Estimate: &controllers.LadoChatRetentionEstimateResponse{
			EventRows: 1, EventBytes: 20, OutputRows: 2, OutputBytes: 30, TotalBytes: 50, DetailBytes: 40, Outcome: "running", StartedAt: at,
		},
		LastClean: &controllers.LadoChatRetentionRunResponse{
			StartedBy: "auto", Outcome: "failed", Reason: "disk", StartedAt: at, FinishedAt: at, FreedBytes: 7,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %+v\nwant %+v", got, want)
	}

	// Nothing that is not there is sent, and the count's end is.
	svc.view = ladoretention.View{Settings: domain.DefaultLadoChatRetention(), Estimate: &ladoretention.Estimate{
		Outcome: domain.LadoRetentionLimited, StartedAt: at, FinishedAt: at, Stale: true,
	}}
	body, _, _ = doRequest(t, srv, "GET", "/api/v1/lado/chat-retention", "")
	for _, field := range []string{"updatedAt", "requestedAt", `"job"`, "lastClean", "lastCompact", "reason"} {
		if strings.Contains(string(body), field) {
			t.Fatalf("the response has %s: %s", field, body)
		}
	}
	got = decodeLadoJSON[controllers.LadoChatRetentionResponse](t, body)
	if e := got.Estimate; e == nil || e.Outcome != "limited" || e.FinishedAt == nil || !e.Stale || !got.Compact.Available || got.Enabled {
		t.Fatalf("response = %s", body)
	}
}

func TestLadoAPI_ChatRetentionActions(t *testing.T) {
	const base = "/api/v1/lado/chat-retention"
	for name, tc := range map[string]struct {
		method, path, body string
		status             int
		call               string
	}{
		"count":                     {"POST", "/count", "", http.StatusAccepted, "count"},
		"clean":                     {"POST", "/clean", `{"confirm":true}`, http.StatusAccepted, "clean confirmed"},
		"stop":                      {"POST", "/stop", "", http.StatusOK, "stop"},
		"request compact":           {"POST", "/compact", `{"confirm":true}`, http.StatusOK, "compact confirmed"},
		"cancel compact":            {"DELETE", "/compact", "", http.StatusOK, "cancel"},
		"clean, confirm false":      {"POST", "/clean", `{"confirm":false}`, http.StatusAccepted, "clean"},
		"clean, no confirm":         {"POST", "/clean", `{}`, http.StatusAccepted, "clean"},
		"compact, no confirm":       {"POST", "/compact", `{}`, http.StatusOK, "compact"},
		"clean without a body":      {"POST", "/clean", "", http.StatusBadRequest, ""},
		"compact without a body":    {"POST", "/compact", "", http.StatusBadRequest, ""},
		"clean, unknown field":      {"POST", "/clean", `{"confirm":true,"all":true}`, http.StatusBadRequest, ""},
		"clean, confirm as text":    {"POST", "/clean", `{"confirm":"true"}`, http.StatusBadRequest, ""},
		"settings, unknown field":   {"PUT", "", `{"days":7}`, http.StatusBadRequest, ""},
		"settings, days as decimal": {"PUT", "", `{"eventDays":7.5}`, http.StatusBadRequest, ""},
	} {
		t.Run(name, func(t *testing.T) {
			svc := &fakeLadoChatRetention{}
			srv := newLadoTestServer(t, httpd.APIDeps{LadoChatRetention: svc})
			body, status, _ := doRequest(t, srv, tc.method, base+tc.path, tc.body)
			if status != tc.status || strings.Join(svc.calls, ",") != tc.call {
				t.Fatalf("%s %s = %d %s, calls %v", tc.method, tc.path, status, body, svc.calls)
			}
		})
	}
}

func TestLadoAPI_UpdateChatRetention(t *testing.T) {
	svc := &fakeLadoChatRetention{}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoChatRetention: svc})
	if body, status, _ := doRequest(t, srv, "PUT", "/api/v1/lado/chat-retention", `{"enabled":true,"eventDays":20,"confirm":true}`); status != http.StatusOK {
		t.Fatalf("PUT = %d %s", status, body)
	}
	c := svc.change
	if c.Enabled == nil || !*c.Enabled || c.EventDays == nil || *c.EventDays != 20 || c.OutputDays != nil || !c.Confirm {
		t.Fatalf("change = %+v", c)
	}
	if body, status, _ := doRequest(t, srv, "PUT", "/api/v1/lado/chat-retention", `{"outputDays":40}`); status != http.StatusOK || svc.change.Confirm || svc.change.Enabled != nil {
		t.Fatalf("PUT = %d %s, change %+v", status, body, svc.change)
	}
}

func TestLadoAPI_ChatRetentionErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"confirm":  {apierr.Invalid(ladoretention.CodeConfirmRequired, "confirm", nil), http.StatusBadRequest, ladoretention.CodeConfirmRequired},
		"busy":     {apierr.Conflict(ladoretention.CodeBusy, "busy", nil), http.StatusConflict, ladoretention.CodeBusy},
		"stopping": {apierr.Unavailable(ladoretention.CodeStopping, "stopping"), http.StatusServiceUnavailable, ladoretention.CodeStopping},
		"other":    {errors.New("disk"), http.StatusInternalServerError, "INTERNAL_ERROR"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newLadoTestServer(t, httpd.APIDeps{LadoChatRetention: &fakeLadoChatRetention{err: tc.err}})
			body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/chat-retention/clean", `{"confirm":true}`)
			if status != tc.status || !strings.Contains(string(body), `"code":"`+tc.code+`"`) {
				t.Fatalf("POST = %d %s", status, body)
			}
		})
	}
}

func TestLadoAPI_ChatRetentionNotImplemented(t *testing.T) {
	srv := newLadoTestServer(t, httpd.APIDeps{})
	for _, req := range [][2]string{
		{"GET", ""}, {"PUT", ""}, {"POST", "/count"}, {"POST", "/clean"}, {"POST", "/stop"}, {"POST", "/compact"}, {"DELETE", "/compact"},
	} {
		if body, status, _ := doRequest(t, srv, req[0], "/api/v1/lado/chat-retention"+req[1], `{}`); status != http.StatusNotImplemented {
			t.Fatalf("%s %s = %d %s", req[0], req[1], status, body)
		}
	}
}
