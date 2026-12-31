package usage

import (
	"context"
	"io/fs"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// ladoMissingSourceStore is all the given-up recheck may use. It holds no
// session reads, so the recheck stays cheap on a large sessions table (LADO
// fork, #116, LJY 224).
type ladoMissingSourceStore interface {
	ListGivenUpUsageSources(context.Context) ([]domain.UsageSourceRecord, error)
	ReactivateUsageSource(context.Context, int64, time.Time) (bool, error)
	UpdateUsageBindingState(context.Context, int64, domain.UsageBindingState, string, time.Time) (bool, error)
}

// ladoRecheckGivenUpSources reactivates each source that ingestion stopped
// retrying once its transcript is a regular file again. A complete source
// belongs to a finished session whose binding settled on give-up, so the
// binding returns to finalizing and the next watch-list read picks the source
// up. It stats only the given-up paths.
func ladoRecheckGivenUpSources(
	ctx context.Context,
	store ladoMissingSourceStore,
	stat func(string) (fs.FileInfo, error),
	now time.Time,
) error {
	sources, err := store.ListGivenUpUsageSources(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := stat(source.ArtifactPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if _, err := store.ReactivateUsageSource(ctx, source.ID, now); err != nil {
			errs = append(errs, err)
			continue
		}
		if source.State == domain.UsageSourceComplete {
			if _, err := store.UpdateUsageBindingState(
				ctx, source.BindingID, domain.UsageBindingFinalizing, "", now,
			); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
