//go:build !linux

package ladodisplay

import (
	"context"
	"errors"
	"testing"
)

func TestWorkerDisplayUnavailableOffLinux(t *testing.T) {
	_, _, err := New(Options{DataDir: t.TempDir()}).WorkerDisplay(context.Background())
	if !errors.Is(err, ErrXvfbUnavailable) {
		t.Fatalf("WorkerDisplay error = %v, want ErrXvfbUnavailable", err)
	}
}
