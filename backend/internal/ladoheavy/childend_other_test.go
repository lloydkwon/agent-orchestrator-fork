//go:build !linux

package ladoheavy

import "testing"

// assertChildEnds is checked on Linux only: Windows ends the child through
// its job, which this test cannot observe by pid alone, and macOS cannot end
// it at all.
func assertChildEnds(t *testing.T, _ int) {
	t.Helper()
	t.Log("child end not checked on this OS")
}
