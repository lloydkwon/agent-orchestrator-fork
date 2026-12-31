//go:build !linux && !windows

package ladoheavy

import (
	"os"
	"os/exec"
)

// childProcess starts cmd, sends it on started, and waits for it. macOS and
// the BSDs have no way to end a child with its parent, so a command whose
// wrapper is killed outright keeps running; its turn is freed all the same.
func childProcess(cmd *exec.Cmd, started chan<- *os.Process) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	started <- cmd.Process
	return cmd.Wait()
}
