package cli

// LADO fork (#113): the knowledge commands LADO's standing instructions show
// against the hooks that judge them. Every command block a role that writes
// knowledge reads, rendered by ladotask as a session gets it, must pass the
// knowledge gardener's hook decision, and a plan designer's must pass its own
// hook's, so no instruction teaches a command its hook refuses.

import (
	"context"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladotask"
)

type crossLadoSettings struct{}

func (crossLadoSettings) LadoProjectSettings(context.Context, domain.ProjectID) (domain.LadoProjectSettings, error) {
	return domain.LadoProjectSettings{LadoMode: true}, nil
}

type crossSessions map[domain.SessionID]domain.SessionRecord

func (s crossSessions) GetSession(_ context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	rec, ok := s[id]
	return rec, ok, nil
}

type crossKnowledge struct{}

func (crossKnowledge) Index(context.Context, domain.ProjectID) (ladoknowledge.Index, error) {
	return ladoknowledge.Index{ProjectID: "demo", Dir: "/state/lado/knowledge/demo",
		Prompt: "### 코드 지도 (map)\n- [[area-map]] — 영역 지도 (rev 4)\n"}, nil
}

// crossShellBlocks returns the ```sh blocks of a text.
func crossShellBlocks(text string) []string {
	var blocks []string
	for {
		_, rest, ok := strings.Cut(text, "```sh\n")
		if !ok {
			return blocks
		}
		block, after, _ := strings.Cut(rest, "\n```")
		blocks = append(blocks, block)
		text = after
	}
}

func TestLadoKnowledgeInstructionsPassTheirHooks(t *testing.T) {
	ctx := context.Background()
	gardenerID := domain.LadoGardenerClientRequestID("demo", "20261202T000000-abcdef", 1)
	sessions := crossSessions{
		"worker":   {ID: "worker", ProjectID: "demo", Kind: domain.KindWorker, ClientRequestID: domain.LadoClientRequestID("lado-queue-1", 1)},
		"designer": {ID: "designer", ProjectID: "demo", Kind: domain.KindWorker, ClientRequestID: domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1)},
		"gardener": {ID: "gardener", ProjectID: "demo", Kind: domain.KindWorker, ClientRequestID: gardenerID},
	}
	src := ladotask.PromptSource{Settings: crossLadoSettings{}, Sessions: sessions, Knowledge: crossKnowledge{}}

	gardenerText := src.KnowledgeSection(ctx, domain.KindWorker, "demo", "gardener")
	role, err := src.WorkerSection(ctx, "gardener")
	if err != nil {
		t.Fatalf("gardener's worker section: %v", err)
	}
	gardenerText += "\n" + role

	texts := map[string]string{
		"orchestrator": src.KnowledgeSection(ctx, domain.KindOrchestrator, "demo", "orchestrator"),
		"worker":       src.KnowledgeSection(ctx, domain.KindWorker, "demo", "worker"),
		"designer":     src.KnowledgeSection(ctx, domain.KindWorker, "demo", "designer"),
		"gardener":     gardenerText,
	}
	for name, text := range texts {
		blocks := crossShellBlocks(text)
		if len(blocks) == 0 {
			t.Fatalf("%s: no knowledge command blocks in:\n%s", name, text)
		}
		for _, block := range blocks {
			if !strings.HasPrefix(block, "ao lado knowledge ") {
				continue
			}
			if !ladoGardenerCommand(block) {
				t.Errorf("%s: the gardener's hook refuses a command its instructions show:\n%s", name, block)
			}
			if name == "designer" && !ladoPlanWorkerCommand(block) {
				t.Errorf("designer: the plan worker's hook refuses a command its instructions show:\n%s", block)
			}
		}
	}
	// The gardener is shown every command, its report included.
	for _, cmd := range domain.LadoKnowledgeCommands {
		if !strings.Contains(gardenerText, domain.LadoKnowledgeCommandExample(cmd)) {
			t.Errorf("the gardener's instructions do not show %s as domain gives it", cmd)
		}
	}
}
