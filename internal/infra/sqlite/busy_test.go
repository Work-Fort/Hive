// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// templateCopy writes a migrated database file and returns its path.
func templateCopy(t *testing.T) string {
	t.Helper()
	templateOnce.Do(buildTemplate)
	if templateErr != nil {
		t.Fatal(templateErr)
	}
	path := filepath.Join(t.TempDir(), "hive.db")
	if err := os.WriteFile(path, templateData, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Another connection that has the whole file locked, as the last one to close
// does during its checkpoint, must delay Open and not fail it.
func TestOpenWaitsForLock(t *testing.T) {
	path := templateCopy(t)
	other, err := sql.Open("sqlite", path+"?_pragma=locking_mode(exclusive)&_pragma=journal_mode(wal)")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.SetMaxOpenConns(1)
	if _, err := other.Exec("UPDATE directory_meta SET revision = revision"); err != nil {
		t.Fatal(err)
	}

	opened := make(chan error, 1)
	go func() {
		s, err := open(path, testPragmas)
		if err == nil {
			err = s.Close()
		}
		opened <- err
	}()
	select {
	case err := <-opened:
		t.Fatalf("Open did not wait for the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-opened; err != nil {
		t.Fatalf("Open after the lock was released: %v", err)
	}
}

// The daemon and CLI commands open, write and close the same file at once.
func TestConcurrentOpens(t *testing.T) {
	path := templateCopy(t)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for j := range 10 {
				if err := openWriteClose(path, fmt.Sprintf("r_%d_%d", i, j)); err != nil {
					t.Errorf("opener %d, round %d: %v", i, j, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

func openWriteClose(path, id string) error {
	s, err := open(path, testPragmas)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec("INSERT INTO roles (id, name) VALUES (?, ?)", id, id); err != nil {
		_ = s.Close()
		return fmt.Errorf("write: %w", err)
	}
	return s.Close()
}

// database/sql rolls a canceled transaction back in the background, and
// sql.DB.Close doesn't wait for that. Close must, or the file stays locked.
func TestCloseWaitsForConnectionInUse(t *testing.T) {
	s, err := open(templateCopy(t), testPragmas)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		t.Errorf("Close returned with a connection in use: %v", err)
		closed <- err
	case <-time.After(100 * time.Millisecond):
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if n := s.pool.Stats().OpenConnections; n != 0 {
		t.Errorf("%d connections open after Close", n)
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}
