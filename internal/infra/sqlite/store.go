// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/Work-Fort/Hive/internal/infra/wake"
)

//go:embed migrations/*.sql
var embedMigrations embed.FS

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

// pragmas is the connection setup every store uses. busy_timeout makes a
// connection wait for the locks of others, such as CLI commands or a store that
// is closing, instead of failing at once with SQLITE_BUSY. The driver sets it
// before the other pragmas, which may need a lock themselves.
const pragmas = "?_pragma=busy_timeout(5000)&_pragma=journal_mode(wal)&_pragma=foreign_keys(on)&_pragma=secure_delete(1)"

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

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	return &Store{db: db, pool: db, invalidated: &wake.Notifier{}, paused: &wake.Notifier{}}, nil
}

// migrate applies the pending migrations. A provider keeps its state to itself,
// unlike goose's package functions, and ignores Go migrations that other
// modules of the process registered.
func migrate(db *sql.DB) error {
	fsys, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, fsys, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	_, err = provider.Up(context.Background())
	return err
}

// Ping verifies that the SQLite connection is alive.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.PingContext(ctx)
}

// closeWait bounds how long Close waits for the connection.
const closeWait = 2 * time.Second

// Close closes the database connection. It first waits for a query or rollback
// in progress: database/sql rolls canceled transactions back in the background,
// and sql.DB.Close returns without waiting for connections in use, which would
// leave the file open and locked. After closeWait it closes the pool anyway.
func (s *Store) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	// The pool has one connection, so getting it means nobody else uses it.
	if c, err := s.pool.Conn(ctx); err == nil {
		_ = c.Close()
	}
	return s.pool.Close()
}
