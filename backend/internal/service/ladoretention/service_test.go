package ladoretention

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

func TestSetSettings(t *testing.T) {
	on := func(event, output int) domain.LadoChatRetention {
		return domain.LadoChatRetention{Enabled: true, EventDays: event, OutputDays: output}
	}
	off := func(event, output int) domain.LadoChatRetention {
		return domain.LadoChatRetention{EventDays: event, OutputDays: output}
	}
	for name, tc := range map[string]struct {
		from   domain.LadoChatRetention
		change SettingsChange
		want   domain.LadoChatRetention
		code   string
		audits int
	}{
		"turn on":                         {off(14, 30), SettingsChange{Enabled: ptr(true), Confirm: true}, on(14, 30), "", 1},
		"turn on without confirm":         {off(14, 30), SettingsChange{Enabled: ptr(true)}, off(14, 30), CodeConfirmRequired, 0},
		"turn off":                        {on(14, 30), SettingsChange{Enabled: ptr(false)}, off(14, 30), "", 1},
		"on already":                      {on(14, 30), SettingsChange{Enabled: ptr(true)}, on(14, 30), "", 0},
		"shorter while off":               {off(14, 30), SettingsChange{EventDays: ptr(7)}, off(7, 30), "", 1},
		"shorter while on":                {on(14, 30), SettingsChange{OutputDays: ptr(29), Confirm: true}, on(14, 29), "", 1},
		"shorter while on without":        {on(14, 30), SettingsChange{OutputDays: ptr(29)}, on(14, 30), CodeConfirmRequired, 0},
		"shorter events while on without": {on(14, 30), SettingsChange{EventDays: ptr(13), OutputDays: ptr(40)}, on(14, 30), CodeConfirmRequired, 0},
		"longer while on":                 {on(14, 30), SettingsChange{EventDays: ptr(365), OutputDays: ptr(31)}, on(365, 31), "", 1},
		"too short":                       {off(14, 30), SettingsChange{EventDays: ptr(6), Confirm: true}, off(14, 30), CodeInvalid, 0},
		"too long":                        {off(14, 30), SettingsChange{OutputDays: ptr(366), Confirm: true}, off(14, 30), CodeInvalid, 0},
		"nothing":                         {off(14, 30), SettingsChange{}, off(14, 30), "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.settings = tc.from
			view, err := f.SetSettings(context.Background(), tc.change)
			if tc.code != "" {
				wantCode(t, err, apierr.KindInvalid, tc.code)
			} else if err != nil || view.Settings != tc.want {
				t.Fatalf("settings = %+v, %v, want %+v", view.Settings, err, tc.want)
			}
			if f.store.settings != tc.want || len(f.store.audits) != tc.audits {
				t.Fatalf("stored %+v with audits %v", f.store.settings, f.store.audits)
			}
		})
	}
}

func TestUnconfirmedRequestsChangeNothing(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": manyBatches(1, 1, 0)}
	f.run(t)
	_, err := f.Clean(context.Background(), false)
	wantCode(t, err, apierr.KindInvalid, CodeConfirmRequired)
	_, err = f.RequestCompact(context.Background(), false)
	wantCode(t, err, apierr.KindInvalid, CodeConfirmRequired)
	if view := f.wait(t); view.Job != nil || view.Settings != domain.DefaultLadoChatRetention() || view.LastClean != nil ||
		len(f.store.writes)+len(f.store.audits)+len(f.store.saved)+len(f.store.reads) != 0 {
		t.Fatalf("unconfirmed requests changed %+v", f.store)
	}
}

// The loop runs its first clean after five minutes and then one every ten.
func TestLoopRunsAutomaticCleans(t *testing.T) {
	f := newFixture(t)
	f.store.settings.Enabled = true
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": {{through: 1, rows: 1}}}
	ctx, cancel := context.WithCancel(context.Background())
	var waits []time.Duration
	f.sleep = func(ctx context.Context, d time.Duration) {
		if d < time.Minute {
			return
		}
		waits = append(waits, d)
		if len(waits) == 3 {
			cancel()
		}
	}
	f.Start(ctx)
	<-ctx.Done()
	f.Wait()
	if want := []time.Duration{5 * time.Minute, 10 * time.Minute, 10 * time.Minute}; !slices.Equal(waits, want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	if len(f.store.writes) != 1 || f.store.lastRun(domain.LadoRetentionRunClean).Outcome != domain.LadoRetentionCompleted {
		t.Fatalf("writes = %v, results %+v", f.store.writes, f.store.saved)
	}
}

func TestRequestAndCancelCompact(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	view, err := f.RequestCompact(ctx, true)
	if err != nil || view.Settings.CompactRequestedAt == nil || view.Compact.Reason != "" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	if view, err = f.CancelCompact(ctx); err != nil || view.Settings.CompactRequestedAt != nil {
		t.Fatalf("view = %+v, %v", view, err)
	}
	if _, err := f.CancelCompact(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{AuditCompactRequested, AuditCompactCancelled}; !slices.Equal(f.store.audits, want) {
		t.Fatalf("audits = %v, want %v", f.store.audits, want)
	}
	if slices.Contains(f.store.calls, "compact") {
		t.Fatal("a request compacted while the daemon runs")
	}
}

const livePages = (int64(domain.LadoCompactMaxLiveBytes) + 4096) / 4096

// refusals are the states in which the file cannot be made smaller.
var refusals = map[string]struct {
	pages  int64
	free   uint64
	freeOK error
	reason string
	kind   apierr.Kind
	code   string
}{
	"too large":    {livePages, 1 << 40, nil, domain.LadoCompactReasonTooLarge, apierr.KindConflict, CodeCompactTooLarge},
	"disk low":     {1000, 2*1000*4096 + 1<<30 - 1, nil, domain.LadoCompactReasonDiskLow, apierr.KindConflict, CodeCompactDiskLow},
	"disk unknown": {1000, 0, errors.New("no such disk"), CompactReasonDiskUnknown, apierr.KindInternal, CodeLoadFailed},
}

func TestCompactIsRefused(t *testing.T) {
	for name, tc := range refusals {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.deps.FreeDisk = func(string) (uint64, error) { return tc.free, tc.freeOK }
			f.store.size = domain.LadoDBSize{PageSize: 4096, PageCount: tc.pages}
			_, err := f.RequestCompact(context.Background(), true)
			wantCode(t, err, tc.kind, tc.code)
			view, err := f.View(context.Background())
			if err != nil || view.Compact.Reason != tc.reason || view.Settings.CompactRequestedAt != nil || len(f.store.audits) != 0 {
				t.Fatalf("view = %+v, %v", view, err)
			}

			// The same checks hold right before it runs.
			f.store.settings.CompactRequestedAt = ptr(f.clock.Now())
			f.CompactAtStartup(context.Background())
			run := f.store.lastRun(domain.LadoRetentionRunCompact)
			if tc.freeOK != nil {
				if run.Outcome != domain.LadoRetentionFailed || run.Reason != "no such disk" {
					t.Fatalf("result = %+v", run)
				}
			} else if run.Outcome != domain.LadoRetentionRefused || run.Reason != tc.reason {
				t.Fatalf("result = %+v", run)
			}
			if f.store.settings.CompactRequestedAt != nil || slices.Contains(f.store.calls, "compact") {
				t.Fatalf("calls = %v", f.store.calls)
			}
		})
	}
}

func TestCompactAtStartup(t *testing.T) {
	smaller := domain.LadoDBCompaction{Vacuumed: true, After: domain.LadoDBSize{PageSize: 4096, PageCount: 900, AutoVacuum: 2}}
	for name, tc := range map[string]struct {
		compact func(ctx context.Context, stop context.CancelFunc) (domain.LadoDBCompaction, error)
		outcome domain.LadoRetentionRunOutcome
		reason  string
		after   int64
	}{
		"completed": {func(context.Context, context.CancelFunc) (domain.LadoDBCompaction, error) { return smaller, nil },
			domain.LadoRetentionCompleted, "", 900 * 4096},
		"stopped": {func(ctx context.Context, stop context.CancelFunc) (domain.LadoDBCompaction, error) {
			stop()
			<-ctx.Done()
			return domain.LadoDBCompaction{}, ctx.Err()
		}, domain.LadoRetentionStopped, "", 1000 * 4096},
		"timed out": {func(ctx context.Context, _ context.CancelFunc) (domain.LadoDBCompaction, error) {
			<-ctx.Done()
			return domain.LadoDBCompaction{}, ctx.Err()
		}, domain.LadoRetentionTimedOut, "", 1000 * 4096},
		"failed": {func(context.Context, context.CancelFunc) (domain.LadoDBCompaction, error) {
			return domain.LadoDBCompaction{}, errors.New("disk full")
		}, domain.LadoRetentionFailed, "disk full", 1000 * 4096},
		"failed after": {func(context.Context, context.CancelFunc) (domain.LadoDBCompaction, error) {
			return smaller, errors.New("remove temporary folder")
		}, domain.LadoRetentionFailed, "remove temporary folder", 900 * 4096},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.compactTimeout = 20 * time.Millisecond
			f.store.settings.CompactRequestedAt = ptr(f.clock.Now())
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			f.store.compact = func(ctx context.Context) (domain.LadoDBCompaction, error) { return tc.compact(ctx, stop) }
			f.CompactAtStartup(ctx)
			run := f.store.lastRun(domain.LadoRetentionRunCompact)
			if run.Outcome != tc.outcome || run.Reason != tc.reason || run.StartedBy != domain.LadoRetentionStartedStartup ||
				run.DBBytesBefore != 1000*4096 || run.DBBytesAfter != tc.after {
				t.Fatalf("result = %+v", run)
			}
			// The request is gone and the interrupted result stored before it
			// starts, so a daemon that dies in it does not try again.
			want := []string{"remove", "take", "save interrupted", "compact", "save " + string(tc.outcome)}
			if !slices.Equal(f.store.calls, want) {
				t.Fatalf("calls = %v, want %v", f.store.calls, want)
			}
			if want := []string{AuditCompactTaken, AuditCompactFinished}; !slices.Equal(f.store.audits, want) {
				t.Fatalf("audits = %v, want %v", f.store.audits, want)
			}
			// The next start has nothing to do.
			f.store.calls = nil
			f.CompactAtStartup(context.Background())
			if want := []string{"remove"}; !slices.Equal(f.store.calls, want) {
				t.Fatalf("calls of the next start = %v, want %v", f.store.calls, want)
			}
		})
	}
}
