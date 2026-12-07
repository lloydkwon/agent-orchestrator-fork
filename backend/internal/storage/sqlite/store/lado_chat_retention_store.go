package store

// LADO fork: chat retention (issue #110, domain.LadoChatRetention). A clean
// goes through one conversation at a time in two passes, events and activity
// outputs, each batch by batch: it picks a batch in the reader pool, then
// writes it in one short transaction. writeMu is free between the batches, so
// chats and workers write in between.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ladoRetentionScanRows is the most rows one batch reads. Rows with nothing to
// clean do not count toward domain.LadoRetentionBatchRows.
const ladoRetentionScanRows = 2000

// The reads of a batch are streamed, so they end at the batch's limits: each
// row's time lies behind its text, and SQLite reads through the text to it.
// octet_length of a column reads only its length.
const (
	ladoRetentionEventsSQL = `SELECT id, provider_event_id, method, octet_length(payload_json), received_at
FROM conversation_provider_events
WHERE conversation_id = ? AND id > ?
ORDER BY id
LIMIT ?`

	// The detail is parsed only for a row whose streamed text may go: 0 is not
	// parsed or not valid, 1 without and 2 with a nestedAgent field.
	ladoRetentionActivitiesSQL = `SELECT id, sequence, revision, kind, status, created_at, updated_at,
	octet_length(detail_json), octet_length(command_output), octet_length(streamed_text),
	CASE
		WHEN streamed_text = '' OR kind NOT IN ('command', 'file_change', 'mcp_tool') OR NOT json_valid(detail_json) THEN 0
		WHEN json_type(detail_json, '$.nestedAgent') IS NULL THEN 1
		ELSE 2
	END
FROM conversation_activities
WHERE conversation_id = ? AND sequence > ?
ORDER BY sequence
LIMIT ?`
)

// LadoChatRetention returns the settings, or domain.DefaultLadoChatRetention
// while none are stored.
func (s *Store) LadoChatRetention(ctx context.Context) (domain.LadoChatRetention, error) {
	row, err := s.qr.GetLadoChatRetention(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.DefaultLadoChatRetention(), nil
	}
	if err != nil {
		return domain.LadoChatRetention{}, fmt.Errorf("read LADO chat retention: %w", err)
	}
	return ladoChatRetentionFromGen(row), nil
}

// SetLadoChatRetention stores whether the automatic clean runs and the two
// periods, with the audit event, in one transaction, and returns the settings
// as stored; the change takes the event's time. A requested compaction stays
// as it is, whatever settings holds. Settings out of range are refused with
// domain.ErrLadoChatRetentionInvalid.
func (s *Store) SetLadoChatRetention(ctx context.Context, settings domain.LadoChatRetention, audit domain.LadoAuditEvent) (domain.LadoChatRetention, error) {
	if err := settings.Validate(); err != nil {
		return domain.LadoChatRetention{}, err
	}
	var stored domain.LadoChatRetention
	err := s.ladoRetentionTx(ctx, "set LADO chat retention", func(q *gen.Queries) error {
		if err := q.UpsertLadoChatRetention(ctx, gen.UpsertLadoChatRetentionParams{
			Enabled:    boolInt(settings.Enabled),
			EventDays:  int64(settings.EventDays),
			OutputDays: int64(settings.OutputDays),
			UpdatedAt:  audit.At.UTC(),
		}); err != nil {
			return err
		}
		row, err := q.GetLadoChatRetention(ctx)
		if err != nil {
			return err
		}
		stored = ladoChatRetentionFromGen(row)
		_, err = appendLadoAuditEventTx(ctx, q, audit)
		return err
	})
	if err != nil {
		return domain.LadoChatRetention{}, err
	}
	return stored, nil
}

// RequestLadoCompact asks for the database file to be made smaller at the next
// start, at the audit event's time, and appends the event.
func (s *Store) RequestLadoCompact(ctx context.Context, audit domain.LadoAuditEvent) error {
	defaults := domain.DefaultLadoChatRetention()
	return s.ladoRetentionTx(ctx, "request LADO compaction", func(q *gen.Queries) error {
		if err := q.RequestLadoCompact(ctx, gen.RequestLadoCompactParams{
			EventDays:   int64(defaults.EventDays),
			OutputDays:  int64(defaults.OutputDays),
			RequestedAt: ladoNullTime(audit.At),
			UpdatedAt:   audit.At.UTC(),
		}); err != nil {
			return err
		}
		_, err := appendLadoAuditEventTx(ctx, q, audit)
		return err
	})
}

// TakeLadoCompactRequest removes the request for a compaction and reports
// whether there was one; the audit event is appended only then. It cancels a
// request, and a start takes it before the compaction, so that a daemon that
// dies in the middle does not try again at every start.
func (s *Store) TakeLadoCompactRequest(ctx context.Context, audit domain.LadoAuditEvent) (bool, error) {
	var taken bool
	err := s.ladoRetentionTx(ctx, "take LADO compaction request", func(q *gen.Queries) error {
		n, err := q.ClearLadoCompactRequest(ctx)
		if err != nil || n == 0 {
			return err
		}
		taken = true
		_, err = appendLadoAuditEventTx(ctx, q, audit)
		return err
	})
	return taken && err == nil, err
}

// LadoRetentionRuns returns the last result of each kind of run that has one.
func (s *Store) LadoRetentionRuns(ctx context.Context) (map[domain.LadoRetentionRunKind]domain.LadoRetentionRun, error) {
	rows, err := s.qr.ListLadoRetentionRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("read LADO retention runs: %w", err)
	}
	runs := make(map[domain.LadoRetentionRunKind]domain.LadoRetentionRun, len(rows))
	for _, row := range rows {
		kind := domain.LadoRetentionRunKind(row.Kind)
		runs[kind] = domain.LadoRetentionRun{
			Kind:           kind,
			StartedBy:      domain.LadoRetentionRunStarter(row.StartedBy),
			Outcome:        domain.LadoRetentionRunOutcome(row.Outcome),
			Reason:         row.Reason,
			StartedAt:      row.StartedAt.UTC(),
			FinishedAt:     row.FinishedAt.UTC(),
			EventsDeleted:  row.EventsDeleted,
			EventsCleared:  row.EventsCleared,
			OutputsCleared: row.OutputsCleared,
			FreedBytes:     row.FreedBytes,
			DBBytesBefore:  row.DbBytesBefore,
			DBBytesAfter:   row.DbBytesAfter,
		}
	}
	return runs, nil
}

// SaveLadoRetentionRun replaces the last result of the run's kind, and appends
// the audit event unless it is nil (an automatic clean has none), in one
// transaction.
func (s *Store) SaveLadoRetentionRun(ctx context.Context, run domain.LadoRetentionRun, audit *domain.LadoAuditEvent) error {
	return s.ladoRetentionTx(ctx, "save LADO retention run", func(q *gen.Queries) error {
		if err := q.UpsertLadoRetentionRun(ctx, gen.UpsertLadoRetentionRunParams{
			Kind:           string(run.Kind),
			StartedBy:      string(run.StartedBy),
			Outcome:        string(run.Outcome),
			Reason:         run.Reason,
			StartedAt:      run.StartedAt.UTC(),
			FinishedAt:     run.FinishedAt.UTC(),
			EventsDeleted:  run.EventsDeleted,
			EventsCleared:  run.EventsCleared,
			OutputsCleared: run.OutputsCleared,
			FreedBytes:     run.FreedBytes,
			DbBytesBefore:  run.DBBytesBefore,
			DbBytesAfter:   run.DBBytesAfter,
		}); err != nil {
			return err
		}
		if audit == nil {
			return nil
		}
		_, err := appendLadoAuditEventTx(ctx, q, *audit)
		return err
	})
}

// LadoRetentionConversations returns the ids of every conversation in order.
func (s *Store) LadoRetentionConversations(ctx context.Context) ([]string, error) {
	ids, err := s.qr.ListLadoRetentionConversations(ctx)
	if err != nil {
		return nil, fmt.Errorf("list conversations for LADO retention: %w", err)
	}
	return ids, nil
}

// LadoRetentionBusy reports whether any turn is running, when a clean should
// go slower.
func (s *Store) LadoRetentionBusy(ctx context.Context) (bool, error) {
	running, err := s.qr.HasRunningConversationTurnForLado(ctx)
	if err != nil {
		return false, fmt.Errorf("read running turns for LADO retention: %w", err)
	}
	return running, nil
}

// LadoRetentionProtection reads the turns of a conversation that a clean must
// not reach into, for the boundary of both passes.
func (s *Store) LadoRetentionProtection(ctx context.Context, conversationID string) (domain.LadoChatRetentionProtection, error) {
	open, err := s.qr.ListLadoRetentionOpenTurns(ctx, conversationID)
	if err != nil {
		return domain.LadoChatRetentionProtection{}, fmt.Errorf("read open turns of %s: %w", conversationID, err)
	}
	sent, err := s.qr.ListLadoRetentionSentTurns(ctx, conversationID)
	if err != nil {
		return domain.LadoChatRetentionProtection{}, fmt.Errorf("read sent turns of %s: %w", conversationID, err)
	}
	var protection domain.LadoChatRetentionProtection
	for _, at := range open {
		if protection.OpenSince.IsZero() || at.Before(protection.OpenSince) {
			protection.OpenSince = at.UTC()
		}
	}
	for _, at := range sent {
		if at.After(protection.LastSentAt) {
			protection.LastSentAt = at.UTC()
		}
	}
	return protection, nil
}

// LadoRetentionEventBatch reads the next batch of a conversation's provider
// events after event id after, up to the first event at boundary or newer. It
// writes nothing.
func (s *Store) LadoRetentionEventBatch(ctx context.Context, conversationID string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error) {
	batch := domain.LadoRetentionBatch{ConversationID: conversationID, Through: after}
	err := s.readLadoRetentionBatch(ctx, ladoRetentionEventsSQL, &batch, func(rows *sql.Rows) (bool, error) {
		var (
			id, size            int64
			providerID, method  string
			receivedAt          time.Time
			deleteRow, clearRow bool
		)
		if err := rows.Scan(&id, &providerID, &method, &size, &receivedAt); err != nil {
			return false, err
		}
		if !receivedAt.Before(boundary) {
			batch.Done = true
			return false, nil
		}
		freed := size
		switch domain.LadoRetentionEventActionFor(method, providerID) {
		case domain.LadoRetentionEventDelete:
			deleteRow = true
		case domain.LadoRetentionEventClear:
			freed -= int64(len(`{}`))
			clearRow = freed > 0
		}
		if deleteRow || clearRow {
			if !batch.Takes(size) {
				return false, nil
			}
			batch.Add(size, freed)
		}
		if deleteRow {
			batch.DeleteEvents = append(batch.DeleteEvents, id)
		}
		if clearRow {
			batch.ClearEvents = append(batch.ClearEvents, id)
		}
		batch.Through = id
		return true, nil
	})
	if err != nil {
		return domain.LadoRetentionBatch{}, fmt.Errorf("read provider events of %s: %w", conversationID, err)
	}
	return batch, nil
}

// LadoRetentionOutputBatch reads the next batch of a conversation's activities
// after sequence after, up to the first one created at boundary or newer. An
// activity that is not over, or was updated since the boundary, is passed
// over. It writes nothing.
func (s *Store) LadoRetentionOutputBatch(ctx context.Context, conversationID string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error) {
	batch := domain.LadoRetentionBatch{ConversationID: conversationID, Through: after}
	err := s.readLadoRetentionBatch(ctx, ladoRetentionActivitiesSQL, &batch, func(rows *sql.Rows) (bool, error) {
		var (
			output                                     domain.LadoRetentionOutput
			sequence, detailSize, outputSize, textSize int64
			kind, status                               string
			createdAt, updatedAt                       time.Time
			detail                                     int
		)
		if err := rows.Scan(&output.ID, &sequence, &output.Revision, &kind, &status, &createdAt, &updatedAt,
			&detailSize, &outputSize, &textSize, &detail); err != nil {
			return false, err
		}
		if !createdAt.Before(boundary) {
			batch.Done = true
			return false, nil
		}
		if domain.LadoRetentionActivityDone(domain.ActivityStatus(status)) && updatedAt.Before(boundary) {
			var freed int64
			if outputSize > 0 {
				output.ClearOutput = true
				freed += outputSize
			}
			if textSize > 0 && domain.LadoRetentionClearsStreamedText(domain.ActivityKind(kind), domain.LadoRetentionDetail(detail)) {
				output.ClearText = true
				freed += textSize
			}
			if freed > 0 {
				// The update writes the whole row again, its detail too.
				weight := detailSize + outputSize + textSize
				if !batch.Takes(weight) {
					return false, nil
				}
				output.Bytes = freed
				batch.Add(weight, freed)
				batch.Outputs = append(batch.Outputs, output)
			}
		}
		batch.DetailBytes += detailSize
		batch.Through = sequence
		return true, nil
	})
	if err != nil {
		return domain.LadoRetentionBatch{}, fmt.Errorf("read activities of %s: %w", conversationID, err)
	}
	return batch, nil
}

// readLadoRetentionBatch gives each row after batch.Through to take until it
// returns false, and marks the batch done when the conversation ends.
func (s *Store) readLadoRetentionBatch(ctx context.Context, query string, batch *domain.LadoRetentionBatch, take func(*sql.Rows) (bool, error)) error {
	rows, err := s.readDB.QueryContext(ctx, query, batch.ConversationID, batch.Through, ladoRetentionScanRows)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	read := 0
	for rows.Next() {
		read++
		more, err := take(rows)
		if err != nil {
			return err
		}
		if !more {
			return rows.Close()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	batch.Done = read < ladoRetentionScanRows
	return rows.Close()
}

// WriteLadoRetentionBatch does what a batch found, in one transaction of at
// most domain.LadoRetentionBatchRows rows. It changes no revision or time, so
// no change event follows. A batch without rows writes nothing.
func (s *Store) WriteLadoRetentionBatch(ctx context.Context, batch domain.LadoRetentionBatch) (domain.LadoRetentionWrite, error) {
	if batch.Rows == 0 {
		return domain.LadoRetentionWrite{}, nil
	}
	var written domain.LadoRetentionWrite
	err := s.ladoRetentionTx(ctx, "clean LADO chat history", func(q *gen.Queries) error {
		var err error
		written.FreedBytes = batch.Bytes
		if len(batch.DeleteEvents) > 0 {
			written.EventsDeleted, err = q.DeleteLadoRetentionEvents(ctx, gen.DeleteLadoRetentionEventsParams{
				ConversationID: batch.ConversationID, Ids: batch.DeleteEvents,
			})
			if err != nil {
				return err
			}
		}
		if len(batch.ClearEvents) > 0 {
			written.EventsCleared, err = q.ClearLadoRetentionEvents(ctx, gen.ClearLadoRetentionEventsParams{
				ConversationID: batch.ConversationID, Ids: batch.ClearEvents,
			})
			if err != nil {
				return err
			}
		}
		for _, output := range batch.Outputs {
			n, err := q.ClearLadoRetentionActivityOutput(ctx, gen.ClearLadoRetentionActivityOutputParams{
				ClearOutput:    boolInt(output.ClearOutput),
				ClearText:      boolInt(output.ClearText),
				ID:             output.ID,
				ConversationID: batch.ConversationID,
				Revision:       output.Revision,
			})
			if err != nil {
				return err
			}
			written.OutputsCleared += n
			if n == 0 {
				written.FreedBytes -= output.Bytes
			}
		}
		return nil
	})
	if err != nil {
		return domain.LadoRetentionWrite{}, err
	}
	return written, nil
}

// ladoRetentionTx runs fn in one write transaction, waiting for writeMu no
// longer than ctx allows.
func (s *Store) ladoRetentionTx(ctx context.Context, what string, fn func(*gen.Queries) error) error {
	if err := s.writeMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.writeMu.Unlock()
	return s.inTx(ctx, what, fn)
}

func ladoChatRetentionFromGen(row gen.LadoChatRetention) domain.LadoChatRetention {
	settings := domain.LadoChatRetention{
		Enabled:    row.Enabled != 0,
		EventDays:  int(row.EventDays),
		OutputDays: int(row.OutputDays),
		UpdatedAt:  row.UpdatedAt.UTC(),
	}
	if row.CompactRequestedAt.Valid {
		at := row.CompactRequestedAt.Time.UTC()
		settings.CompactRequestedAt = &at
	}
	return settings
}
