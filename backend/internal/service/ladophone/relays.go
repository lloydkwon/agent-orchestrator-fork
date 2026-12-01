package ladophone

// A terminal orchestrator's relay that waits for the developer's
// confirmation (issue #41) on the phone: the list names each one waiting,
// the detail shows the task, the worker, the whole instruction, the
// developer's sentence the orchestrator quoted and the outside-plan marks,
// and the developer sends or rejects it with the phone's passkey. The
// binding covers the relay, its worker, the instruction's sha256 and the
// decision, so a signature never sends another instruction or to another
// worker, and a rejection is never a Send.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladorelay"
)

// kindRelay is a relay waiting for the developer's confirmation (#41).
const kindRelay = "relay"

// Decisions of a relay binding.
const (
	relaySend   = "send"
	relayReject = "reject"
)

// Relays reads and settles the relays waiting for the developer's
// confirmation (#41, *ladorelay.Service).
type Relays interface {
	Awaiting(ctx context.Context) ([]domain.LadoRelay, error)
	Get(ctx context.Context, id domain.LadoRelayID) (domain.LadoRelay, domain.LadoTask, error)
	Confirm(ctx context.Context, req ladorelay.ConfirmRequest, presence ladorelay.Presence) (domain.LadoRelay, error)
	Reject(ctx context.Context, id domain.LadoRelayID, actor string) (domain.LadoRelay, error)
}

// relayBinding is exactly what a relay's decision from the phone settles:
// the relay, the worker and the instruction it holds, and send or reject.
type relayBinding struct {
	RelayID           string `json:"relayId"`
	WorkerSessionID   string `json:"workerSessionId"`
	InstructionSHA256 string `json:"instructionSha256"`
	Decision          string `json:"decision"`
}

func (b relayBinding) valid() bool {
	return idSegment.MatchString(b.RelayID) && idSegment.MatchString(b.WorkerSessionID) &&
		sha256Hex64.MatchString(b.InstructionSHA256) && (b.Decision == relaySend || b.Decision == relayReject)
}

// relayItems lists the relays waiting for the developer's confirmation.
func (s *Service) relayItems(ctx context.Context) []approvalItem {
	items := []approvalItem{}
	if s.relays == nil {
		return items
	}
	relays, err := s.relays.Awaiting(ctx)
	if err != nil {
		s.log.Warn("lado phone: list the relays waiting for a confirmation", "error", err)
		return items
	}
	for _, r := range relays {
		_, task, err := s.relays.Get(ctx, r.ID)
		if err != nil {
			s.log.Warn("lado phone: read a relay waiting for a confirmation", "relay", r.ID, "error", err)
			continue
		}
		items = append(items, approvalItem{
			Kind: kindRelay, ID: string(r.ID), Title: oneLine(task.Issue.Title), Project: string(r.ProjectID),
			Issue: oneLine(string(task.IssueRef)),
			Line:  fmt.Sprintf("워커 지시 확인 대기 · %s · %s", excerpt(string(r.WorkerSessionID), maxExampleChars), s.minutesLeft(r)),
		})
	}
	return items
}

// minutesLeft says how long a waiting relay can still be sent.
func (s *Service) minutesLeft(r domain.LadoRelay) string {
	left := r.ConfirmBy.Sub(s.now())
	if left <= 0 {
		return "만료됨"
	}
	return fmt.Sprintf("%d분 남음", int(math.Ceil(left.Minutes())))
}

// relayFacts are a relay as it is now and the binding a Send of it signs.
type relayFacts struct {
	relay      domain.LadoRelay
	task       domain.LadoTask
	binding    relayBinding
	approvable bool
	reason     string
}

func (s *Service) relayFacts(ctx context.Context, id domain.LadoRelayID) (relayFacts, error) {
	if s.relays == nil {
		return relayFacts{}, approvalsUnavailable()
	}
	r, task, err := s.relays.Get(ctx, id)
	if err != nil {
		return relayFacts{}, err
	}
	f := relayFacts{relay: r, task: task, binding: relayBinding{
		RelayID: string(r.ID), WorkerSessionID: string(r.WorkerSessionID),
		InstructionSHA256: domain.LadoRelayInstructionSHA256(r.Instruction), Decision: relaySend,
	}}
	switch {
	case r.State != domain.LadoRelayAwaitingConfirmation:
		f.reason = "이미 보냈거나 거절·만료된 지시입니다."
	case !s.now().Before(r.ConfirmBy):
		f.reason = "확인 기한이 지나 보낼 수 없습니다. 오케스트레이터에게 다시 보내 달라고 하세요."
	default:
		f.approvable = true
	}
	return f, nil
}

func (f relayFacts) detail(left string) approvalDetail {
	r := f.relay
	lines := []string{
		"작업: " + orDash(oneLine(f.task.Issue.Title)),
		"이슈: " + orDash(oneLine(string(f.task.IssueRef))),
		"받을 워커: " + string(r.WorkerSessionID) + workerRoleWords(r),
		"",
		"지시 원문:",
	}
	lines = append(lines, textLines(r.Instruction)...)
	lines = append(lines, "", "오케스트레이터가 인용한 개발자 문장:")
	lines = append(lines, textLines(r.Evidence)...)
	if r.OutsidePlan {
		lines = append(lines, "", "승인된 계획 밖일 수 있음: "+strings.Join(r.OutsidePlanReasons, "; "))
	}
	if f.approvable {
		lines = append(lines, "", "확인 기한: "+left)
	}
	return approvalDetail{
		Kind: kindRelay, ID: string(r.ID), Title: "워커에게 이 지시를 보낼까요?", Lines: lines,
		Next:       "보내기를 서명하면 LADO가 워커를 다시 확인한 뒤 «개발자가 앱에서 확인함»을 붙여 전달합니다. 거절하면 아무것도 보내지 않습니다.",
		Approvable: f.approvable, Reason: f.reason, Binding: f.binding,
	}
}

// workerRoleWords names a part, merge or integration worker's role.
func workerRoleWords(r domain.LadoRelay) string {
	switch {
	case r.PartID != "":
		return " (" + r.WorkerRole + " " + r.PartID + ")"
	case r.WorkerRole != "":
		return " (" + r.WorkerRole + ")"
	}
	return ""
}

// textLines are text's lines as the detail shows them: an empty line is a
// gap.
func textLines(text string) []string {
	return strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
}

func (s *Service) handleRelayDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.readSession(w, r); !ok {
		return
	}
	f, err := s.relayFacts(r.Context(), domain.LadoRelayID(r.PathValue("id")))
	if err != nil {
		s.writeServiceError(w, "read a relay", err)
		return
	}
	writePhoneJSON(w, f.detail(s.minutesLeft(f.relay)))
}

// settleRelay hands a relay's decision to LADO with the passkey's proof:
// a Send confirms it with the proof given once for relay.confirm on the
// relay, a rejection closes it as the passkey's.
func (s *Service) settleRelay(ctx context.Context, b relayBinding, proof domain.LadoPresenceProof) error {
	if s.relays == nil {
		return approvalsUnavailable()
	}
	if b.Decision == relayReject {
		_, err := s.relays.Reject(ctx, domain.LadoRelayID(b.RelayID), proof.Actor())
		return err
	}
	_, err := s.relays.Confirm(ctx, ladorelay.ConfirmRequest{
		RelayID: domain.LadoRelayID(b.RelayID), WorkerSessionID: domain.SessionID(b.WorkerSessionID), InstructionSHA256: b.InstructionSHA256,
	}, oncePresence(proof, domain.LadoPresenceRelayConfirm, b.RelayID))
	return err
}
