package daemon

// LADO fork: wiring of LADO's merge of approved heads (issue #31,
// docs/LJY-PRD/adr/0015-merge-on-integration-approval.md). The merge loop
// reads LADO's store, checks a head with the verification loop's merge gate
// and AO's SCM reader, and merges through AO's PR actions, whose merge asks
// the gate once more: the same adapters the database change service merges
// with.

import (
	"log/slog"

	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladomerge"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
	prsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/pr"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

var (
	_ ladomerge.Store        = (*sqlite.Store)(nil)
	_ ladomerge.Gate         = (*ladoverify.Service)(nil)
	_ ladomerge.MergeChecker = ladoDBChangeMerger{}
	_ ladomerge.LiveHeads    = ladoLiveHeads{}
	_ ladoverify.Merges      = (*ladomerge.Service)(nil)
)

// wireLadoMerges builds LADO's merge loop and installs it in the
// verification loop, which wakes it once an approval is recorded. The daemon
// calls it once AO's PR actions exist, starts it with Start and waits for it
// with Wait at shutdown. Without AO's PR actions or SCM reader a merge stops
// as blocked for the developer.
func wireLadoMerges(store *sqlite.Store, verify *ladoverify.Service, actions prsvc.ActionManager, reader ladoPRReader, log *slog.Logger) *ladomerge.Service {
	deps := ladomerge.Deps{Store: store, Log: log}
	merger := ladoDBChangeMerger{}
	if a, ok := actions.(ladoDBChangePRActions); ok {
		merger.actions = a
	}
	deps.MergeChecker = merger
	if live := ladoDBChangeLiveHeads(reader); live != nil {
		deps.LiveHeads = live
	}
	if verify != nil {
		deps.Gate = verify
	}
	svc := ladomerge.New(deps)
	if verify != nil {
		verify.SetMerges(svc)
	}
	return svc
}
