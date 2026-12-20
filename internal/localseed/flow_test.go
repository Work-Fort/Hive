// SPDX-License-Identifier: Apache-2.0
package localseed

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
)

func flowPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "flow.json")
}

func withFlow(url, key string) map[string]any {
	m := validSeed()
	m["peers"] = map[string]any{"flow": map[string]any{"base_url": url, "key": key}}
	return m
}

func expectNoFiles(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 0 {
		t.Errorf("files next to the Flow settings = %v, %v, want none", entries, err)
	}
}

func expectPeer(t *testing.T, path, url string) {
	t.Helper()
	p, err := LoadFlowPeer(path)
	if err != nil || p.BaseURL != url || p.Key != testFlowKey {
		t.Fatalf("LoadFlowPeer: %v, %v", p, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode() != 0o600 {
		t.Errorf("file = %v, %v, want mode 0600", info, err)
	}
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("temporary file: %v", err)
	}
}

func TestApply_SavesFlowPeer(t *testing.T) {
	ctx := context.Background()
	logs := captureLog(t)
	dir := t.TempDir()
	db := filepath.Join(dir, "hive.db")
	s, err := sqlite.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	path := FlowPeerPath(db, "/nonexistent")
	if err := Apply(ctx, s, writeSeed(t, withFlow("http://flow:17200", testFlowKey)), path); err != nil {
		t.Fatal(err)
	}
	expectPeer(t, path, "http://flow:17200")

	// A later start needs no seed and leaves the file alone.
	if err := Apply(ctx, s, "/nonexistent/seed.json", path); err != nil {
		t.Fatal(err)
	}
	expectPeer(t, path, "http://flow:17200")

	if strings.Contains(logs.String(), testFlowKey[4:]) {
		t.Error("the log contains the key")
	}
	files, err := filepath.Glob(db + "*")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f == path {
			continue
		}
		if b, err := os.ReadFile(f); err != nil || strings.Contains(string(b), testFlowKey[4:]) {
			t.Errorf("%s contains the key, or: %v", filepath.Base(f), err)
		}
	}
}

func TestApply_WithoutFlowPeer(t *testing.T) {
	for name, peers := range map[string]any{"none": nil, "empty": map[string]any{}, "null": map[string]any{"flow": nil}} {
		t.Run(name, func(t *testing.T) {
			m := validSeed()
			m["peers"] = peers
			path := flowPath(t)
			if err := Apply(context.Background(), openStore(t), writeSeed(t, m), path); err != nil {
				t.Fatal(err)
			}
			expectNoFiles(t, path)
		})
	}
}

// failingStore fails after the import has saved the Flow settings, as a failed
// commit does.
type failingStore struct{ domain.Store }

var errCommit = errors.New("commit failed")

func (s failingStore) ImportLocalSeed(ctx context.Context, seed *domain.LocalSeed, beforeCommit func() error) error {
	return s.Store.ImportLocalSeed(ctx, seed, func() error {
		if err := beforeCommit(); err != nil {
			return err
		}
		return errCommit
	})
}

func TestApply_RetryAfterFailedImport(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		retry map[string]any
		url   string
	}{
		{"another peer", withFlow("http://new:1", testFlowKey), "http://new:1"},
		{"no peer", validSeed(), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, path := openStore(t), flowPath(t)
			if err := Apply(ctx, failingStore{s}, writeSeed(t, withFlow("http://old:1", testFlowKey)), path); !errors.Is(err, errCommit) {
				t.Fatalf("failing import: %v", err)
			}
			expectPeer(t, path, "http://old:1")
			if done, err := s.PolicyInitialized(ctx); err != nil || done {
				t.Fatalf("initialized after a failed import: %v, %v", done, err)
			}
			// As a crash while writing would leave.
			if err := os.WriteFile(path+".tmp", []byte("partial"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := Apply(ctx, s, writeSeed(t, c.retry), path); err != nil {
				t.Fatal(err)
			}
			if c.url == "" {
				expectNoFiles(t, path)
			} else {
				expectPeer(t, path, c.url)
			}
		})
	}
}

func TestApply_UnwritableFlowPeerFailsImport(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	path := filepath.Join(t.TempDir(), "missing", "flow.json")
	err := Apply(ctx, s, writeSeed(t, withFlow("http://flow", testFlowKey)), path)
	if err == nil || strings.Contains(err.Error(), testFlowKey[4:]) {
		t.Errorf("err = %v", err)
	}
	if done, err := s.PolicyInitialized(ctx); err != nil || done {
		t.Errorf("initialized without its Flow settings: %v, %v", done, err)
	}
}

func TestFlowPeerPath(t *testing.T) {
	for dsn, want := range map[string]string{
		"postgres://u:p@h/db":    "/state/flow-runtime.json",
		"postgresql://u:p@h/db":  "/state/flow-runtime.json",
		":memory:":               "/state/flow-runtime.json",
		"/data/hive.db":          "/data/hive.db.flow-runtime.json",
		"file:/data/hive.db?x=1": "/data/hive.db.flow-runtime.json",
	} {
		if got := FlowPeerPath(dsn, "/state"); got != want {
			t.Errorf("FlowPeerPath(%q) = %q, want %q", dsn, got, want)
		}
	}
}

func TestFlowPeer_HidesKeyWhenPrinted(t *testing.T) {
	p := FlowPeer{BaseURL: "http://flow", Key: testFlowKey}
	if out := fmt.Sprintf("%v %+v %#v %s %v", p, p, p, &p, &p); strings.Contains(out, testFlowKey[4:]) {
		t.Error("a printed peer shows its key")
	}
}
