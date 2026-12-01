package review

// LADO fork (#62): LADO's note at the end of a review task. For a PR that
// takes in a release of the upstream repository, LADO tells the reviewer to
// review the changes of ours instead of the whole diff with the base
// (docs/LJY-PRD/upstream-sync.ko.md). The note is of one PR head, so it goes
// in the task (task.md), not in the system prompt the worker's reviewer
// keeps. The daemon builds the launcher before it wires LADO, so LADO
// installs its source later; without one every task stays AO's.

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LadoTaskNote returns LADO's note for the review of the PR at prURL at
// headSHA that the worker session's reviewer does, or "" for none.
type LadoTaskNote func(ctx context.Context, worker domain.SessionID, prURL, headSHA string) (string, error)

var ladoTaskNote atomic.Pointer[LadoTaskNote]

// SetLadoTaskNote installs the source of LADO's review task notes; nil
// removes it. Tasks written after the call use it.
func SetLadoTaskNote(source LadoTaskNote) {
	if source == nil {
		ladoTaskNote.Store(nil)
		return
	}
	ladoTaskNote.Store(&source)
}

// ladoTaskText is LADO's notes for the PRs of spec's review queue, set apart
// from AO's task by a blank line, or "". The source is asked once per queued
// PR and head. A source error is logged and adds nothing for that PR: a
// review never waits on LADO.
func ladoTaskText(ctx context.Context, spec LaunchSpec) string {
	source := ladoTaskNote.Load()
	if source == nil {
		return ""
	}
	var notes []string
	for _, task := range ladoTaskQueue(spec) {
		note, err := (*source)(ctx, spec.WorkerID, task.PRURL, task.TargetSHA)
		if err != nil {
			slog.Default().Warn("LADO could not tell whether a pull request takes in an upstream release; the reviewer's task goes without LADO's note",
				"worker", spec.WorkerID, "pr", task.PRURL, "head", task.TargetSHA, "err", err)
			continue
		}
		if note = strings.TrimSpace(note); note != "" {
			notes = append(notes, note)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(notes, "\n\n")
}

// ladoTaskQueue is the PRs and heads of spec's review task, read the same
// way reviewQueueText lists them.
func ladoTaskQueue(spec LaunchSpec) []ports.ReviewTask {
	if len(spec.ReviewQueue) <= 1 {
		return []ports.ReviewTask{{RunID: spec.RunID, PRURL: spec.PRURL, TargetSHA: spec.TargetSHA}}
	}
	return spec.ReviewQueue
}
