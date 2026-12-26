package store

// LADO fork: the size of the database file and making it smaller (issue #110).
// A database made before has auto_vacuum NONE: deleted rows only leave free
// pages, which new rows use again. One compaction at a start, when nothing
// else writes, makes it INCREMENTAL; from then on a little can go back to the
// file system after each batch of a clean.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	moderncsqlite "modernc.org/sqlite"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	// ladoCompactDir is the folder of a compaction under the data folder.
	ladoCompactDir = "lado-compact"
	// ladoCompactStepPages is how many pages one step copies back: half a MiB,
	// so that a stop is seen soon on a disk that is busy too.
	ladoCompactStepPages = 128
)

const ladoDBSizeSQL = `SELECT
	(SELECT page_size FROM pragma_page_size),
	(SELECT page_count FROM pragma_page_count),
	(SELECT freelist_count FROM pragma_freelist_count),
	(SELECT auto_vacuum FROM pragma_auto_vacuum)`

// LadoDBSize reads the database's size as last committed. The log beside the
// file is not part of it.
func (s *Store) LadoDBSize(ctx context.Context) (domain.LadoDBSize, error) {
	size, err := scanLadoDBSize(s.readDB.QueryRowContext(ctx, ladoDBSizeSQL))
	if err != nil {
		return domain.LadoDBSize{}, fmt.Errorf("read database size: %w", err)
	}
	return size, nil
}

// IncrementalVacuumLadoDB gives at most maxPages free pages back to the file
// system in one transaction and returns how many. It does nothing unless
// auto_vacuum is domain.LadoAutoVacuumIncremental. The file itself shrinks
// when the log is next checkpointed.
func (s *Store) IncrementalVacuumLadoDB(ctx context.Context, maxPages int) (int64, error) {
	if maxPages <= 0 {
		// SQLite would take 0 as no limit.
		return 0, nil
	}
	if err := s.writeMu.LockContext(ctx); err != nil {
		return 0, err
	}
	defer s.writeMu.Unlock()
	before, err := scanLadoDBSize(s.writeDB.QueryRowContext(ctx, ladoDBSizeSQL))
	if err != nil {
		return 0, fmt.Errorf("read database size: %w", err)
	}
	if before.AutoVacuum != domain.LadoAutoVacuumIncremental || before.FreelistCount == 0 {
		return 0, nil
	}
	if err := drainLadoPragma(ctx, s.writeDB, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, maxPages)); err != nil {
		return 0, err
	}
	after, err := scanLadoDBSize(s.writeDB.QueryRowContext(ctx, ladoDBSizeSQL))
	if err != nil {
		return 0, fmt.Errorf("read database size: %w", err)
	}
	return max(before.PageCount-after.PageCount, 0), nil
}

// CheckpointLadoDB writes the log back into the database file and empties it,
// so that the file takes its real size. It reports false when a reader still
// needs the log, which is no error: the file shrinks at a later checkpoint.
func (s *Store) CheckpointLadoDB(ctx context.Context) (bool, error) {
	if err := s.writeMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.writeMu.Unlock()
	return checkpointLadoDB(ctx, s.writeDB)
}

// CompactLadoDB rewrites the database file without its free pages and turns
// auto_vacuum to incremental. It holds the only writer until it ends, so only
// the daemon's start calls it, before anything else runs. The caller checks
// domain.CheckLadoCompact first and bounds ctx with a time limit.
//
// It is a VACUUM in two halves, because SQLite does not stop a plain one while
// it copies the packed pages back, which takes most of its time on a large
// file: VACUUM INTO writes a packed copy, and the backup API copies that back
// a few pages at a time in one transaction. When ctx ends before that
// transaction does, SQLite rolls back: the rows and auto_vacuum stay as they
// were and ctx's error comes back. A stop after it is no error: the rewrite
// is done, and a later checkpoint brings the log into the file. There the one
// step that does not stop is the sync of the log to the disk.
//
// The copy and SQLite's temporary files go into a folder of their own under
// dataDir, because AO keeps its state there, and are removed again.
func (s *Store) CompactLadoDB(ctx context.Context, dataDir string) (result domain.LadoDBCompaction, err error) {
	if err := s.writeMu.LockContext(ctx); err != nil {
		return domain.LadoDBCompaction{}, err
	}
	defer s.writeMu.Unlock()
	if err := s.RemoveLadoCompactFiles(dataDir); err != nil {
		return domain.LadoDBCompaction{}, fmt.Errorf("compact database: %w", err)
	}
	dir := filepath.Join(dataDir, ladoCompactDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return domain.LadoDBCompaction{}, fmt.Errorf("compact database: create temporary folder: %w", err)
	}
	defer func() { err = errors.Join(err, s.RemoveLadoCompactFiles(dataDir)) }()
	if result, err = s.compactLadoDB(ctx, dir); err != nil {
		return result, fmt.Errorf("compact database: %w", err)
	}
	if _, err := checkpointLadoDB(ctx, s.writeDB); err != nil && ctx.Err() == nil {
		return result, fmt.Errorf("compact database: %w", err)
	}
	return result, nil
}

// compactLadoDB does both halves of CompactLadoDB and reads the sizes around
// them.
func (s *Store) compactLadoDB(ctx context.Context, dir string) (result domain.LadoDBCompaction, err error) {
	if result.Before, err = scanLadoDBSize(s.writeDB.QueryRowContext(ctx, ladoDBSizeSQL)); err != nil {
		return domain.LadoDBCompaction{}, fmt.Errorf("read size: %w", err)
	}
	result.After = result.Before
	if err := s.rewriteLadoDB(ctx, dir, result.Before.AutoVacuum); err != nil {
		return result, err
	}
	result.Vacuumed = true
	if result.After, err = scanLadoDBSize(s.writeDB.QueryRowContext(context.WithoutCancel(ctx), ladoDBSizeSQL)); err != nil {
		return result, fmt.Errorf("read size: %w", err)
	}
	return result, nil
}

// rewriteLadoDB works on the writer connection, which it keeps and leaves as it
// was: closing it would make the file system write the whole log first.
func (s *Store) rewriteLadoDB(ctx context.Context, dir string, autoVacuum int64) (err error) {
	// The reader only watches for commits of another connection.
	reader, err := s.readDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, reader.Close()) }()
	conn, err := s.writeDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	// What is changed on the connection is put back even when ctx ended.
	restoreCtx := context.WithoutCancel(ctx)
	restoreTemp, err := setLadoTempDir(ctx, conn, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, restoreTemp(restoreCtx)) }()
	synchronous, err := ladoPragmaInt(ctx, conn, "synchronous")
	if err != nil {
		return err
	}
	autoCheckpoint, err := ladoPragmaInt(ctx, conn, "wal_autocheckpoint")
	if err != nil {
		return err
	}
	set := func(ctx context.Context, pragma string, value int64) error {
		return drainLadoPragma(ctx, conn, fmt.Sprintf(`PRAGMA %s = %d`, pragma, value))
	}
	defer func() {
		if err != nil {
			// The new auto_vacuum only waits in the connection; a later VACUUM
			// on it would still take it.
			err = errors.Join(err, set(restoreCtx, "auto_vacuum", autoVacuum))
		}
		err = errors.Join(err, set(restoreCtx, "synchronous", synchronous), set(restoreCtx, "wal_autocheckpoint", autoCheckpoint))
	}()

	if err := set(ctx, "auto_vacuum", domain.LadoAutoVacuumIncremental); err != nil {
		return err
	}
	// Read after the pragma: on a file that is incremental already it commits.
	version, err := ladoPragmaInt(ctx, reader, "data_version")
	if err != nil {
		return err
	}
	// The packed copy need not survive a crash, and syncing it whole would be a
	// long step that does not stop. The database gets its sync back before the
	// copy goes into it.
	if err := set(ctx, "synchronous", 0); err != nil {
		return err
	}
	packed := filepath.Join(dir, "packed.db")
	if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, packed); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	if err := set(ctx, "synchronous", synchronous); err != nil {
		return err
	}
	// Without this the next statement on the connection would checkpoint the
	// whole log, where a stop does not reach it; CompactLadoDB does it instead.
	if err := set(ctx, "wal_autocheckpoint", 0); err != nil {
		return err
	}
	return conn.Raw(func(driverConn any) error {
		restorer, ok := driverConn.(interface {
			NewRestore(srcURI string) (*moderncsqlite.Backup, error)
		})
		if !ok {
			return fmt.Errorf("copy the packed pages back: %T has no backup API", driverConn)
		}
		// Escaped like the database's own URI, so no character of the path is
		// read as a part of it.
		uri := "file:" + (&url.URL{Path: packed}).EscapedPath() + "?mode=ro"
		backup, err := restorer.NewRestore(uri)
		if err != nil {
			return fmt.Errorf("copy the packed pages back: %w", err)
		}
		if err := copyLadoPagesBack(ctx, backup, reader, version); err != nil {
			// Finishing a copy that did not reach its end rolls it back.
			_ = backup.Finish()
			return fmt.Errorf("copy the packed pages back: %w", err)
		}
		return backup.Finish()
	})
}

// copyLadoPagesBack copies every page of the packed copy into the database.
// The first step takes the write lock; the copy is stale, and nothing is
// written, when another connection committed between its start and that.
func copyLadoPagesBack(ctx context.Context, backup *moderncsqlite.Backup, reader ladoDBQuerier, version int64) error {
	for pages := int32(1); ; pages = ladoCompactStepPages {
		if err := ctx.Err(); err != nil {
			return err
		}
		more, err := backup.Step(pages)
		if err != nil || !more {
			return err
		}
		if pages > 1 {
			continue
		}
		now, err := ladoPragmaInt(ctx, reader, "data_version")
		if err != nil {
			return err
		}
		if now != version {
			return errors.New("the database changed during the rewrite")
		}
	}
}

// RemoveLadoCompactFiles removes what a compaction left under dataDir when the
// daemon died in the middle of it. The daemon's start calls it: the files can
// be as large as the database, and nothing reads them.
func (s *Store) RemoveLadoCompactFiles(dataDir string) error {
	if err := os.RemoveAll(filepath.Join(dataDir, ladoCompactDir)); err != nil {
		return fmt.Errorf("remove temporary folder: %w", err)
	}
	return nil
}

// ladoPragmaInt reads a pragma whose value is a number.
func ladoPragmaInt(ctx context.Context, db ladoDBQuerier, pragma string) (int64, error) {
	var value int64
	if err := db.QueryRowContext(ctx, `PRAGMA `+pragma).Scan(&value); err != nil {
		return 0, fmt.Errorf("read %s: %w", pragma, err)
	}
	return value, nil
}

// setLadoTempDir makes SQLite write its temporary files under dir and returns
// what puts the old folder back. The setting is the process's, not the
// connection's.
func setLadoTempDir(ctx context.Context, conn *sql.Conn, dir string) (func(context.Context) error, error) {
	var previous string
	// The pragma returns no row while no folder is set.
	if err := conn.QueryRowContext(ctx, `PRAGMA temp_store_directory`).Scan(&previous); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read temporary folder: %w", err)
	}
	set := func(ctx context.Context, to string) error {
		_, err := conn.ExecContext(ctx, `PRAGMA temp_store_directory = '`+strings.ReplaceAll(to, `'`, `''`)+`'`)
		return err
	}
	restore := func(ctx context.Context) error {
		if err := set(ctx, previous); err != nil {
			return fmt.Errorf("restore temporary folder: %w", err)
		}
		return nil
	}
	if err := set(ctx, dir); err != nil {
		// SQLite may have taken the folder before ctx ended the call.
		return nil, errors.Join(fmt.Errorf("set temporary folder: %w", err), restore(context.WithoutCancel(ctx)))
	}
	return restore, nil
}

// ladoDBQuerier is the part of *sql.DB and *sql.Conn the pragmas need.
type ladoDBQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// checkpointLadoDB reports whether the whole log went into the file.
func checkpointLadoDB(ctx context.Context, db ladoDBQuerier) (bool, error) {
	var busy, log, moved int64
	if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &moved); err != nil {
		return false, fmt.Errorf("checkpoint database: %w", err)
	}
	return busy == 0, nil
}

// drainLadoPragma runs a pragma to its end: an incremental vacuum does one page
// for each row that is read.
func drainLadoPragma(ctx context.Context, db ladoDBQuerier, pragma string) error {
	rows, err := db.QueryContext(ctx, pragma)
	if err != nil {
		return fmt.Errorf("%s: %w", pragma, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", pragma, err)
	}
	return rows.Close()
}

func scanLadoDBSize(row *sql.Row) (domain.LadoDBSize, error) {
	var size domain.LadoDBSize
	err := row.Scan(&size.PageSize, &size.PageCount, &size.FreelistCount, &size.AutoVacuum)
	return size, err
}
