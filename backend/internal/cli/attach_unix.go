//go:build !windows

package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// attachStopSignals end an attach like the detach key does, so the local
// terminal is restored. Ctrl-C itself reaches the session: raw mode turns it
// into a byte instead of SIGINT.
var attachStopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// watchAttachResize calls onResize whenever the local terminal window changes
// size (SIGWINCH) until ctx ends.
func watchAttachResize(ctx context.Context, onResize func()) {
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	for {
		select {
		case <-ctx.Done():
			return
		case <-winch:
			onResize()
		}
	}
}
