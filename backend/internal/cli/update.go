package cli

import (
	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// errUpdateFromFork is what `ao update` always answers in this fork.
//
// LADO fork (v0.16.2 sync, decision 8): upstream runs the installer from its own
// main branch here, which would replace this fork's build with one that has no
// LADO gates. The fork's builds are installed as AGENTS.md describes, so the
// command keeps its name and never runs another program.
var errUpdateFromFork = errors.New("this fork does not update itself: its installer would replace this build with one without LADO. " +
	"The fork's own auto-update installs new builds; see \"이 기계의 설치본 바꾸기\" in the fork's AGENTS.md to change the build by hand")

func newUpdateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "Explain how this fork is updated (it never updates itself)",
		Args:  noArgs,
		RunE: func(*cobra.Command, []string) error {
			return errUpdateFromFork
		},
	}
}
