package ladorelay

// The developer's confirmation of a terminal orchestrator's relay (issue
// #41, docs/LJY-PRD/adr/0011-worker-relay.md). LADO cannot tell what the
// developer typed in a terminal orchestrator from what AO and workers paste
// there, so such a relay waits until the developer reads the instruction in
// the app and confirms it with human presence (domain.LadoPresenceRelayConfirm,
// its subject the relay id). The signed request names the worker and the
// instruction's sha256, so a confirmation never sends another instruction or
// to another worker. The developer may reject it instead, and it expires
// after domain.LadoRelayConfirmTTL. When the developer confirms it, LADO
// checks the worker again; a worker that ended while it waited gets nothing.
// Each outcome is audited and told to the orchestrator in one line.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopresence"
)

// ladoActor is the audit actor of what LADO does itself.
const ladoActor = "lado"

// defaultInterval is how often the loop closes expired relays.
const defaultInterval = time.Minute

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ConfirmRequest is the developer's confirmation of a relay awaiting it: the
// worker and the instruction's sha256 as the developer saw them.
type ConfirmRequest struct {
	RelayID           domain.LadoRelayID
	WorkerSessionID   domain.SessionID
	InstructionSHA256 string
}

// Presence checks a request's human-presence proof for action on subject.
type Presence func(action, subject string) (domain.LadoPresenceProof, error)

// Get reads one relay with its task.
func (s *Service) Get(ctx context.Context, id domain.LadoRelayID) (domain.LadoRelay, domain.LadoTask, error) {
	r, err := s.relay(ctx, id)
	if err != nil {
		return domain.LadoRelay{}, domain.LadoTask{}, err
	}
	task, ok, err := s.deps.Store.LadoTask(ctx, r.TaskID)
	if err != nil {
		return domain.LadoRelay{}, domain.LadoTask{}, fmt.Errorf("read LADO task %s: %w", r.TaskID, err)
	}
	if !ok {
		task = domain.LadoTask{ID: r.TaskID, ProjectID: r.ProjectID}
	}
	return r, task, nil
}

// Awaiting lists the relays awaiting the developer's confirmation, the one
// that expires first first. One past its deadline that the loop has not
// closed yet is left out.
func (s *Service) Awaiting(ctx context.Context) ([]domain.LadoRelay, error) {
	relays, err := s.deps.Store.LadoRelaysAwaiting(ctx)
	if err != nil {
		return nil, err
	}
	now := s.deps.Clock().UTC()
	live := relays[:0]
	for _, r := range relays {
		if now.Before(r.ConfirmBy) {
			live = append(live, r)
		}
	}
	return live, nil
}

// await records r as awaiting the developer's confirmation. A relay of the
// same instruction to the same worker that still waits is returned instead,
// so an orchestrator that asks again adds nothing for the developer to
// confirm.
func (s *Service) await(ctx context.Context, r domain.LadoRelay) (domain.LadoRelay, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	relays, err := s.deps.Store.LadoRelaysByTask(ctx, r.TaskID)
	if err != nil {
		return domain.LadoRelay{}, fmt.Errorf("read the relays of task %s: %w", r.TaskID, err)
	}
	want := domain.LadoRelayNormalize(r.Instruction)
	for _, old := range relays {
		if old.State == domain.LadoRelayAwaitingConfirmation && old.WorkerSessionID == r.WorkerSessionID &&
			r.CreatedAt.Before(old.ConfirmBy) && domain.LadoRelayNormalize(old.Instruction) == want {
			return old, nil
		}
	}
	if err := s.deps.Store.InsertLadoRelay(ctx, r); err != nil {
		return domain.LadoRelay{}, fmt.Errorf("record the relay: %w", err)
	}
	payload := auditRelay(r)
	payload["confirmBy"] = r.ConfirmBy
	s.audit(context.WithoutCancel(ctx), r.CreatedAt, domain.LadoRelayAuditAwaiting, "relay", string(r.ID), payload)
	return r, nil
}

// Confirm sends a relay awaiting the developer's confirmation once presence
// proves the developer confirmed it: the proof's action is
// domain.LadoPresenceRelayConfirm on the relay id, and req names the worker
// and the instruction the relay holds. Without a proof, with one used before,
// for a relay that no longer waits, past its deadline, or naming another
// worker or instruction, it delivers nothing. It records the confirmation
// with the proof, checks the worker again and delivers; a worker that ended
// meanwhile closes the relay as failed for that reason.
func (s *Service) Confirm(ctx context.Context, req ConfirmRequest, presence Presence) (domain.LadoRelay, error) {
	if !sha256Hex.MatchString(req.InstructionSHA256) || strings.TrimSpace(string(req.WorkerSessionID)) == "" {
		return domain.LadoRelay{}, apierr.Invalid(domain.LadoRelayInvalid,
			"The confirmation names the worker and the instruction's sha256.", map[string]any{"relayId": string(req.RelayID)})
	}
	r, err := s.waiting(ctx, req.RelayID)
	if err != nil {
		return domain.LadoRelay{}, err
	}
	if r.WorkerSessionID != req.WorkerSessionID || domain.LadoRelayInstructionSHA256(r.Instruction) != req.InstructionSHA256 {
		return domain.LadoRelay{}, apierr.Conflict(domain.LadoRelayConfirmMismatch,
			"The confirmation names another worker or another instruction than this relay holds. Open it again.",
			map[string]any{"relayId": string(r.ID)})
	}
	if presence == nil {
		return domain.LadoRelay{}, apierr.Forbidden("LADO_PRESENCE_REQUIRED",
			"Send this in the AO desktop app or on your phone. It asks you to confirm, then sends it itself.")
	}
	proof, err := presence(domain.LadoPresenceRelayConfirm, string(r.ID))
	if err != nil {
		return domain.LadoRelay{}, err
	}
	used, err := s.deps.Store.LadoPresenceProofUsed(ctx, proof.Nonce)
	switch {
	case err != nil:
		return domain.LadoRelay{}, fmt.Errorf("read a presence proof: %w", err)
	case used:
		return domain.LadoRelay{}, ladopresence.Replayed()
	}

	now := s.deps.Clock().UTC()
	payload := auditRelay(r)
	payload["proof"], payload["dev"] = proof.Nonce, proof.Dev
	confirmed, err := s.deps.Store.ConfirmLadoRelay(ctx, r.ID, proof, s.event(now, proof.Actor(), domain.LadoRelayAuditConfirmed, r, payload))
	switch {
	case errors.Is(err, domain.ErrLadoPresenceReplayed):
		return domain.LadoRelay{}, ladopresence.Replayed()
	case err != nil:
		return domain.LadoRelay{}, fmt.Errorf("record the confirmation of relay %s: %w", r.ID, err)
	case !confirmed:
		// Another request closed or confirmed it, or its deadline passed.
		_, err := s.waiting(ctx, r.ID)
		if err == nil {
			err = notAwaiting(r.ID, r.State)
		}
		return domain.LadoRelay{}, err
	}
	r.State, r.ConfirmedAt, r.ConfirmedBy, r.ConfirmProofNonce = domain.LadoRelaySending, now, proof.Actor(), proof.Nonce

	issue := s.issueOf(ctx, r.TaskID)
	record := context.WithoutCancel(ctx)
	if reason, err := s.workerGone(ctx, r); err != nil {
		s.failQuietly(record, r, "LADO could not check the worker: "+err.Error())
		s.notice(record, r, "failed", domain.LadoNoticeRelayFailed(issue, "워커를 확인하지 못함"))
		return domain.LadoRelay{}, fmt.Errorf("check the worker of relay %s: %w", r.ID, err)
	} else if reason != "" {
		failure := "the worker ended while the relay waited: " + noWorkerText[reason]
		s.failQuietly(record, r, failure)
		s.notice(record, r, "failed", domain.LadoNoticeRelayFailed(issue, "확인을 기다리는 동안 워커가 끝남"))
		return domain.LadoRelay{}, apierr.Conflict(domain.LadoRelayNoWorker,
			fmt.Sprintf("LADO did not send the instruction: %s while it waited.", noWorkerText[reason]),
			map[string]any{"relayId": string(r.ID), "taskId": string(r.TaskID), "reason": reason})
	}
	sent, err := s.send(ctx, r)
	if err != nil {
		s.notice(record, r, "failed", domain.LadoNoticeRelayFailed(issue, relayFailure(err)))
		return domain.LadoRelay{}, err
	}
	s.notice(record, sent, "delivered", domain.LadoNoticeRelayDelivered(issue))
	return sent, nil
}

// Reject closes a relay awaiting the developer's confirmation as rejected,
// for actor: "api" for the desktop app's button, which needs no presence
// since it sends nothing, and the proof's actor for a passkey on the phone.
func (s *Service) Reject(ctx context.Context, id domain.LadoRelayID, actor string) (domain.LadoRelay, error) {
	if strings.TrimSpace(actor) == "" {
		actor = "api"
	}
	r, err := s.waiting(ctx, id)
	if err != nil {
		return domain.LadoRelay{}, err
	}
	now := s.deps.Clock().UTC()
	closed, err := s.deps.Store.CloseLadoRelay(ctx, r.ID, domain.LadoRelayRejected, s.event(now, actor, domain.LadoRelayAuditRejected, r, auditRelay(r)))
	switch {
	case err != nil:
		return domain.LadoRelay{}, fmt.Errorf("record the rejection of relay %s: %w", r.ID, err)
	case !closed:
		_, err := s.waiting(ctx, r.ID)
		if err == nil {
			err = notAwaiting(r.ID, r.State)
		}
		return domain.LadoRelay{}, err
	}
	r.State, r.ClosedAt, r.ClosedBy = domain.LadoRelayRejected, now, actor
	s.notice(context.WithoutCancel(ctx), r, "rejected", domain.LadoNoticeRelayRejected(s.issueOf(ctx, r.TaskID)))
	return r, nil
}

// ExpireDue closes every relay whose confirmation is past its deadline as
// expired and tells its orchestrator.
func (s *Service) ExpireDue(ctx context.Context) error {
	relays, err := s.deps.Store.LadoRelaysAwaiting(ctx)
	if err != nil {
		return fmt.Errorf("list the relays awaiting confirmation: %w", err)
	}
	now := s.deps.Clock().UTC()
	var problems []error
	for _, r := range relays {
		if now.Before(r.ConfirmBy) {
			// Listed by deadline: the rest wait longer.
			break
		}
		if err := s.expire(ctx, r, now); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// Start runs ExpireDue every Deps.Interval until ctx ends.
func (s *Service) Start(ctx context.Context) {
	interval := s.deps.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := s.ExpireDue(ctx); err != nil && ctx.Err() == nil {
				s.deps.Log.Warn("LADO could not close expired relays", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Wait waits for the loop Start began to end.
func (s *Service) Wait() { s.wg.Wait() }

// relay reads one relay, LADO_RELAY_NOT_FOUND when there is none.
func (s *Service) relay(ctx context.Context, id domain.LadoRelayID) (domain.LadoRelay, error) {
	r, ok, err := s.deps.Store.LadoRelay(ctx, id)
	if err != nil {
		return domain.LadoRelay{}, fmt.Errorf("read LADO relay %s: %w", id, err)
	}
	if !ok {
		return domain.LadoRelay{}, apierr.NotFound(domain.LadoRelayNotFound, fmt.Sprintf("No LADO relay %s.", id))
	}
	return r, nil
}

// waiting reads a relay that still awaits the developer's confirmation. One
// past its deadline is closed as expired here, and refused.
func (s *Service) waiting(ctx context.Context, id domain.LadoRelayID) (domain.LadoRelay, error) {
	r, err := s.relay(ctx, id)
	if err != nil {
		return domain.LadoRelay{}, err
	}
	if r.State != domain.LadoRelayAwaitingConfirmation {
		return domain.LadoRelay{}, notAwaiting(r.ID, r.State)
	}
	if now := s.deps.Clock().UTC(); !now.Before(r.ConfirmBy) {
		if err := s.expire(ctx, r, now); err != nil {
			return domain.LadoRelay{}, err
		}
		return domain.LadoRelay{}, apierr.Conflict(domain.LadoRelayConfirmExpired,
			"Nobody confirmed this instruction in time, so LADO closed it. Ask the orchestrator to relay it again.",
			map[string]any{"relayId": string(r.ID), "confirmBy": r.ConfirmBy})
	}
	return r, nil
}

// expire closes r as expired at now and tells its orchestrator, once.
func (s *Service) expire(ctx context.Context, r domain.LadoRelay, now time.Time) error {
	closed, err := s.deps.Store.CloseLadoRelay(ctx, r.ID, domain.LadoRelayExpired, s.event(now, ladoActor, domain.LadoRelayAuditExpired, r, auditRelay(r)))
	if err != nil {
		return fmt.Errorf("close relay %s as expired: %w", r.ID, err)
	}
	if closed {
		s.notice(context.WithoutCancel(ctx), r, "expired", domain.LadoNoticeRelayExpired(s.issueOf(ctx, r.TaskID)))
	}
	return nil
}

// workerGone says why the relay's worker takes no message now, "" while it
// does: the task was cancelled, or its execution ended, timed out or
// settled.
func (s *Service) workerGone(ctx context.Context, r domain.LadoRelay) (string, error) {
	task, ok, err := s.deps.Store.LadoTask(ctx, r.TaskID)
	if err != nil {
		return "", fmt.Errorf("read LADO task %s: %w", r.TaskID, err)
	}
	if !ok || !task.CancelledAt.IsZero() {
		return domain.LadoRelayNoWorkerCancelled, nil
	}
	executions, err := s.deps.Store.LadoRelayExecutions(ctx, r.TaskID)
	if err != nil {
		return "", fmt.Errorf("read executions of task %s: %w", r.TaskID, err)
	}
	for _, e := range executions {
		if e.Execution.SessionID == r.WorkerSessionID {
			return gone(e), nil
		}
	}
	return domain.LadoRelayNoWorkerEnded, nil
}

// failQuietly records a confirmed relay as failed for failure and audits it.
func (s *Service) failQuietly(ctx context.Context, r domain.LadoRelay, failure string) {
	if _, err := s.deps.Store.MarkLadoRelayFailed(ctx, r.ID, failure); err != nil {
		s.deps.Log.Warn("LADO could not mark a relay failed", "relay", r.ID, "err", err)
	}
	r.State, r.Failure = domain.LadoRelayFailed, failure
	s.audit(ctx, s.deps.Clock().UTC(), domain.LadoRelayAuditSent, "relay", string(r.ID), auditRelay(r))
}

// notice tells the relay's orchestrator of its outcome, once per relay and
// kind.
func (s *Service) notice(ctx context.Context, r domain.LadoRelay, kind, text string) {
	now := s.deps.Clock().UTC()
	if _, err := s.deps.Store.AddLadoOrchestratorNotice(ctx, domain.LadoOrchestratorNotice{
		ProjectID: r.ProjectID, Key: "relay_" + kind + ":" + string(r.ID), Text: text, OccurredAt: now, CreatedAt: now,
	}); err != nil {
		s.deps.Log.Warn("LADO could not tell the orchestrator of a relay", "relay", r.ID, "kind", kind, "err", err)
	}
}

// issueOf is the issue number of a task, 0 when it has none.
func (s *Service) issueOf(ctx context.Context, id domain.LadoTaskID) int {
	task, ok, err := s.deps.Store.LadoTask(ctx, id)
	if err != nil || !ok {
		return 0
	}
	ref, err := domain.ParseLadoIssueRef(task.IssueRef)
	if err != nil {
		return 0
	}
	return domain.LadoIssueNumber(ref)
}

// event is a relay's audit event at at by actor.
func (s *Service) event(at time.Time, actor, action string, r domain.LadoRelay, payload map[string]any) domain.LadoAuditEvent {
	data, err := json.Marshal(payload)
	if err != nil {
		s.deps.Log.Warn("LADO could not encode a relay audit event", "action", action, "err", err)
	}
	return domain.LadoAuditEvent{At: at, Actor: actor, Action: action, SubjectKind: "relay", SubjectID: string(r.ID), Payload: data}
}

// relayFailure is the reason of a failed delivery for the orchestrator's
// notice.
func relayFailure(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		if reason, ok := e.Details["reason"].(string); ok && reason != "" {
			return reason
		}
		return e.Message
	}
	return err.Error()
}

func notAwaiting(id domain.LadoRelayID, state domain.LadoRelayState) error {
	return apierr.Conflict(domain.LadoRelayNotAwaiting,
		fmt.Sprintf("Relay %s does not wait for a confirmation: it is %s.", id, state),
		map[string]any{"relayId": string(id), "state": string(state)})
}
