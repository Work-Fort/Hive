// SPDX-License-Identifier: Apache-2.0

// Package sqlitetest gives tests their own fully migrated SQLite store
// without running every migration for each test. The first call migrates a
// template database once per test binary; every call then gets a private
// file copy of it, so tests stay isolated.
package sqlitetest

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/infra/sqlite"
)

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
	s, err := sqlite.Open(path)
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

// Path writes a fresh copy of the migrated template into the test's temp
// directory and returns its path.
func Path(t testing.TB) string {
	t.Helper()
	templateOnce.Do(buildTemplate)
	if templateErr != nil {
		t.Fatalf("build sqlite template: %v", templateErr)
	}
	path := filepath.Join(t.TempDir(), "hive.db")
	if err := os.WriteFile(path, templateData, 0o600); err != nil {
		t.Fatalf("copy sqlite template: %v", err)
	}
	return path
}
