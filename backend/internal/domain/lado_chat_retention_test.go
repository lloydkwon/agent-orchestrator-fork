package domain

import (
	"errors"
	"testing"
	"time"
)

func TestLadoChatRetentionValidate(t *testing.T) {
	settings := DefaultLadoChatRetention()
	if settings.Enabled || settings.EventDays != 14 || settings.OutputDays != 30 || settings.CompactRequestedAt != nil {
		t.Fatalf("defaults = %+v, want off, 14 and 30 days, nothing requested", settings)
	}
	for _, tc := range []struct {
		events, outputs int
		ok              bool
	}{{14, 30, true}, {7, 365, true}, {365, 7, true}, {6, 30, false}, {366, 30, false}, {14, 6, false}, {14, 366, false}, {0, 0, false}} {
		settings.EventDays, settings.OutputDays = tc.events, tc.outputs
		if err := settings.Validate(); (err == nil) != tc.ok || (!tc.ok && !errors.Is(err, ErrLadoChatRetentionInvalid)) {
			t.Errorf("%d and %d days = %v, want ok %t", tc.events, tc.outputs, err, tc.ok)
		}
	}
}

func TestLadoChatRetentionBoundary(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	period := now.AddDate(0, 0, -14)
	older, newer := period.Add(-time.Hour), period.Add(time.Hour)
	for name, tc := range map[string]struct {
		protection LadoChatRetentionProtection
		want       time.Time
	}{
		"no protected turn":       {LadoChatRetentionProtection{}, period},
		"both inside the period":  {LadoChatRetentionProtection{OpenSince: newer, LastSentAt: newer}, period},
		"an old open turn":        {LadoChatRetentionProtection{OpenSince: older, LastSentAt: newer}, older},
		"an old last sent turn":   {LadoChatRetentionProtection{LastSentAt: older}, older},
		"the earlier of both":     {LadoChatRetentionProtection{OpenSince: older, LastSentAt: older.Add(-time.Hour)}, older.Add(-time.Hour)},
		"a turn in another zone":  {LadoChatRetentionProtection{OpenSince: older.In(time.FixedZone("KST", 9*3600))}, older},
		"a turn at the boundary":  {LadoChatRetentionProtection{OpenSince: period}, period},
		"only an open turn, late": {LadoChatRetentionProtection{OpenSince: now}, period},
	} {
		if got := tc.protection.Boundary(now, 14); !got.Equal(tc.want) {
			t.Errorf("%s: boundary = %s, want %s", name, got, tc.want)
		}
	}
}

func TestLadoRetentionRules(t *testing.T) {
	for _, tc := range []struct {
		method, id string
		want       LadoRetentionEventAction
	}{
		{"turn.started", "", LadoRetentionEventKeep},
		{"turn.completed", "acp-host:t:1", LadoRetentionEventKeep},
		{"turn.completed", "acp-history:d", LadoRetentionEventKeep},
		{"message.delta", "", LadoRetentionEventDelete},
		{"message.delta", "acp-host:t:2", LadoRetentionEventDelete},
		{"message.delta", "acp-history:d", LadoRetentionEventClear},
		{"message.delta", "acp-hosted", LadoRetentionEventClear},
		{"activity.completed", "codex-item-1", LadoRetentionEventClear},
	} {
		if got := LadoRetentionEventActionFor(tc.method, tc.id); got != tc.want {
			t.Errorf("event %q %q = %d, want %d", tc.method, tc.id, got, tc.want)
		}
	}

	clears := map[ActivityKind]bool{ActivityKindCommand: true, ActivityKindFileChange: true, ActivityKindMCPTool: true}
	for _, kind := range []ActivityKind{ActivityKindCommand, ActivityKindFileChange, ActivityKindPlan, ActivityKindReasoning,
		ActivityKindApproval, ActivityKindUsage, ActivityKindError, ActivityKindSystem, ActivityKindMCPTool,
		ActivityKindAutoReview, ActivityKindUserInput} {
		for _, detail := range []LadoRetentionDetail{LadoRetentionDetailInvalid, LadoRetentionDetailPlain, LadoRetentionDetailNestedAgent} {
			want := clears[kind] && detail == LadoRetentionDetailPlain
			if got := LadoRetentionClearsStreamedText(kind, detail); got != want {
				t.Errorf("streamed text of %s, detail %d = %t, want %t", kind, detail, got, want)
			}
		}
	}

	for status, want := range map[ActivityStatus]bool{
		ActivityStatusRunning: false, ActivityStatusPending: false, ActivityStatusCompleted: true, ActivityStatusRecovered: true,
		ActivityStatusFailed: true, ActivityStatusCancelled: true, ActivityStatusResolved: true,
	} {
		if got := LadoRetentionActivityDone(status); got != want {
			t.Errorf("done %s = %t, want %t", status, got, want)
		}
	}
}

func TestCheckLadoCompact(t *testing.T) {
	const gib = int64(1 << 30)
	pages := func(total, free int64) LadoDBSize {
		return LadoDBSize{PageSize: 4096, PageCount: total / 4096, FreelistCount: free / 4096}
	}
	for name, tc := range map[string]struct {
		size   LadoDBSize
		free   uint64
		want   error
		reason string
	}{
		"fits":                       {pages(11*gib, 8*gib), uint64(7 * gib), nil, ""},
		"one byte of disk short":     {pages(11*gib, 8*gib), uint64(7*gib) - 1, ErrLadoCompactDiskLow, LadoCompactReasonDiskLow},
		"exactly the limit":          {pages(6*gib, 0), uint64(13 * gib), nil, ""},
		"a page over the limit":      {pages(6*gib+4096, 0), uint64(100 * gib), ErrLadoCompactTooLarge, LadoCompactReasonTooLarge},
		"before any clean":           {pages(11*gib, 0), uint64(100 * gib), ErrLadoCompactTooLarge, LadoCompactReasonTooLarge},
		"an empty file, a full disk": {pages(0, 0), 0, ErrLadoCompactDiskLow, LadoCompactReasonDiskLow},
	} {
		err := CheckLadoCompact(tc.size, tc.free)
		if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) || LadoCompactReason(err) != tc.reason {
			t.Errorf("%s = %v (%q), want %v (%q)", name, err, LadoCompactReason(err), tc.want, tc.reason)
		}
	}
	if got := LadoCompactReason(errors.New("other")); got != "" {
		t.Errorf("reason of another error = %q", got)
	}
}
