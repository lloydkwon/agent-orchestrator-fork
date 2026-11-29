//go:build windows

package cli

import (
	"context"
	"os"
	"time"
)

// attachStopSignals end an attach like the detach key does, so the console is
// restored.
var attachStopSignals = []os.Signal{os.Interrupt}

// attachResizePoll is how often the console size is read: Windows has no
// SIGWINCH, and onResize ignores an unchanged size.
const attachResizePoll = 500 * time.Millisecond

// watchAttachResize calls onResize on every poll until ctx ends.
func watchAttachResize(ctx context.Context, onResize func()) {
	ticker := time.NewTicker(attachResizePoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			onResize()
		}
	}
}
