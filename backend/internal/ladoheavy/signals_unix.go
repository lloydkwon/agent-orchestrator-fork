//go:build unix

package ladoheavy

import (
	"os"
	"syscall"
)

// passedSignals are the signals Run catches and passes to the command.
var passedSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT}

func passSignal(process *os.Process, sig os.Signal) {
	_ = process.Signal(sig)
}
