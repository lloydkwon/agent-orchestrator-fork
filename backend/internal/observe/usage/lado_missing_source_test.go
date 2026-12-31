package usage

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	usagesvc "github.com/aoagents/agent-orchestrator/backend/internal/service/usage"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// LADO fork (#116, LJY 224): a usage transcript that stays missing must stop
// costing retries, discovery and warnings after a bounded number of attempts,
// settle a finished session's binding, and still be read if the file returns.

const ladoMissingTranscript = `{"type":"session_meta","payload":{"model_provider":"openai"}}` + "\n" +
	`{"type":"turn_context","payload":{"model":"gpt-test"}}` + "\n"

func ladoSeedMissingSource(
	t *testing.T,
	terminated bool,
) (*sqlite.Store, domain.UsageSourceRecord, domain.SessionID, string) {
	t.Helper()
	ctx := context.Background()
	store, source, path, now := seedCodexIngestionSource(t, t.TempDir())
	content := ladoMissingTranscript + string(codexTokenLine("2026-07-28T10:00:00Z", 100, 60, 0, 20, 5)) + "\n"
	mustNoError(t, os.WriteFile(path, []byte(content), 0o600))
	binding, ok, err := store.GetUsageSourceForIngestion(ctx, source.ID)
	mustNoError(t, err)
	if !ok {
		t.Fatal("seeded source not found")
	}
	if terminated {
		session, found, err := store.GetSession(ctx, binding.SessionID)
		mustNoError(t, err)
		if !found {
			t.Fatal("seeded session not found")
		}
		session.IsTerminated = true
		mustNoError(t, store.UpdateSession(ctx, session))
		if _, err := store.UpdateUsageBindingState(
			ctx, source.BindingID, domain.UsageBindingFinalizing, "", now,
		); err != nil {
			t.Fatal(err)
		}
	}
	// Moving the transcript away and back keeps its file identity, so the
	// source resumes at its cursor instead of being replaced.
	mustNoError(t, os.Rename(path, path+".gone"))
	return store, source, binding.SessionID, path
}

func ladoMissingIngestor(store ingestorStore) *Ingestor {
	return NewIngestor(store, IngestorConfig{
		Clock:            func() time.Time { return time.Now().UTC() },
		FinalizationWait: time.Nanosecond,
	})
}

func ladoReadSource(t *testing.T, store *sqlite.Store, id int64) domain.UsageSourceContext {
	t.Helper()
	got, ok, err := store.GetUsageSourceForIngestion(context.Background(), id)
	mustNoError(t, err)
	if !ok {
		t.Fatalf("source %d not found", id)
	}
	return got
}

// ladoIngestUntilGivenUp drives the missing source through the give-up limit
// and checks the result of every attempt.
func ladoIngestUntilGivenUp(t *testing.T, ingestor *Ingestor, sourceID int64) {
	t.Helper()
	ctx := context.Background()
	for attempt := int64(1); attempt < domain.UsageMissingSourceGiveUpFailures; attempt++ {
		result, err := ingestor.Ingest(ctx, sourceID)
		if err == nil || result.RetryAt == nil || result.GaveUp {
			t.Fatalf("attempt %d: result=%+v err=%v, want a scheduled retry", attempt, result, err)
		}
		if first := attempt == 1; result.Reconcile != first || result.MissingRetry == first {
			t.Fatalf("attempt %d: reconcile=%v quiet=%v, want discovery and a warning only on the first failure",
				attempt, result.Reconcile, result.MissingRetry)
		}
	}
	result, err := ingestor.Ingest(ctx, sourceID)
	if err != nil || result.RetryAt != nil || result.Reconcile || !result.GaveUp {
		t.Fatalf("attempt %d: result=%+v err=%v, want give-up without retry",
			domain.UsageMissingSourceGiveUpFailures, result, err)
	}
}

func TestLadoIngestorGivesUpMissingTranscriptOfLiveSession(t *testing.T) {
	store, source, _, _ := ladoSeedMissingSource(t, false)
	ingestor := ladoMissingIngestor(store)
	ladoIngestUntilGivenUp(t, ingestor, source.ID)

	gaveUp := ladoReadSource(t, store, source.ID)
	if gaveUp.Source.State != domain.UsageSourceError || !domain.UsageSourceGaveUp(gaveUp.Source) ||
		gaveUp.Source.FailureCount != domain.UsageMissingSourceGiveUpFailures {
		t.Fatalf("source after give-up = %+v, want watched error source without retry", gaveUp.Source)
	}
	if gaveUp.BindingState != domain.UsageBindingActive {
		t.Fatalf("live binding state = %s, want active", gaveUp.BindingState)
	}
	pending, err := store.HasPendingUsageDiscovery(context.Background())
	mustNoError(t, err)
	if pending {
		t.Fatal("given-up source kept usage discovery pending")
	}

	// Later wakeups while the file is still missing change nothing.
	for range 3 {
		result, err := ingestor.Ingest(context.Background(), source.ID)
		if err != nil || result != (IngestResult{}) {
			t.Fatalf("ingest after give-up: result=%+v err=%v, want an empty result", result, err)
		}
	}
	after := ladoReadSource(t, store, source.ID)
	if !after.Source.UpdatedAt.Equal(gaveUp.Source.UpdatedAt) ||
		after.Source.FailureCount != gaveUp.Source.FailureCount {
		t.Fatalf("source changed after give-up: before=%+v after=%+v", gaveUp.Source, after.Source)
	}
}

func TestLadoIngestorGiveUpSettlesFinishedSessionBinding(t *testing.T) {
	store, source, _, _ := ladoSeedMissingSource(t, true)
	ingestor := ladoMissingIngestor(store)
	ladoIngestUntilGivenUp(t, ingestor, source.ID)

	got := ladoReadSource(t, store, source.ID)
	if got.Source.State != domain.UsageSourceComplete || !domain.UsageSourceGaveUp(got.Source) {
		t.Fatalf("source after give-up = %+v, want complete artifact_missing without retry", got.Source)
	}
	if got.BindingState != domain.UsageBindingPartial {
		t.Fatalf("finished binding state = %s, want partial", got.BindingState)
	}
	watchable, err := store.ListWatchableUsageSources(context.Background())
	mustNoError(t, err)
	if len(watchable) != 0 {
		t.Fatalf("watchable sources after settling = %+v, want none", watchable)
	}
}

// TestLadoMissingTranscriptIsReadWhenItReturns catches a given-up source
// staying abandoned after its file comes back: the next reconcile must make it
// readable again, for a live and for a finished session.
func TestLadoMissingTranscriptIsReadWhenItReturns(t *testing.T) {
	for _, terminated := range []bool{false, true} {
		name := "live"
		if terminated {
			name = "finished"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store, source, sessionID, path := ladoSeedMissingSource(t, terminated)
			ingestor := ladoMissingIngestor(store)
			ladoIngestUntilGivenUp(t, ingestor, source.ID)
			assertTokenAggregate(t, store, sessionID, 0)

			mustNoError(t, os.Rename(path+".gone", path))
			collector := usagesvc.NewCollector(store, usagesvc.SourceRoots{}, nil)
			mustNoError(t, collector.ReconcileSources(ctx, 0))

			got := ladoReadSource(t, store, source.ID)
			if domain.UsageSourceGaveUp(got.Source) || got.Source.State != domain.UsageSourceActive {
				t.Fatalf("source after reconcile = %+v, want reactivated", got.Source)
			}
			if terminated && got.BindingState != domain.UsageBindingFinalizing {
				t.Fatalf("finished binding after reconcile = %s, want finalizing", got.BindingState)
			}
			ingestAllWatchable(ctx, t, store, ingestor)
			assertTokenAggregate(t, store, sessionID, 120)
		})
	}
}

// TestLadoCoordinatorStopsRetryingGivenUpSource catches the coordinator
// warning, rediscovering or rescheduling a missing source after the ingestor
// gave up on it.
func TestLadoCoordinatorStopsRetryingGivenUpSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.jsonl")
	store := &coordinatorTestStore{
		sources: []domain.UsageSourceRecord{watchableTestSource(7, path)},
	}
	watcher := newCoordinatorTestWatcher()
	var calls, reconciles atomic.Int64
	gaveUp := make(chan struct{}, 1)
	ingestor := coordinatorTestIngestor(func(context.Context, int64) (IngestResult, error) {
		retry := timePointer(time.Now().UTC())
		switch n := calls.Add(1); {
		case n == 1:
			return IngestResult{Reconcile: true, RetryAt: retry}, errors.New("artifact missing")
		case n < domain.UsageMissingSourceGiveUpFailures:
			return IngestResult{MissingRetry: true, RetryAt: retry}, errors.New("artifact missing")
		case n == domain.UsageMissingSourceGiveUpFailures:
			gaveUp <- struct{}{}
			return IngestResult{GaveUp: true}, nil
		default:
			return IngestResult{}, nil
		}
	})
	logs := &ladoLogBuffer{}
	cfg := CoordinatorConfig{
		Workers:    1,
		RetryDelay: 10 * time.Millisecond,
		Logger:     slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Reconcile: func(context.Context) error {
			reconciles.Add(1)
			return nil
		},
	}

	coordinator, cancel, done := startCoordinatorTest(t, store, ingestor, watcher, cfg)
	go coordinator.Flush(context.Background())
	waitForCoordinatorCalls(t, gaveUp, 1)
	// Several retry delays pass without another attempt.
	time.Sleep(200 * time.Millisecond)
	stopCoordinatorTest(t, cancel, done)

	if got := calls.Load(); got != domain.UsageMissingSourceGiveUpFailures {
		t.Fatalf("ingest calls = %d, want %d and none after giving up", got, domain.UsageMissingSourceGiveUpFailures)
	}
	if got := reconciles.Load(); got != 2 {
		t.Fatalf("reconciliation calls = %d, want startup plus the first missing failure", got)
	}
	warnings := logs.count("level=WARN", "source=7")
	if warnings != 2 {
		t.Fatalf("warnings = %d, want one for the first failure and one for giving up\n%s", warnings, logs.String())
	}
	if quiet := logs.count("level=DEBUG", "source=7"); quiet != int(domain.UsageMissingSourceGiveUpFailures)-2 {
		t.Fatalf("debug retries = %d, want %d\n%s", quiet, domain.UsageMissingSourceGiveUpFailures-2, logs.String())
	}
}

type ladoLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *ladoLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *ladoLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// count reports the log lines that hold every marker.
func (b *ladoLogBuffer) count(markers ...string) int {
	n := 0
	for _, line := range strings.Split(b.String(), "\n") {
		matched := line != ""
		for _, marker := range markers {
			matched = matched && strings.Contains(line, marker)
		}
		if matched {
			n++
		}
	}
	return n
}
