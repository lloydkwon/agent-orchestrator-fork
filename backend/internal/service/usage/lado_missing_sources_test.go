package usage

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

type ladoGivenUpStore struct {
	sources     []domain.UsageSourceRecord
	reactivated []int64
	finalizing  []int64
}

func (s *ladoGivenUpStore) ListGivenUpUsageSources(context.Context) ([]domain.UsageSourceRecord, error) {
	return s.sources, nil
}

func (s *ladoGivenUpStore) ReactivateUsageSource(_ context.Context, id int64, _ time.Time) (bool, error) {
	s.reactivated = append(s.reactivated, id)
	return true, nil
}

func (s *ladoGivenUpStore) UpdateUsageBindingState(
	_ context.Context, id int64, state domain.UsageBindingState, code string, _ time.Time,
) (bool, error) {
	if state != domain.UsageBindingFinalizing || code != "" {
		return false, os.ErrInvalid
	}
	s.finalizing = append(s.finalizing, id)
	return true, nil
}

// TestLadoRecheckGivenUpSourcesReactivatesReturnedFiles catches a given-up
// usage source staying abandoned after its transcript comes back (LADO fork,
// #116, LJY 224). A finished session's settled binding returns to finalizing so
// the watch list picks the source up again; a file that is still missing, or
// is not a regular file, is left alone.
func TestLadoRecheckGivenUpSourcesReactivatesReturnedFiles(t *testing.T) {
	dir := t.TempDir()
	returned := filepath.Join(dir, "returned.jsonl")
	finished := filepath.Join(dir, "finished.jsonl")
	mustNoError(t, os.WriteFile(returned, nil, 0o600))
	mustNoError(t, os.WriteFile(finished, nil, 0o600))
	store := &ladoGivenUpStore{sources: []domain.UsageSourceRecord{
		{ID: 1, BindingID: 10, ArtifactPath: returned, State: domain.UsageSourceError},
		{ID: 2, BindingID: 20, ArtifactPath: finished, State: domain.UsageSourceComplete},
		{ID: 3, BindingID: 30, ArtifactPath: filepath.Join(dir, "still-missing.jsonl"), State: domain.UsageSourceError},
		{ID: 4, BindingID: 40, ArtifactPath: dir, State: domain.UsageSourceComplete},
	}}
	var stats []string
	stat := func(path string) (fs.FileInfo, error) {
		stats = append(stats, path)
		return os.Stat(path)
	}

	if err := ladoRecheckGivenUpSources(context.Background(), store, stat, time.Now().UTC()); err != nil {
		t.Fatalf("recheck: %v", err)
	}
	if !equalInt64s(store.reactivated, []int64{1, 2}) {
		t.Fatalf("reactivated sources = %v, want [1 2]", store.reactivated)
	}
	if !equalInt64s(store.finalizing, []int64{20}) {
		t.Fatalf("bindings returned to finalizing = %v, want [20]", store.finalizing)
	}
	if len(stats) != len(store.sources) {
		t.Fatalf("stat calls = %v, want one per given-up source", stats)
	}
}

func equalInt64s(got, want []int64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
