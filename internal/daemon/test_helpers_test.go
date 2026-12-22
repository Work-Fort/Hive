// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"database/sql"
	"os"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/postgres"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

// openTestStore opens a SQLite store on a fresh copy of the migrated template.
func openTestStore(t testing.TB) (domain.Store, error) {
	return sqlite.Open(sqlitetest.Path(t))
}

// forEachTestStore runs fn on an in-memory SQLite store and, when
// HIVE_TEST_POSTGRES_DSN is set, on a fresh PostgreSQL store. The public
// schema of that database is dropped first, so point it only at a
// disposable database.
func forEachTestStore(t *testing.T, fn func(t *testing.T, store domain.Store)) {
	t.Run("sqlite", func(t *testing.T) {
		store, err := openTestStore(t)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		fn(t, store)
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HIVE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("set HIVE_TEST_POSTGRES_DSN to run PostgreSQL tests")
		}
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		if _, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
			db.Close()
			t.Fatalf("reset schema: %v", err)
		}
		db.Close()
		store, err := postgres.Open(dsn)
		if err != nil {
			t.Fatalf("open postgres: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		fn(t, store)
	})
}
