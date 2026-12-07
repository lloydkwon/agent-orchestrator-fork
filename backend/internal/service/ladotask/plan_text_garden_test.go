package ladotask

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
)

// recordGardener records a knowledge gardener session of the demo project.
func recordGardener(t *testing.T, pf *planFixture, harness domain.AgentHarness) domain.SessionID {
	t.Helper()
	id := domain.LadoGardenerClientRequestID("demo", "run-1", 1)
	rec, err := pf.store.CreateSession(context.Background(), domain.SessionRecord{ProjectID: "demo", Kind: domain.KindWorker, Harness: harness,
		ClientRequestID: id, ClientRequestHash: domain.LadoGardenerHash(id), CreatedAt: pf.now, UpdatedAt: pf.now})
	if err != nil {
		t.Fatal(err)
	}
	return rec.ID
}

// knowledgeOf cuts a session's knowledge section out of its instructions.
func knowledgeOf(t *testing.T, section string) string {
	t.Helper()
	_, knowledge, ok := strings.Cut(section, knowledgeHeading+"\n\n")
	if !ok {
		t.Fatalf("no knowledge section:\n%s", section)
	}
	if i := strings.Index(knowledge, "\n## "); i >= 0 {
		knowledge = knowledge[:i]
	}
	return knowledge
}

// shellBlocks returns the ```sh blocks of a text.
func shellBlocks(text string) []string {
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

// Each role gets the commands it may run, every command block is the
// domain's example as it is (so the gardener's hook and the CLI take it), and
// every writing role is told to update the note on the same area first.
func TestKnowledgeSectionCommandsByRole(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	orchestrator, worker, designer, critic := knowledgeSessions(t, pf)
	gardener := recordGardener(t, pf, domain.HarnessClaudeCode)
	knowledge := &fakeKnowledge{index: ladoknowledge.Index{ProjectID: "demo", Dir: "/state/lado/knowledge/demo",
		Notes:  []domain.LadoKnowledgeEntry{{Slug: "a", Title: "A", Kind: domain.LadoKnowledgeMap, Revision: 2}},
		Prompt: "### 코드 지도 (map)\n- [[a]] — A (rev 2)\n"}}
	source := PromptSource{Settings: pf.store, Sessions: pf.store, Policies: pf.store, Knowledge: knowledge}

	tidy := []domain.LadoKnowledgeCommand{domain.LadoKnowledgeCommandWrite, domain.LadoKnowledgeCommandArchive,
		domain.LadoKnowledgeCommandMerge, domain.LadoKnowledgeCommandRestore, domain.LadoKnowledgeCommandConfirm}
	for _, tc := range []struct {
		name string
		kind domain.SessionKind
		id   domain.SessionID
		cmds []domain.LadoKnowledgeCommand
	}{
		{"orchestrator", domain.KindOrchestrator, orchestrator, tidy},
		{"worker", domain.KindWorker, worker, tidy},
		{"designer", domain.KindWorker, designer, []domain.LadoKnowledgeCommand{domain.LadoKnowledgeCommandWrite}},
		{"critic", domain.KindWorker, critic, nil},
		{"gardener", domain.KindWorker, gardener, domain.LadoKnowledgeCommands},
	} {
		t.Run(tc.name, func(t *testing.T) {
			section, err := source.Section(ctx, tc.kind, "demo", tc.id, domain.HarnessClaudeCode)
			if err != nil {
				t.Fatalf("Section: %v", err)
			}
			knowledge := knowledgeOf(t, section)
			var want []string
			for _, cmd := range tc.cmds {
				want = append(want, domain.LadoKnowledgeCommandExample(cmd))
				if !strings.Contains(knowledge, domain.LadoKnowledgeCommandUsage(cmd)) {
					t.Errorf("the section lacks the form of %s:\n%s", cmd, knowledge)
				}
			}
			got := shellBlocks(knowledge)
			if !slices.Equal(got, want) {
				t.Fatalf("command blocks = %q\nwant the domain examples %q", got, want)
			}
			for i, block := range got {
				ok, err := domain.LadoKnowledgeCommandMatches(tc.cmds[i], block)
				if err != nil || !ok {
					t.Fatalf("example of %s does not match its grammar: %v\n%s", tc.cmds[i], err, block)
				}
			}
			if got := strings.Contains(knowledge, knowledgeSameArea); got != (len(tc.cmds) > 0) {
				t.Fatalf("same-area guidance present = %v, want %v:\n%s", got, len(tc.cmds) > 0, knowledge)
			}
			// No other command of the grammar shows up in prose either.
			for _, cmd := range domain.LadoKnowledgeCommands {
				if !slices.Contains(tc.cmds, cmd) && strings.Contains(knowledge, "ao lado knowledge "+string(cmd)) {
					t.Fatalf("the %s's section shows %s:\n%s", tc.name, cmd, knowledge)
				}
			}
		})
	}

	// The designer's hook takes only write: its guidance, before the index,
	// says nothing of archiving or merging.
	section, err := source.Section(ctx, domain.KindWorker, "demo", designer, domain.HarnessClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	guidance, _, _ := strings.Cut(knowledgeOf(t, section), "\nThe notes, by kind")
	for _, word := range []string{"archive", "merge", "restore", "confirm", "superseded", "--from", "garden"} {
		if strings.Contains(strings.ToLower(guidance), word) {
			t.Fatalf("the designer's knowledge section mentions %q:\n%s", word, guidance)
		}
	}
}

// A gardener gets its own role instead of AO's worker role, the knowledge
// section with every command, and neither the database changes nor the
// project skills and agents section, on Claude Code and Codex alike.
func TestGardenerSection(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	knowledge := &fakeKnowledge{index: ladoknowledge.Index{ProjectID: "demo", Dir: "/state/lado/knowledge/demo",
		Notes:  []domain.LadoKnowledgeEntry{{Slug: "a", Title: "A", Kind: domain.LadoKnowledgeMap, Revision: 2}},
		Prompt: "### 코드 지도 (map)\n- [[a]] — A (rev 2)\n"}}
	source := PromptSource{Settings: pf.store, Sessions: pf.store, Policies: pf.store, Knowledge: knowledge,
		DBChanges: &fakeDBChanges{settings: dbChangeSettingsOn()}, References: &fakeReferences{refs: demoReferences}}
	_, worker, _, _ := knowledgeSessions(t, pf)

	// The other sections are configured: a plain worker gets them.
	plain, err := source.Section(ctx, domain.KindWorker, "demo", worker, domain.HarnessClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain, dbChangeHeading) || !strings.Contains(plain, referencesHeading) || strings.Contains(plain, gardenerHeading) {
		t.Fatalf("a plain worker's sections:\n%s", plain)
	}

	for _, harness := range []domain.AgentHarness{domain.HarnessClaudeCode, domain.HarnessCodex} {
		gardener := recordGardener(t, pf, harness)
		section, err := source.Section(ctx, domain.KindWorker, "demo", gardener, harness)
		if err != nil {
			t.Fatalf("Section: %v", err)
		}
		role := strings.Index(section, gardenerHeading)
		know := strings.Index(section, knowledgeHeading)
		if role < 0 || know <= role {
			t.Fatalf("%s gardener's sections out of order:\n%s", harness, section)
		}
		if strings.Contains(section, dbChangeHeading) || strings.Contains(section, referencesHeading) || strings.Contains(section, "## LADO plan worker") {
			t.Fatalf("%s gardener got another role's section:\n%s", harness, section)
		}
		if got := source.DBChangeSection(ctx, domain.KindWorker, "demo", gardener); got != "" {
			t.Fatalf("DBChangeSection = %q", got)
		}
		if got := source.ReferencesSection(ctx, domain.KindWorker, "demo", gardener, harness); got != "" {
			t.Fatalf("ReferencesSection = %q", got)
		}
		text, err := source.WorkerSection(ctx, gardener)
		if err != nil || text != gardenerSection("demo", "run-1") {
			t.Fatalf("WorkerSection = %q, %v", text, err)
		}
	}

	text := gardenerSection("demo", "run-1")
	for _, want := range []string{
		"it overrides the worker role above",
		"Do not implement anything, change the repository, open pull requests or report to an orchestrator",
		"- Project: demo, run: run-1",
		gardenerReadOnly,
		"`ao lado plan submit`",
		"LADO_KNOWLEDGE_GARDEN_LIMIT",
		"LADO_KNOWLEDGE_GARDEN_CLOSED",
		"LADO_KNOWLEDGE_CHANGED",
		"`confirm` it",
		"`write --base`",
		"`merge` them",
		"`archive` it",
		"report only keep",
		"`ao lado knowledge garden-report`",
		"confirm, update, merge, archive, restore, keep",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the gardener's section lacks %q:\n%s", want, text)
		}
	}
	// Its only command block is in the knowledge section, from the domain.
	if blocks := shellBlocks(text); len(blocks) != 0 {
		t.Fatalf("the gardener's role shows command blocks %q", blocks)
	}
}
