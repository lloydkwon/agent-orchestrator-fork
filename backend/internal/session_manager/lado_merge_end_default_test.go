package sessionmanager

import (
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// Upstream ends a merged worker by default. A run over several repositories, a
// part, a plan worker and a gardener outlive one merged PR (#64), so a session
// LADO starts ends only when something says so.
func TestLadoSessionsDoNotEndOnMergeByDefault(t *testing.T) {
	t.Setenv("AO_TERMINATE_ON_PR_MERGE", "")
	on, off := true, false
	requests := map[string]string{
		"run":         domain.LadoClientRequestID("lado-queue-1", 1),
		"part":        domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-1", Role: domain.LadoRolePart, Part: "api", Attempt: 1}),
		"plan worker": domain.LadoPlanWorkerClientRequestID("lado-plan-1", domain.LadoPlanRoleDesigner, 1),
		"gardener":    domain.LadoGardenerClientRequestID("mer", "run-1", 1),
		"plain":       "",
	}
	for name, request := range requests {
		plain := request == ""
		for _, tc := range []struct {
			name    string
			cfg     ports.SpawnConfig
			project domain.ProjectConfig
			daemon  *bool
			want    bool
		}{
			{name: "nothing said", want: plain},
			{name: "request on", cfg: ports.SpawnConfig{TerminateOnPRMerge: &on}, want: true},
			{name: "request off", cfg: ports.SpawnConfig{TerminateOnPRMerge: &off}, daemon: &on, want: false},
			{name: "project on", project: domain.ProjectConfig{TerminateOnPRMerge: &on}, want: true},
			{name: "daemon default on", daemon: &on, want: true},
			{name: "daemon default off", daemon: &off, want: false},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				cfg := tc.cfg
				cfg.Kind, cfg.ClientRequestID = domain.KindWorker, request
				if got := seedRecordWithDefault(cfg, tc.project, tc.daemon, time.Now()).TerminateOnPRMerge; got != tc.want {
					t.Fatalf("ends on merge = %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// Upstream v0.16.3 keeps a pinned worker, and one at an unanswered prompt,
// out of KillMerged. A LADO session held that way would keep its concurrency
// slot after its PR merged (#108), so neither holds one; a controller replaced
// since the merge still does, as someone resumed the session (#114).
func TestKillMergedEndsALadoSessionWhateverHoldsAPlainOne(t *testing.T) {
	ladoRun := domain.LadoClientRequestID("lado-queue-1", 1)
	for name, tc := range map[string]struct {
		request   string
		edit      func(*domain.SessionRecord)
		wantEnded bool
	}{
		"pinned/LADO":                     {ladoRun, func(r *domain.SessionRecord) { r.IsPinned = true }, true},
		"pinned/plain":                    {"", func(r *domain.SessionRecord) { r.IsPinned = true }, false},
		"at a prompt/LADO":                {ladoRun, atAnUnansweredPrompt, true},
		"at a prompt/plain":               {"", atAnUnansweredPrompt, false},
		"relaunched since the merge/LADO": {ladoRun, func(r *domain.SessionRecord) { r.Metadata.RuntimeLaunchID = "replacement" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			m, st, _, _ := newManager()
			rec := mkLive("mer-1")
			rec.ClientRequestID, rec.Activity.State = tc.request, domain.ActivityIdle
			owner := rec.ControllerOwner()
			tc.edit(&rec)
			st.sessions[rec.ID] = rec

			terminated, err := m.KillMerged(ctx, rec.ID, owner)
			if err != nil || terminated != tc.wantEnded || st.sessions[rec.ID].IsTerminated != tc.wantEnded {
				t.Fatalf("ended = %v (terminated row %v, err %v), want %v", terminated, st.sessions[rec.ID].IsTerminated, err, tc.wantEnded)
			}
		})
	}
}

func atAnUnansweredPrompt(r *domain.SessionRecord) {
	r.Activity.State = domain.ActivityWaitingInput
	r.Metadata.ConversationCheckpointState = domain.ConversationCheckpointPrompt
}
