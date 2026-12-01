package usage

// LADO fork (#63): upstream #8097 dropped the per-session usage summary
// (SummaryReader.Get) with the endpoint that read it. LADO's task usage
// (service/ladousage) still adds a task's sessions up, so this reads one
// session's totals the way Get did: the session's models without Claude's
// "<synthetic>" one, their tokens added up (unknown once a model does not
// report one), the estimated cost by the same coverage rules as the dashboard
// (estimatedCost), and the session's incomplete flag from the dashboard's
// batched read.

import (
	"context"
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

type ladoSessionUsageStore interface {
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
	ListUsageModelAggregates(ctx context.Context, sessionID domain.SessionID) ([]domain.UsageModelAggregate, error)
	ListCompactSessionUsageAggregates(ctx context.Context, projectID domain.ProjectID) ([]domain.CompactSessionUsageAggregate, error)
}

// LadoSessionUsageReader reads one session's usage for LADO's task usage.
type LadoSessionUsageReader struct{ store ladoSessionUsageStore }

// NewLadoSessionUsageReader makes the reader.
func NewLadoSessionUsageReader(store ladoSessionUsageStore) *LadoSessionUsageReader {
	return &LadoSessionUsageReader{store: store}
}

// Get returns sessionID's usage. A session AO does not have is an apierr
// NotFound.
func (r *LadoSessionUsageReader) Get(ctx context.Context, sessionID domain.SessionID) (domain.LadoSessionUsage, error) {
	if r == nil || r.store == nil {
		return domain.LadoSessionUsage{}, fmt.Errorf("usage summary store is unavailable")
	}
	session, ok, err := r.store.GetSession(ctx, sessionID)
	if err != nil {
		return domain.LadoSessionUsage{}, err
	}
	if !ok {
		return domain.LadoSessionUsage{}, apierr.NotFound("SESSION_NOT_FOUND", "Unknown session")
	}
	models, err := r.store.ListUsageModelAggregates(ctx, sessionID)
	if err != nil {
		return domain.LadoSessionUsage{}, err
	}
	visible := make([]domain.UsageModelAggregate, 0, len(models))
	for _, model := range models {
		if !strings.EqualFold(strings.TrimSpace(model.ModelID), "<synthetic>") {
			visible = append(visible, model)
		}
	}
	out := domain.LadoSessionUsage{SessionID: sessionID}
	if out.Incomplete, err = r.incomplete(ctx, session); err != nil {
		return domain.LadoSessionUsage{}, err
	}
	if len(visible) == 0 {
		return out, nil
	}
	var costs domain.UsageCostAggregate
	for _, model := range visible {
		if err := ladoAddCosts(&costs, model.Cost); err != nil {
			return domain.LadoSessionUsage{}, err
		}
	}
	if out.EstimatedCost, err = estimatedCost(costs); err != nil {
		return domain.LadoSessionUsage{}, err
	}
	out.InputTokens = ladoAddMetric(visible, func(m domain.UsageModelAggregate) *int64 { return m.Tokens.InputTokens })
	out.CachedInputTokens = ladoAddMetric(visible, func(m domain.UsageModelAggregate) *int64 { return m.Tokens.CachedInputTokens })
	out.OutputTokens = ladoAddMetric(visible, func(m domain.UsageModelAggregate) *int64 { return m.Tokens.OutputTokens })
	return out, nil
}

// incomplete reads the session's flag from its project's batched rows; a
// session with no usage row is complete.
func (r *LadoSessionUsageReader) incomplete(ctx context.Context, session domain.SessionRecord) (bool, error) {
	rows, err := r.store.ListCompactSessionUsageAggregates(ctx, session.ProjectID)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.SessionID == session.ID {
			return row.Incomplete, nil
		}
	}
	return false, nil
}

// ladoAddCosts adds src to dst field by field, refusing an invalid aggregate
// and an overflow.
func ladoAddCosts(dst *domain.UsageCostAggregate, src domain.UsageCostAggregate) error {
	if err := validateUsageCostAggregate(src); err != nil {
		return err
	}
	fields := []struct {
		name string
		dst  *int64
		src  int64
	}{
		{"cost event count", &dst.EventCount, src.EventCount},
		{"priced event count", &dst.PricedEventCount, src.PricedEventCount},
		{"priced total cost", &dst.PricedTotalNanos, src.PricedTotalNanos},
		{"observed cost event count", &dst.ObservedCostEventCount, src.ObservedCostEventCount},
		{"inferred cost event count", &dst.InferredCostEventCount, src.InferredCostEventCount},
		{"known input count", &dst.KnownInputCount, src.KnownInputCount},
		{"known input cost", &dst.KnownInputNanos, src.KnownInputNanos},
		{"unpriced known input cost", &dst.UnpricedKnownInputNanos, src.UnpricedKnownInputNanos},
		{"known cached input count", &dst.KnownCachedInputCount, src.KnownCachedInputCount},
		{"known cached input cost", &dst.KnownCachedInputNanos, src.KnownCachedInputNanos},
		{"unpriced known cached input cost", &dst.UnpricedKnownCachedInputNanos, src.UnpricedKnownCachedInputNanos},
		{"known output count", &dst.KnownOutputCount, src.KnownOutputCount},
		{"known output cost", &dst.KnownOutputNanos, src.KnownOutputNanos},
		{"unpriced known output cost", &dst.UnpricedKnownOutputNanos, src.UnpricedKnownOutputNanos},
	}
	for _, field := range fields {
		value, err := checkedUsageAdd(field.name, *field.dst, field.src)
		if err != nil {
			return err
		}
		*field.dst = value
	}
	return nil
}

// ladoAddMetric adds one token count over models; nil when any model does not
// report it.
func ladoAddMetric(models []domain.UsageModelAggregate, metric func(domain.UsageModelAggregate) *int64) *int64 {
	var total int64
	for _, model := range models {
		value := metric(model)
		if value == nil {
			return nil
		}
		total += *value
	}
	return &total
}
