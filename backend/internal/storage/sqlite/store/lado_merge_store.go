package store

// LADO fork: what LADO does with an approved PR head (GitHub issue #31,
// docs/LJY-PRD/adr/0015-merge-on-integration-approval.md). Each integration
// approval has one merge row, written in the approval's transaction
// (ApproveLadoIntegrations): the mode the developer chose, the
// recommendation and where LADO's merge stands.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// upsertLadoIntegrationMergeTx writes the merge row of approval a in the
// approval's transaction, a renewed approval's (#64) over its old one. An
// approval without a merge writes none.
func upsertLadoIntegrationMergeTx(ctx context.Context, q *gen.Queries, a domain.LadoIntegrationApproval) error {
	m := a.Merge
	if m == nil {
		return nil
	}
	if !m.Mode.Valid() || !ladoMergeStateValid(m.State) || (m.Recommended != "" && !m.Recommended.Valid()) {
		return fmt.Errorf("approve LADO integration: invalid merge %q in state %q", m.Mode, m.State)
	}
	reasons := m.Reasons
	if reasons == nil {
		reasons = []domain.LadoMergeReason{}
	}
	raw, err := json.Marshal(reasons)
	if err != nil {
		return fmt.Errorf("approve LADO integration: encode the recommendation: %w", err)
	}
	at := a.ApprovedAt.UTC()
	return q.UpsertLadoIntegrationMerge(ctx, gen.UpsertLadoIntegrationMergeParams{
		ApprovalID:         a.ID,
		ExecutionSessionID: string(a.ExecutionSessionID),
		PRURL:              a.PRURL,
		HeadSha:            a.HeadSHA,
		Mode:               string(m.Mode),
		RecommendedMode:    string(m.Recommended),
		RecommendationJson: string(raw),
		State:              string(m.State),
		CreatedAt:          at,
		UpdatedAt:          at,
	})
}

func ladoMergeStateValid(state domain.LadoMergeState) bool {
	for _, s := range domain.LadoMergeStates() {
		if s == state {
			return true
		}
	}
	return false
}

// LadoIntegrationMerge returns the merge of an integration approval, false
// for an approval without one.
func (s *Store) LadoIntegrationMerge(ctx context.Context, approvalID string) (domain.LadoIntegrationMerge, bool, error) {
	row, err := s.qr.GetLadoIntegrationMerge(ctx, approvalID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.LadoIntegrationMerge{}, false, nil
	case err != nil:
		return domain.LadoIntegrationMerge{}, false, fmt.Errorf("read LADO integration merge: %w", err)
	}
	m, err := ladoIntegrationMergeFromGen(row)
	return m, err == nil, err
}

// ListLadoIntegrationMergesByState returns up to limit merges in the given
// states whose approval still holds, oldest change first.
func (s *Store) ListLadoIntegrationMergesByState(ctx context.Context, states []domain.LadoMergeState, limit int) ([]domain.LadoIntegrationMerge, error) {
	if limit <= 0 || len(states) == 0 {
		return nil, nil
	}
	names := make([]string, len(states))
	for i, state := range states {
		names[i] = string(state)
	}
	rows, err := s.qr.ListLadoIntegrationMergesByState(ctx, gen.ListLadoIntegrationMergesByStateParams{States: names, MaxMerges: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("list LADO integration merges: %w", err)
	}
	merges := make([]domain.LadoIntegrationMerge, 0, len(rows))
	for _, row := range rows {
		m, err := ladoIntegrationMergeFromGen(row)
		if err != nil {
			return nil, err
		}
		merges = append(merges, m)
	}
	return merges, nil
}

// TransitionLadoIntegrationMerge moves a merge in one of from to to with its
// attempts and error, without secrets; a non-zero startedAt sets when LADO
// began to merge. It reports false when the merge was in none of from.
func (s *Store) TransitionLadoIntegrationMerge(ctx context.Context, approvalID string, from []domain.LadoMergeState, to domain.LadoMergeState, attempts int, errMsg string, startedAt, at time.Time) (bool, error) {
	if approvalID == "" || len(from) == 0 || at.IsZero() || !ladoMergeStateValid(to) {
		return false, errors.New("transition LADO integration merge: an approval, states and a time are required")
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	n, err := s.qw.TransitionLadoIntegrationMerge(ctx, gen.TransitionLadoIntegrationMergeParams{
		State:      string(to),
		Attempts:   int64(attempts),
		Error:      errMsg,
		StartedAt:  ladoNullTime(startedAt),
		UpdatedAt:  at.UTC(),
		ApprovalID: approvalID,
		FromStates: ladoMergeStateNames(from),
	})
	if err != nil {
		return false, fmt.Errorf("transition LADO integration merge: %w", err)
	}
	return n > 0, nil
}

// RequestLadoIntegrationMerge queues the merge of an approval the developer's
// Merge button asked for, from one of from, with the proof and the audit
// event in one transaction. It reports false, storing neither, when the
// merge was in none of from, and fails with domain.ErrLadoPresenceReplayed
// for a proof used before.
func (s *Store) RequestLadoIntegrationMerge(ctx context.Context, approvalID string, from []domain.LadoMergeState, proof domain.LadoPresenceProof, audit domain.LadoAuditEvent) (bool, error) {
	if approvalID == "" || len(from) == 0 || proof.Nonce == "" || audit.At.IsZero() {
		return false, errors.New("request LADO integration merge: an approval, states, a proof and a time are required")
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	moved := false
	err := s.inTx(ctx, "request LADO integration merge", func(q *gen.Queries) error {
		if err := insertLadoPresenceProof(ctx, q, proof); err != nil {
			return err
		}
		n, err := q.RequestLadoIntegrationMerge(ctx, gen.RequestLadoIntegrationMergeParams{
			RequestedBy: audit.Actor,
			ProofNonce:  sql.NullString{String: proof.Nonce, Valid: true},
			UpdatedAt:   audit.At.UTC(),
			ApprovalID:  approvalID,
			FromStates:  ladoMergeStateNames(from),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			// Roll the proof back: nothing was queued.
			return errLadoMergeNotRequestable
		}
		moved = true
		_, err = appendLadoAuditEventTx(ctx, q, audit)
		return err
	})
	if errors.Is(err, errLadoMergeNotRequestable) {
		return false, nil
	}
	if err != nil {
		return false, unwrapLadoSentinel(err)
	}
	return moved, nil
}

// errLadoMergeNotRequestable rolls back a merge request whose merge was not
// in a state the request may change.
var errLadoMergeNotRequestable = errors.New("the merge is not in a state the request may change")

func ladoMergeStateNames(states []domain.LadoMergeState) []string {
	names := make([]string, len(states))
	for i, state := range states {
		names[i] = string(state)
	}
	return names
}

// SetLadoProjectMergeDeploys stores whether a merge into the project's base
// branch is a deploy (#31), with the audit event, in one transaction; the
// change takes the event's time. A project without LADO settings gets them
// with LADO mode and the overlap wait off.
func (s *Store) SetLadoProjectMergeDeploys(ctx context.Context, projectID domain.ProjectID, on bool, event domain.LadoAuditEvent) error {
	if err := s.writeMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "set LADO project merge deploys", func(q *gen.Queries) error {
		if err := q.UpdateLadoProjectMergeDeploys(ctx, gen.UpdateLadoProjectMergeDeploysParams{
			ProjectID:    string(projectID),
			MergeDeploys: boolInt(on),
			UpdatedAt:    event.At.UTC(),
		}); err != nil {
			return err
		}
		_, err := appendLadoAuditEventTx(ctx, q, event)
		return err
	})
}

// attachLadoIntegrationMerges sets the merge of each approval that has one.
func (s *Store) attachLadoIntegrationMerges(ctx context.Context, approvals []domain.LadoIntegrationApproval) error {
	if len(approvals) == 0 {
		return nil
	}
	ids := make([]string, len(approvals))
	for i, a := range approvals {
		ids[i] = a.ID
	}
	rows, err := s.qr.ListLadoIntegrationMergesForApprovals(ctx, ids)
	if err != nil {
		return fmt.Errorf("list LADO integration merges: %w", err)
	}
	byID := make(map[string]domain.LadoIntegrationMerge, len(rows))
	for _, row := range rows {
		m, err := ladoIntegrationMergeFromGen(row)
		if err != nil {
			return err
		}
		byID[m.ApprovalID] = m
	}
	for i := range approvals {
		if m, ok := byID[approvals[i].ID]; ok {
			approvals[i].Merge = &m
		}
	}
	return nil
}

func ladoIntegrationMergeFromGen(row gen.LadoIntegrationMerge) (domain.LadoIntegrationMerge, error) {
	reasons := []domain.LadoMergeReason{}
	if err := json.Unmarshal([]byte(row.RecommendationJson), &reasons); err != nil {
		return domain.LadoIntegrationMerge{}, fmt.Errorf("decode LADO integration merge %s: %w", row.ApprovalID, err)
	}
	return domain.LadoIntegrationMerge{
		ApprovalID:         row.ApprovalID,
		ExecutionSessionID: domain.SessionID(row.ExecutionSessionID),
		PRURL:              row.PRURL,
		HeadSHA:            row.HeadSha,
		Mode:               domain.LadoMergeMode(row.Mode),
		Recommended:        domain.LadoMergeMode(row.RecommendedMode),
		Reasons:            reasons,
		State:              domain.LadoMergeState(row.State),
		Error:              row.Error,
		Attempts:           int(row.Attempts),
		StartedAt:          ladoTimeFromNull(row.StartedAt),
		UpdatedAt:          row.UpdatedAt.UTC(),
		RequestedBy:        row.RequestedBy,
		ProofNonce:         row.ProofNonce.String,
	}, nil
}
