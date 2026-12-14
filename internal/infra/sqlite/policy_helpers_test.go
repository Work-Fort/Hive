// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"path/filepath"
	"testing"
)

const gooseDialect = "sqlite3"

func openPolicyTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
