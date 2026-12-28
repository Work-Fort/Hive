// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pressly/goose/v3"
)

// testPragmas turns off fsync for test databases. They are thrown away after
// each test, so durability buys nothing, and the fsync waits were about half
// the package's run time (the migration down/up tests commit one transaction
// per migration). Every other pragma matches Open.
const testPragmas = "&_pragma=synchronous(off)"

// The package's own tests can't import sqlitetest (it imports this package),
// so they keep this copy of its template logic: migrate once, then give each
// test a private file copy.
var (
	templateOnce sync.Once
	templateData []byte
	templateErr  error
)

func buildTemplate() {
	dir, err := os.MkdirTemp("", "hive-sqlite-template")
	if err != nil {
		templateErr = err
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "hive.db")
	s, err := open(path, testPragmas)
	if err != nil {
		templateErr = err
		return
	}
	// Closing checkpoints the WAL, so the main file holds the whole schema.
	if templateErr = s.Close(); templateErr != nil {
		return
	}
	templateData, templateErr = os.ReadFile(path)
}

// openTestCopy opens a store on a fresh copy of the migrated template and
// closes it when the test ends.
func openTestCopy(t testing.TB) *Store {
	t.Helper()
	templateOnce.Do(buildTemplate)
	if templateErr != nil {
		t.Fatalf("build sqlite template: %v", templateErr)
	}
	path := filepath.Join(t.TempDir(), "hive.db")
	if err := os.WriteFile(path, templateData, 0o600); err != nil {
		t.Fatalf("copy sqlite template: %v", err)
	}
	s, err := open(path, testPragmas)
	if err != nil {
		t.Fatalf("open sqlite test store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// OpenTestStore exposes openTestCopy to the external sqlite_test package.
func OpenTestStore(t testing.TB) *Store { return openTestCopy(t) }

// migrationProvider returns a goose provider for s. Unlike goose's package
// functions it keeps no global state, so migration tests can run in parallel.
func migrationProvider(s *Store) (*goose.Provider, error) {
	fsys, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectSQLite3, s.pool, fsys)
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

// migrateUp applies every pending migration to s.
func migrateUp(s *Store) error {
	p, err := migrationProvider(s)
	if err != nil {
		return err
	}
	_, err = p.Up(context.Background())
	return err
}

// migrateUpTo applies pending migrations to s up to the given version.
func migrateUpTo(s *Store, version int64) error {
	p, err := migrationProvider(s)
	if err != nil {
		return err
	}
	_, err = p.UpTo(context.Background(), version)
	return err
}
