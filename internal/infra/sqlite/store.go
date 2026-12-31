// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"sync"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/Work-Fort/Hive/internal/infra/wake"
)

//go:embed migrations/*.sql
var embedMigrations embed.FS

// migrateMu serializes migrations: goose keeps its file system and dialect in
// package globals, so concurrent Opens would race on them.
var migrateMu sync.Mutex

// Store implements domain.Store using SQLite.
type Store struct {
	db   conn
	pool *sql.DB
	// guarded is set on the Store that a guarded write hands out.
	guarded *guardedTx
	// invalidated is notified when the authorization invalidation log grew.
	invalidated *wake.Notifier
	// paused is notified when a pause of agents changed.
	paused *wake.Notifier
}

// pragmas is the connection setup every store uses.
const pragmas = "?_pragma=journal_mode(wal)&_pragma=foreign_keys(on)&_pragma=secure_delete(1)"

// Open creates a new SQLite store, running migrations.
func Open(dsn string) (*Store, error) {
	return open(dsn, "")
}

// open is Open with extra connection pragmas appended (each starting with
// "&"). Only tests pass any.
func open(dsn, extraPragmas string) (*Store, error) {
	if dsn == "" {
		dsn = ":memory:"
	}

	db, err := sql.Open("sqlite", dsn+pragmas+extraPragmas)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	migrateMu.Lock()
	defer migrateMu.Unlock()
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect("sqlite3"); err != nil {
		db.Close()
		return nil, fmt.Errorf("set goose dialect: %w", err)
	}

	if err := goose.Up(db, "migrations"); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	return &Store{db: db, pool: db, invalidated: &wake.Notifier{}, paused: &wake.Notifier{}}, nil
}

// Ping verifies that the SQLite connection is alive.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.PingContext(ctx)
}

// Close closes the database connection.
func (s *Store) Close() error {
	return s.pool.Close()
}
