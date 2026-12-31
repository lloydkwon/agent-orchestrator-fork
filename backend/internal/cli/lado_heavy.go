package cli

// LADO fork: `ao lado heavy -- <command>` (docs/LJY-PRD/TDD.md §5.13; issue
// #257 in the LJY981008 fork, #118 here) runs one heavy build or test of a LADO
// execution worker in a computer-wide turn. It waits for a turn when the
// daemon's policy asks for one, then runs the command with its standard input,
// output, signals and exit code passed through (backend/internal/ladoheavy).
// The command hook refuses a worker's heavy command that does not run through
// it (lado_heavy_guard.go).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
)

// ladoHeavyRun runs one command in a turn. Tests replace it.
var ladoHeavyRun = ladoheavy.Run

func newLadoHeavyCommand(_ *commandContext) *cobra.Command {
	return &cobra.Command{
		Use:   "heavy -- <command> [args...]",
		Short: "Run a heavy build or test in a turn shared by every LADO worker on this computer",
		Long: "Waits for a heavy-run turn, then runs the command with its input, output, signals and exit code passed through. " +
			"At most the number of turns set in LADO's Runs settings run at once across this computer; the rest wait in line " +
			"and print their place, what runs ahead of them and for how long. When turns are off, or the turn itself fails, " +
			"the command runs at once.\n\n" +
			"Wrap only the heavy command, so a shell line stays one command per turn:\n\n" +
			"  cd app && ao lado heavy -- ./gradlew build\n" +
			"  ao lado heavy -- sh -c 'cd app && ./gradlew build'    the whole script runs in one turn\n" +
			"  ao lado heavy -- timeout 600 go test ./...           a time limit goes inside, so the wait does not count",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
				return cmd.Help()
			}
			if len(args) > 0 && args[0] == "--" {
				args = args[1:]
			}
			if len(args) == 0 || args[0] == "" {
				return usageError{errors.New("usage: ao lado heavy -- <command> [args...]")}
			}
			dataDir, err := ladoHeavyDataDir()
			if err != nil {
				return err
			}
			// Run passes signals to the command itself, so the command's
			// context is not cancelled by one.
			code, err := ladoHeavyRun(context.WithoutCancel(cmd.Context()), ladoheavy.Request{
				DataDir: dataDir,
				Session: domain.SessionID(strings.TrimSpace(os.Getenv("AO_SESSION_ID"))),
				Argv:    args,
				Stdin:   cmd.InOrStdin(),
				Stdout:  cmd.OutOrStdout(),
				Stderr:  cmd.ErrOrStderr(),
			})
			if err != nil {
				return exitError{code: code, err: fmt.Errorf("ao lado heavy: %w", err)}
			}
			if code != 0 {
				return exitError{code: code, err: fmt.Errorf("ao lado heavy: %s exited with code %d", args[0], code)}
			}
			return nil
		},
	}
}

// ladoHeavyDataDir is the data folder whose turns the command takes: the
// session's AO_DATA_DIR, or AO's own outside a session.
func ladoHeavyDataDir() (string, error) {
	if dataDir := strings.TrimSpace(os.Getenv("AO_DATA_DIR")); dataDir != "" {
		return dataDir, nil
	}
	cfg, err := config.Load()
	if err != nil {
		return "", fmt.Errorf("find AO's data folder: %w", err)
	}
	return cfg.DataDir, nil
}
