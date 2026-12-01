package store

// LADO fork: relays of developer instructions to running workers (issue #49,
// docs/LJY-PRD/adr/0011-worker-relay.md). The relay service records each
// relay as sending before it delivers the message and marks it delivered or
// failed afterwards. It reads a task's executions of every role, with whether
// each session ended and its activity, to pick the worker. A terminal
// orchestrator's relay is recorded as awaiting the developer's confirmation
// (issue #41); a confirmation stores its presence proof with the move to
// sending, and a rejection or an expiry closes it, each with its audit event
// in the same transaction.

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

// InsertLadoRelay records r at r.CreatedAt: as sending, or as awaiting the
// developer's confirmation until r.ConfirmBy when r needs one (issue #41).
// Its failure, delivery, confirmation and closing are not written;
// MarkLadoRelayDelivered, MarkLadoRelayFailed, ConfirmLadoRelay and
// CloseLadoRelay set them.
func (s *Store) InsertLadoRelay(ctx context.Context, r domain.LadoRelay) error {
	if r.ID == "" || r.TaskID == "" || r.CreatedAt.IsZero() {
		return errors.New("insert LADO relay: an id, a task and a time are required")
	}
	state := domain.LadoRelaySending
	if r.NeedsConfirmation() {
		state = domain.LadoRelayAwaitingConfirmation
		if r.EvidenceMessageID != "" || !r.EvidenceAt.IsZero() {
			return errors.New("insert LADO relay: a relay awaiting confirmation names no developer message")
		}
	} else if r.EvidenceMessageID == "" || r.EvidenceAt.IsZero() {
		return errors.New("insert LADO relay: the developer message and its time are required")
	}
	reasons := r.OutsidePlanReasons
	if reasons == nil {
		reasons = []string{}
	}
	reasonsJSON, err := json.Marshal(reasons)
	if err != nil {
		return fmt.Errorf("insert LADO relay: encode outside-plan reasons: %w", err)
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.writeMu.Unlock()
	if err := s.qw.InsertLadoRelay(ctx, gen.InsertLadoRelayParams{
		ID:                     string(r.ID),
		TaskID:                 string(r.TaskID),
		ProjectID:              string(r.ProjectID),
		OrchestratorSessionID:  string(r.OrchestratorSessionID),
		WorkerSessionID:        string(r.WorkerSessionID),
		WorkerRole:             r.WorkerRole,
		PartID:                 r.PartID,
		Instruction:            r.Instruction,
		Evidence:               r.Evidence,
		EvidenceMessageID:      r.EvidenceMessageID,
		EvidenceAt:             ladoNullTime(r.EvidenceAt),
		BeyondEvidence:         ladoBool(r.BeyondEvidence),
		OutsidePlan:            ladoBool(r.OutsidePlan),
		OutsidePlanReasonsJson: string(reasonsJSON),
		State:                  string(state),
		CreatedAt:              r.CreatedAt.UTC(),
		ConfirmBy:              ladoNullTime(r.ConfirmBy),
	}); err != nil {
		return fmt.Errorf("insert LADO relay: %w", err)
	}
	return nil
}

// MarkLadoRelayDelivered marks a sending relay delivered at at. It reports
// false, writing nothing, for a relay that is unknown or no longer sending.
func (s *Store) MarkLadoRelayDelivered(ctx context.Context, id domain.LadoRelayID, at time.Time) (bool, error) {
	if at.IsZero() {
		return false, errors.New("mark LADO relay delivered: a time is required")
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	n, err := s.qw.MarkLadoRelayDelivered(ctx, gen.MarkLadoRelayDeliveredParams{
		DeliveredAt: ladoNullTime(at),
		ID:          string(id),
	})
	if err != nil {
		return false, fmt.Errorf("mark LADO relay delivered: %w", err)
	}
	return n == 1, nil
}

// MarkLadoRelayFailed marks a sending relay failed for failure. It reports
// false, writing nothing, for a relay that is unknown or no longer sending.
func (s *Store) MarkLadoRelayFailed(ctx context.Context, id domain.LadoRelayID, failure string) (bool, error) {
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	n, err := s.qw.MarkLadoRelayFailed(ctx, gen.MarkLadoRelayFailedParams{Failure: failure, ID: string(id)})
	if err != nil {
		return false, fmt.Errorf("mark LADO relay failed: %w", err)
	}
	return n == 1, nil
}

// ConfirmLadoRelay moves a relay awaiting the developer's confirmation on to
// sending with the presence proof that confirmed it and its audit event, in
// one transaction; the confirmation takes the event's time and actor. It
// reports false, writing nothing, for a relay that is unknown, no longer
// awaiting or past its deadline at that time, and
// domain.ErrLadoPresenceReplayed for a proof used before.
func (s *Store) ConfirmLadoRelay(ctx context.Context, id domain.LadoRelayID, proof domain.LadoPresenceProof, audit domain.LadoAuditEvent) (bool, error) {
	if id == "" || proof.Nonce == "" || audit.At.IsZero() || audit.Actor == "" {
		return false, errors.New("confirm LADO relay: a relay, a proof, a time and an actor are required")
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	err := s.inTx(ctx, "confirm LADO relay", func(q *gen.Queries) error {
		if err := insertLadoPresenceProof(ctx, q, proof); err != nil {
			return err
		}
		n, err := q.ConfirmLadoRelay(ctx, gen.ConfirmLadoRelayParams{
			ConfirmedAt:       ladoNullTime(audit.At),
			ConfirmedBy:       audit.Actor,
			ConfirmProofNonce: sql.NullString{String: proof.Nonce, Valid: true},
			ID:                string(id),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			// Roll the proof back: nothing was confirmed.
			return errLadoRelayNotAwaiting
		}
		_, err = appendLadoAuditEventTx(ctx, q, audit)
		return err
	})
	if errors.Is(err, errLadoRelayNotAwaiting) {
		return false, nil
	}
	if err != nil {
		return false, unwrapLadoSentinel(err)
	}
	return true, nil
}

// CloseLadoRelay closes a relay awaiting the developer's confirmation as
// rejected or expired with its audit event, in one transaction; the closing
// takes the event's time and actor. It reports false, writing nothing, for a
// relay that is unknown or no longer awaiting.
func (s *Store) CloseLadoRelay(ctx context.Context, id domain.LadoRelayID, state domain.LadoRelayState, audit domain.LadoAuditEvent) (bool, error) {
	if state != domain.LadoRelayRejected && state != domain.LadoRelayExpired {
		return false, fmt.Errorf("close LADO relay: %q is not a closing state", state)
	}
	if id == "" || audit.At.IsZero() || audit.Actor == "" {
		return false, errors.New("close LADO relay: a relay, a time and an actor are required")
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	err := s.inTx(ctx, "close LADO relay", func(q *gen.Queries) error {
		n, err := q.CloseLadoRelay(ctx, gen.CloseLadoRelayParams{
			State:    string(state),
			ClosedAt: ladoNullTime(audit.At),
			ClosedBy: audit.Actor,
			ID:       string(id),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return errLadoRelayNotAwaiting
		}
		_, err = appendLadoAuditEventTx(ctx, q, audit)
		return err
	})
	if errors.Is(err, errLadoRelayNotAwaiting) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// errLadoRelayNotAwaiting rolls back a confirmation or a closing of a relay
// that no longer awaits one.
var errLadoRelayNotAwaiting = errors.New("the relay no longer awaits a confirmation")

// LadoRelaysAwaiting lists every relay awaiting the developer's
// confirmation, the one that expires first first.
func (s *Store) LadoRelaysAwaiting(ctx context.Context) ([]domain.LadoRelay, error) {
	rows, err := s.qr.ListLadoRelaysAwaiting(ctx)
	if err != nil {
		return nil, fmt.Errorf("read LADO relays awaiting confirmation: %w", err)
	}
	relays := make([]domain.LadoRelay, 0, len(rows))
	for _, row := range rows {
		relays = append(relays, ladoRelayFromGen(row))
	}
	return relays, nil
}

// LadoRelay reads one relay; false when it does not exist.
func (s *Store) LadoRelay(ctx context.Context, id domain.LadoRelayID) (domain.LadoRelay, bool, error) {
	row, err := s.qr.GetLadoRelay(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LadoRelay{}, false, nil
	}
	if err != nil {
		return domain.LadoRelay{}, false, fmt.Errorf("read LADO relay: %w", err)
	}
	return ladoRelayFromGen(row), true, nil
}

// LadoRelaysByTask lists a task's relays, newest first.
func (s *Store) LadoRelaysByTask(ctx context.Context, taskID domain.LadoTaskID) ([]domain.LadoRelay, error) {
	rows, err := s.qr.ListLadoRelaysByTask(ctx, string(taskID))
	if err != nil {
		return nil, fmt.Errorf("read LADO relays: %w", err)
	}
	relays := make([]domain.LadoRelay, 0, len(rows))
	for _, row := range rows {
		relays = append(relays, ladoRelayFromGen(row))
	}
	return relays, nil
}

// LadoRelayExecutions lists every execution of a task, of every role, newest
// first, with whether each session ended (Execution.SessionTerminated) and
// its activity. An execution whose session row is gone counts as ended and
// has no activity. PR and verification facts are not read.
func (s *Store) LadoRelayExecutions(ctx context.Context, taskID domain.LadoTaskID) ([]domain.LadoRelayExecution, error) {
	rows, err := s.qr.ListLadoRelayExecutionsByTask(ctx, string(taskID))
	if err != nil {
		return nil, fmt.Errorf("read LADO relay executions: %w", err)
	}
	executions := make([]domain.LadoRelayExecution, 0, len(rows))
	for _, row := range rows {
		execution := ladoExecutionFromGen(row.LadoExecution)
		execution.SessionTerminated = row.SessionTerminated
		executions = append(executions, domain.LadoRelayExecution{
			Execution:       execution,
			SessionActivity: domain.ActivityState(row.SessionActivity),
		})
	}
	return executions, nil
}

func ladoRelayFromGen(row gen.LadoRelay) domain.LadoRelay {
	reasons := []string{}
	// The column only ever holds what the store wrote.
	_ = json.Unmarshal([]byte(row.OutsidePlanReasonsJson), &reasons)
	return domain.LadoRelay{
		ID:                    domain.LadoRelayID(row.ID),
		TaskID:                domain.LadoTaskID(row.TaskID),
		ProjectID:             domain.ProjectID(row.ProjectID),
		OrchestratorSessionID: domain.SessionID(row.OrchestratorSessionID),
		WorkerSessionID:       domain.SessionID(row.WorkerSessionID),
		WorkerRole:            row.WorkerRole,
		PartID:                row.PartID,
		Instruction:           row.Instruction,
		Evidence:              row.Evidence,
		EvidenceMessageID:     row.EvidenceMessageID,
		EvidenceAt:            ladoTimeFromNull(row.EvidenceAt),
		BeyondEvidence:        row.BeyondEvidence == 1,
		OutsidePlan:           row.OutsidePlan == 1,
		OutsidePlanReasons:    reasons,
		State:                 domain.LadoRelayState(row.State),
		Failure:               row.Failure,
		CreatedAt:             row.CreatedAt.UTC(),
		DeliveredAt:           ladoTimeFromNull(row.DeliveredAt),
		ConfirmBy:             ladoTimeFromNull(row.ConfirmBy),
		ConfirmedAt:           ladoTimeFromNull(row.ConfirmedAt),
		ConfirmedBy:           row.ConfirmedBy,
		ConfirmProofNonce:     row.ConfirmProofNonce.String,
		ClosedAt:              ladoTimeFromNull(row.ClosedAt),
		ClosedBy:              row.ClosedBy,
	}
}
