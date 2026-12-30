package session

import (
	"context"
	"log/slog"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/hostcall"
)

// movableCommander is a session manager whose LADO gate answers with refusal.
type movableCommander struct {
	*fakeCommander
	refusal error
}

func (c movableCommander) AuthorizeTransfer(context.Context, domain.SessionID) error {
	return c.refusal
}

func (c movableCommander) AuthorizeProjectTransfer(context.Context, domain.ProjectID) error {
	return c.refusal
}

type untouchedIntake struct{ t *testing.T }

func (i untouchedIntake) TrackerIntake(context.Context, domain.ProjectID) (domain.TrackerIntakeConfig, error) {
	return domain.TrackerIntakeConfig{}, errors.New("no intake here")
}

func (i untouchedIntake) SetTrackerIntake(context.Context, domain.ProjectID, domain.TrackerIntakeConfig) error {
	i.t.Error("a project move changed issue intake")
	return nil
}

// Every way this service itself starts a move asks LADO's gate before it
// changes anything (#108). PrepareTransfer asks again in the session manager.
func TestMovesAskTheLadoGateFirst(t *testing.T) {
	refused := errors.New("LADO keeps it")
	there := hostcall.Host{HostID: "host-b", Label: "MacBook B", URL: "http://127.0.0.1:1", Token: "tok"}
	moves := map[string]func(context.Context, *Service) error{
		"to another computer": func(ctx context.Context, s *Service) error {
			_, err := s.StartHostMove(ctx, "mer-1", HostMoveRequest{Destination: there, ProjectID: "web-b"})
			return err
		},
		"a whole project": func(ctx context.Context, s *Service) error {
			_, err := s.StartProjectMove(ctx, "mer", ProjectMoveRequest{Destination: there, ProjectID: "web-b"})
			return err
		},
		"preview for the cloud": func(ctx context.Context, s *Service) error {
			_, err := s.PreviewMove(ctx, "mer-1", false)
			return err
		},
		"export to the cloud": func(ctx context.Context, s *Service) error {
			_, err := s.ExportMove(ctx, "mer-1", MoveExportInput{MoveID: "move-1"})
			return err
		},
		"complete in the cloud": func(ctx context.Context, s *Service) error {
			_, err := s.CompleteMove(ctx, "mer-1", MoveCompleteInput{Destination: domain.SessionMove{MoveID: "move-1", OrgID: "org-1", SessionID: "cloud-1"}})
			return err
		},
	}
	for name, move := range moves {
		for who, gate := range map[string]error{"LADO": refused, "plain": nil} {
			t.Run(name+"/"+who, func(t *testing.T) {
				st := newFakeStore()
				st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, MoveStarted: "move-1", Activity: domain.Activity{State: domain.ActivityExited}}
				fc := &fakeCommander{}
				s := NewWithDeps(Deps{Manager: movableCommander{fakeCommander: fc, refusal: gate}, Store: moveStore{fakeStore: st}, Logger: slog.New(slog.DiscardHandler)})
				s.SetProjectIntake(untouchedIntake{t})
				err := move(context.Background(), s)
				if gate == nil {
					if errors.Is(err, refused) {
						t.Fatalf("a session outside LADO was refused: %v", err)
					}
					return
				}
				if !errors.Is(err, refused) {
					t.Fatalf("move = %v, want the gate's refusal", err)
				}
				if rec := st.sessions["mer-1"]; rec.MovedTo != nil || rec.MoveStarted != "move-1" || len(fc.killed) != 0 {
					t.Fatalf("a refused move changed the session: %+v, killed %v", rec, fc.killed)
				}
				if _, started := s.HostMove("mer-1"); started {
					t.Fatal("a refused move was started")
				}
				if _, started := s.ProjectMove("mer"); started {
					t.Fatal("a refused project move was started")
				}
			})
		}
	}
}
