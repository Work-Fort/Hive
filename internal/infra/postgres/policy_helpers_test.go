// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"database/sql"
	"os"
	"testing"
)

const gooseDialect = "postgres"

// openPolicyTestStore opens a fresh PostgreSQL store when HIVE_TEST_POSTGRES_DSN
// is set; otherwise the test is skipped. The public schema is dropped first,
// so point it only at a disposable database.
func openPolicyTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("HIVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set HIVE_TEST_POSTGRES_DSN to run PostgreSQL store tests")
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
	s, err := Open(dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
