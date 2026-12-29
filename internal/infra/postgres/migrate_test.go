// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"io/fs"

	"github.com/pressly/goose/v3"
)

func migrationProvider(s *Store) (*goose.Provider, error) {
	fsys, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectPostgres, s.pool, fsys)
}

// migrateDownTo rolls s back to the given schema version.
func migrateDownTo(s *Store, version int64) error {
	p, err := migrationProvider(s)
	if err != nil {
		return err
	}
	_, err = p.DownTo(context.Background(), version)
	return err
}

// migrateUpTo applies the pending migrations up to the given version to s.
func migrateUpTo(s *Store, version int64) error {
	p, err := migrationProvider(s)
	if err != nil {
		return err
	}
	_, err = p.UpTo(context.Background(), version)
	return err
}

// migrateUp applies every pending migration to s.
func migrateUp(s *Store) error {
	p, err := migrationProvider(s)
	if err != nil {
		return err
	}
	_, err = p.Up(context.Background())
	return err
}
