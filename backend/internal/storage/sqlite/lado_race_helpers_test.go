//go:build race

package sqlite

import (
	"database/sql"
	"testing"
)

// LADO fork (#108): upstream leaves its historical migration tests, and with
// them mustExec, out of -race builds. The LADO migration tests stay in.
func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}
