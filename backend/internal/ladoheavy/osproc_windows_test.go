//go:build windows

package ladoheavy

import (
	"os"
	"testing"
)

func signalsReachChild() bool { return false }

func terminate(t *testing.T, process *os.Process) {
	t.Helper()
	_ = process.Kill()
}
