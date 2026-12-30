package daemon

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// LADO fork (#108): an automation that continues a session and the webhook
// behind POST /hooks/{key} both send through SendAutomationPrompt, whose two
// sends ask no gate themselves. It asks LADO's first, as an automation, so
// neither wakes a run's worker; a session LADO did not start gets the prompt.
func TestAutomationPromptAsksTheLadoGate(t *testing.T) {
	for _, owner := range []string{"", "owner-1"} {
		t.Run("owner "+owner, func(t *testing.T) {
			ctx := context.Background()
			store := sqlitetest.MustOpen(t)
			at := time.Now().UTC().Truncate(time.Second)
			worker := seedLadoConflictWorker(t, store, "single", domain.HarnessClaudeCode, domain.ActivityIdle, at)
			if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "plain", Path: t.TempDir(), RegisteredAt: at}); err != nil {
				t.Fatal(err)
			}
			person, err := store.CreateSession(ctx, domain.SessionRecord{
				ProjectID: "plain", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
				OwnerID: owner, Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: at}, FirstSignalAt: at, CreatedAt: at, UpdatedAt: at,
			})
			if err != nil {
				t.Fatal(err)
			}
			d := newLadoConflictDaemon(t, store)
			sessions := automationSessions{manager: d.sessions}

			err = sessions.SendAutomationPrompt(ctx, worker, "keep going", "automation:run-1", "Nightly", owner)
			var refused *apierr.Error
			if !errors.As(err, &refused) || refused.Code != "LADO_SEND_REFUSED" || len(d.chat.relayed()) != 0 {
				t.Fatalf("automation to a LADO worker = %v with turns %+v, want LADO_SEND_REFUSED and none", err, d.chat.relayed())
			}
			if err := sessions.SendAutomationPrompt(ctx, person.ID, "keep going", "automation:run-2", "Nightly", owner); err != nil {
				t.Fatalf("automation to a person's session: %v", err)
			}
			if turns := d.chat.relayed(); len(turns) != 1 || turns[0].id != person.ID || turns[0].text != "keep going" {
				t.Fatalf("relayed turns = %+v, want the prompt to the person's session", turns)
			}
			if want := []ports.SendOrigin{ports.SendOriginAutomation, ports.SendOriginAutomation}; !reflect.DeepEqual(d.gate.asked(), want) {
				t.Fatalf("gate asked as %v, want %v", d.gate.asked(), want)
			}
		})
	}
}

// An orchestrator's routine starts its worker like any other caller (LADO
// fork, #108). LADO keeps orchestrators on V1, where no routine is due; one
// that came due anyway starts nothing in a LADO project.
func TestRoutineWorkerNeedsAnApprovedTask(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	orchestrator := seedLadoConflictWorker(t, store, "single", domain.HarnessClaudeCode, domain.ActivityIdle, at)
	rec, _, err := store.GetSession(ctx, orchestrator)
	if err != nil {
		t.Fatal(err)
	}
	d := newLadoConflictDaemon(t, store)
	workers := routineWorkers{sessions: sessionsvc.New(d.sessions, store)}
	_, err = workers.Start(ctx, rec.ProjectID, orchestrator, domain.OrchestratorRoutine{ID: "r1", Name: "nightly", Instruction: "tidy up"}, domain.RoutineDue{DueAt: at})
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code != "LADO_TASK_REQUIRED" {
		t.Fatalf("routine worker = %v, want LADO_TASK_REQUIRED", err)
	}
}
