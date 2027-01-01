// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/infra/wake"
)

//go:embed migrations/*.sql
var embedMigrations embed.FS

// Store implements domain.Store using PostgreSQL.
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

// Open creates a new PostgreSQL store, running migrations.
func Open(dsn string) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	return &Store{db: db, pool: db, invalidated: &wake.Notifier{}, paused: &wake.Notifier{}}, nil
}

// migrationLockID is an arbitrary advisory lock key.
const migrationLockID = 0x68697665 // "hive"

// migrate lets daemons that start together run the migrations one at a time.
func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // ends the transaction, which only holds the lock
	if _, err := tx.Exec("SELECT pg_advisory_xact_lock($1)", migrationLockID); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	// A provider keeps its state to itself, unlike goose's package functions,
	// and ignores Go migrations that other modules of the process registered.
	fsys, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, fsys, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	_, err = provider.Up(context.Background())
	return err
}

// Ping verifies that the PostgreSQL connection is alive.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.PingContext(ctx)
}

// Close closes the database connection.
func (s *Store) Close() error {
	return s.pool.Close()
}
