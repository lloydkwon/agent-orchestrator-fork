package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const ladoMergePRURL = "https://github.com/o/r/pull/1"

type stubLadoMergeVerdicts struct {
	verdicts map[domain.SessionID]domain.LadoMergeVerdict
	err      error
}

func (s *stubLadoMergeVerdicts) Verdicts(context.Context, []domain.SessionID) (map[domain.SessionID]domain.LadoMergeVerdict, error) {
	return s.verdicts, s.err
}

type openNoticeSink struct {
	open     map[string]bool
	sent     []ports.NotificationIntent
	resolved []ports.NotificationResolution
}

func (s *openNoticeSink) Notify(_ context.Context, intent ports.NotificationIntent) error {
	if s.open == nil {
		s.open = map[string]bool{}
	}
	if !s.open[intent.PRURL] {
		s.open[intent.PRURL] = true
		s.sent = append(s.sent, intent)
	}
	return nil
}

func (s *openNoticeSink) Resolve(_ context.Context, res ports.NotificationResolution) error {
	delete(s.open, res.PRURL)
	s.resolved = append(s.resolved, res)
	return nil
}

func readyLadoObservation() ports.SCMObservation {
	return ports.SCMObservation{
		Fetched:      true,
		Provider:     "github",
		Repo:         "o/r",
		PR:           ports.SCMPRObservation{URL: ladoMergePRURL, Number: 1, Title: "Fix checkout", SourceBranch: "orchestrator/mer-1/root", TargetBranch: "main"},
		CI:           ports.SCMCIObservation{Summary: string(domain.CIPassing)},
		Review:       ports.SCMReviewObservation{Decision: string(domain.ReviewApproved)},
		Mergeability: ports.SCMMergeabilityObservation{State: string(domain.MergeMergeable)},
	}
}

func readyLadoStoredPR() domain.PullRequest {
	return domain.PullRequest{
		URL: ladoMergePRURL, SessionID: "mer-1", Number: 1, Title: "Fix checkout", Provider: "github", Repo: "o/r",
		SourceBranch: "orchestrator/mer-1/root", TargetBranch: "main",
		CI: domain.CIPassing, Review: domain.ReviewApproved, Mergeability: domain.MergeMergeable,
	}
}

func ladoMergeManager(requestID string) (*Manager, *fakeStore, *openNoticeSink, *stubLadoMergeVerdicts) {
	st := newFakeStore()
	sink := &openNoticeSink{}
	m := New(st, nil, WithNotificationSink(sink))
	rec := working("mer-1")
	rec.ClientRequestID = requestID
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{readyLadoStoredPR()}
	verdicts := &stubLadoMergeVerdicts{}
	m.SetLadoMergeVerdicts(verdicts)
	return m, st, sink, verdicts
}

var (
	ladoReady = map[domain.SessionID]domain.LadoMergeVerdict{"mer-1": {Ready: true, State: domain.LadoTaskIntegrationPending}}
	ladoHeld  = map[domain.SessionID]domain.LadoMergeVerdict{"mer-1": {State: domain.LadoTaskValidating, Reason: domain.LadoCodeBaseOverlap}}
)

// With the PR facts unchanged, the notice follows the LADO verdict: sent,
// resolved when the base moves, sent again, and never two open (#115).
func TestReadyToMergeFollowsLadoVerdict(t *testing.T) {
	paths := map[string]func(*Manager) error{
		"scm observation": func(m *Manager) error { return m.ApplySCMObservation(ctx, "mer-1", readyLadoObservation()) },
		"lado event":      func(m *Manager) error { return m.RejudgeLadoMerge(ctx, []domain.SessionID{"mer-1"}) },
	}
	for name, apply := range paths {
		t.Run(name, func(t *testing.T) {
			m, _, sink, verdicts := ladoMergeManager("lado:entry-1/1")
			steps := []struct {
				verdicts map[domain.SessionID]domain.LadoMergeVerdict
				sent     int
				open     bool
			}{
				{ladoReady, 1, true},
				{ladoReady, 1, true},
				{ladoHeld, 1, false},
				{ladoReady, 2, true},
				{ladoReady, 2, true},
			}
			for i, step := range steps {
				verdicts.verdicts = step.verdicts
				if err := apply(m); err != nil {
					t.Fatal(err)
				}
				if len(sink.sent) != step.sent || sink.open[ladoMergePRURL] != step.open || len(sink.open) > 1 {
					t.Fatalf("step %d: sent %d open %v, want sent %d open %v", i, len(sink.sent), sink.open, step.sent, step.open)
				}
			}
		})
	}
}

// The notice built from stored facts carries what the SCM path's does.
func TestLadoEventNoticeMatchesSCMNotice(t *testing.T) {
	scm, _, scmSink, scmVerdicts := ladoMergeManager("lado:entry-1/1")
	scmVerdicts.verdicts = ladoReady
	if err := scm.ApplySCMObservation(ctx, "mer-1", readyLadoObservation()); err != nil {
		t.Fatal(err)
	}
	event, _, eventSink, eventVerdicts := ladoMergeManager("lado:entry-1/1")
	eventVerdicts.verdicts = ladoReady
	if err := event.RejudgeLadoMerge(ctx, []domain.SessionID{"mer-1"}); err != nil {
		t.Fatal(err)
	}
	if len(scmSink.sent) != 1 || len(eventSink.sent) != 1 {
		t.Fatalf("sent scm %d event %d, want one each", len(scmSink.sent), len(eventSink.sent))
	}
	want, got := scmSink.sent[0], eventSink.sent[0]
	want.CreatedAt, got.CreatedAt = time.Time{}, time.Time{}
	if got != want {
		t.Fatalf("event notice = %+v, want %+v", got, want)
	}
}

// A verdict read error holds back only a LADO worker's notice.
func TestReadyToMergeOnLadoVerdictReadError(t *testing.T) {
	plain, _, plainSink, plainVerdicts := ladoMergeManager("")
	plainVerdicts.err = errors.New("database is locked")
	if err := plain.ApplySCMObservation(ctx, "mer-1", readyLadoObservation()); err != nil {
		t.Fatal(err)
	}
	if len(plainSink.sent) != 1 || len(plainSink.resolved) != 0 {
		t.Fatalf("plain session sent %d resolved %d, want sent 1 resolved 0", len(plainSink.sent), len(plainSink.resolved))
	}

	lado, _, ladoSink, ladoVerdicts := ladoMergeManager("lado:entry-1/1")
	ladoVerdicts.verdicts = ladoReady
	if err := lado.ApplySCMObservation(ctx, "mer-1", readyLadoObservation()); err != nil {
		t.Fatal(err)
	}
	ladoVerdicts.err = errors.New("database is locked")
	if err := lado.ApplySCMObservation(ctx, "mer-1", readyLadoObservation()); err != nil {
		t.Fatal(err)
	}
	if len(ladoSink.sent) != 1 || ladoSink.open[ladoMergePRURL] {
		t.Fatalf("LADO session sent %d open %v, want its one notice resolved", len(ladoSink.sent), ladoSink.open)
	}
	if err := lado.RejudgeLadoMerge(ctx, []domain.SessionID{"mer-1"}); err == nil || len(ladoSink.sent) != 1 || ladoSink.open[ladoMergePRURL] {
		t.Fatalf("event path err %v sent %d open %v, want an error and no notice", err, len(ladoSink.sent), ladoSink.open)
	}
}

// The startup pass only resolves, and resolves nothing when it cannot read.
func TestResolveHeldLadoMerges(t *testing.T) {
	m, _, sink, verdicts := ladoMergeManager("lado:entry-1/1")
	verdicts.verdicts = ladoReady
	if err := m.ApplySCMObservation(ctx, "mer-1", readyLadoObservation()); err != nil {
		t.Fatal(err)
	}
	verdicts.verdicts, verdicts.err = ladoHeld, errors.New("database is locked")
	if err := m.ResolveHeldLadoMerges(ctx, []domain.SessionID{"mer-1"}); err == nil || !sink.open[ladoMergePRURL] {
		t.Fatalf("unreadable pass err %v open %v, want an error and the notice kept", err, sink.open)
	}
	verdicts.err = nil
	if err := m.ResolveHeldLadoMerges(ctx, []domain.SessionID{"mer-1"}); err != nil || sink.open[ladoMergePRURL] {
		t.Fatalf("pass err %v open %v, want the held notice resolved", err, sink.open)
	}
	verdicts.verdicts = ladoReady
	if err := m.ResolveHeldLadoMerges(ctx, []domain.SessionID{"mer-1"}); err != nil || len(sink.sent) != 1 {
		t.Fatalf("ready pass err %v sent %d, want nothing sent", err, len(sink.sent))
	}
}
