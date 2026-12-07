package sqlite

// LADO fork: modernc's backup API through upstream's timestamp wrapper
// (agent-orchestrator-fork#93). The chat retention makes the database file
// smaller by copying a packed copy back with the backup API on the writer
// connection (store.CompactLadoDB). Upstream's ao-sqlite driver hands out every
// connection as a timestampConn, whose embedded interface hides the methods it
// does not list, so the restore is forwarded here, in a file of our own,
// rather than in upstream's timestamp_driver.go.

import (
	"fmt"

	moderncsqlite "modernc.org/sqlite"
)

// sqliteRestorer is the part of modernc's connection the compaction needs.
type sqliteRestorer interface {
	NewRestore(srcURI string) (*moderncsqlite.Backup, error)
}

// NewRestore starts a restore of srcURI into this connection's main database,
// as modernc's own connection does.
func (c timestampConn) NewRestore(srcURI string) (*moderncsqlite.Backup, error) {
	restorer, ok := c.sqliteConn.(sqliteRestorer)
	if !ok {
		return nil, fmt.Errorf("sqlite connection %T has no backup API", c.sqliteConn)
	}
	return restorer.NewRestore(srcURI)
}
