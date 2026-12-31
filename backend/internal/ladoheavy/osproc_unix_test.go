//go:build unix

package ladoheavy

import (
	"os"
	"syscall"
	"testing"
)

func signalsReachChild() bool { return true }

func terminate(t *testing.T, process *os.Process) {
	t.Helper()
	if err := process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
}
