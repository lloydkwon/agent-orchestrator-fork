package review

// LADO fork (#101): lets tests, in this package and in review_test, close a
// LADO worker's reviewer without waiting out the grace.

import (
	"testing"
	"time"
)

// SetLadoRetireGraceForTest sets the grace before a LADO worker's reviewer
// closes until the test ends.
func SetLadoRetireGraceForTest(t testing.TB, grace time.Duration) {
	t.Helper()
	previous := ladoRetireGrace.Swap(int64(grace))
	t.Cleanup(func() { ladoRetireGrace.Store(previous) })
}
