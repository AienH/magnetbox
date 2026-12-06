// Package store is the persistence layer: a single SQLite file holding tasks,
// their file lists, login sessions and runtime settings. All schema changes go
// through ordered, transactional migrations.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a row does not exist. Callers wrap it with apperr.
var ErrNotFound = errors.New("record not found")

// Store wraps the SQLite handle.
type Store struct {
	db  *sql.DB
	log *slog.Logger
}

// migrations are applied in order; each one runs inside its own transaction.
var migrations = []string{
	`CREATE TABLE tasks (
		id              TEXT PRIMARY KEY,
		kind            TEXT NOT NULL,
		name            TEXT NOT NULL DEFAULT '',
		status          TEXT NOT NULL,
		uri             TEXT NOT NULL,
		info_hash       TEXT NOT NULL DEFAULT '',
		save_path       TEXT NOT NULL DEFAULT '',
		selected_files  TEXT NOT NULL DEFAULT '*',
		total_size      INTEGER NOT NULL DEFAULT 0,
		completed_size  INTEGER NOT NULL DEFAULT 0,
		downloaded_bytes INTEGER NOT NULL DEFAULT 0,
		uploaded_bytes  INTEGER NOT NULL DEFAULT 0,
		ratio_limit     REAL NOT NULL DEFAULT 0,
		error_message   TEXT NOT NULL DEFAULT '',
		meta            TEXT NOT NULL DEFAULT '{}',
		created_at      INTEGER NOT NULL,
		updated_at      INTEGER NOT NULL
	)`,
	`CREATE INDEX idx_tasks_status ON tasks(status)`,
	`CREATE INDEX idx_tasks_infohash ON tasks(info_hash)`,
	`CREATE TABLE task_files (
		task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		idx     INTEGER NOT NULL,
		path    TEXT NOT NULL,
		size    INTEGER NOT NULL,
		PRIMARY KEY (task_id, idx)
	)`,
	`CREATE TABLE sessions (
		token_hash    TEXT PRIMARY KEY,
		username      TEXT NOT NULL,
		created_at    INTEGER NOT NULL,
		expires_at    INTEGER NOT NULL,
		last_seen_at  INTEGER NOT NULL
	)`,
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`,
	`CREATE TABLE trash (
		id            TEXT PRIMARY KEY,
		original_path TEXT NOT NULL,
		trash_path    TEXT NOT NULL,
		name          TEXT NOT NULL DEFAULT '',
		size          INTEGER NOT NULL DEFAULT 0,
		is_dir        INTEGER NOT NULL DEFAULT 0,
		task_id       TEXT NOT NULL DEFAULT '',
		deleted_at    INTEGER NOT NULL,
		expire_at     INTEGER NOT NULL
	)`,
	`CREATE INDEX idx_trash_expire ON trash(expire_at)`,
	`CREATE TABLE download_history (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		kind        TEXT NOT NULL DEFAULT '',
		uri         TEXT NOT NULL,
		name        TEXT NOT NULL DEFAULT '',
		info_hash   TEXT NOT NULL DEFAULT '',
		total_size  INTEGER NOT NULL DEFAULT 0,
		finished_at INTEGER NOT NULL
	)`,
	`CREATE INDEX idx_history_finished ON download_history(finished_at DESC)`,
}

// Open opens (creating if needed) the database at path and brings the schema up to date.
func Open(path string, log *slog.Logger) (*Store, error) {
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(10000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(1)" +
		"&_pragma=cache_size(-20000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite: %w", err)
	}
	// A single connection serialises writers and sidesteps SQLITE_BUSY under WAL.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("pinging sqlite: %w", err)
	}
	s := &Store{db: db, log: log}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("creating schema_migrations: %w", err)
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("reading schema version: %w", err)
	}
	for i, stmt := range migrations {
		version := i + 1
		if version <= current {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("beginning migration %d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			tx.Rollback()
			return fmt.Errorf("applying migration %d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			version, time.Now().Unix()); err != nil {
			tx.Rollback()
			return fmt.Errorf("recording migration %d: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("committing migration %d: %w", version, err)
		}
		s.log.Info("applied migration", "version", version)
	}
	return nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// Ping verifies the database connection is alive.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func now() int64 { return time.Now().Unix() }

// isNotFound reports whether err is a "no rows" sentinel from database/sql.
func isNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
