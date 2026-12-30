// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

type fakeEnvStore struct {
	domain.RuntimeEnvStore
	entries []*domain.RuntimeEnv
	err     error
}

func (f *fakeEnvStore) ListRuntimeEnv(context.Context) ([]*domain.RuntimeEnv, error) {
	return f.entries, f.err
}

func (f *fakeEnvStore) PutRuntimeEnv(_ context.Context, e *domain.RuntimeEnv) error {
	f.entries = []*domain.RuntimeEnv{e}
	return nil
}

func TestRuntimeEnvLookupVectors(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../daemon/testdata/hive_device_grants_and_runtime_settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		RuntimeEnv struct {
			Lookups []struct {
				ID      string
				Stored  []*domain.RuntimeEnv
				Runtime string
				Env     map[string]string
			}
		} `json:"runtime_env"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.RuntimeEnv.Lookups) == 0 {
		t.Fatal("no vectors")
	}
	for _, c := range file.RuntimeEnv.Lookups {
		for _, e := range c.Stored {
			if err := e.Normalize(); err != nil {
				t.Fatal(err)
			}
		}
		s := New(Config{EnvCatalog: NewRuntimeEnvCatalog(&fakeEnvStore{entries: c.Stored})})
		got := s.envFor(context.Background(), c.Runtime)
		if !maps.Equal(got, c.Env) || (got == nil) != (c.Env == nil) {
			t.Errorf("%s: %v, want %v", c.ID, got, c.Env)
		}
	}
}

func TestRuntimeEnvCatalog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	store := &fakeEnvStore{err: errors.New("down")}
	c := NewRuntimeEnvCatalog(store)
	c.Now = func() time.Time { return now }
	mode := func() string {
		env, err := c.Env(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return env["r"]["MODE"]
	}
	if _, err := c.Env(ctx); err == nil {
		t.Error("no error without any environment")
	}
	store.err = nil
	put := func(v string) {
		if err := c.Put(ctx, &domain.RuntimeEnv{Runtime: "r", Env: map[string]string{"MODE": v}}); err != nil {
			t.Fatal(err)
		}
	}
	put("a")
	if got := mode(); got != "a" {
		t.Errorf("mode = %q", got)
	}
	if put("b"); mode() != "b" { // its own writes count at once
		t.Error("stale after a write")
	}
	// Those of another Hive count after the TTL.
	store.entries = []*domain.RuntimeEnv{{Runtime: "r", Env: map[string]string{"MODE": "c"}}}
	if now = now.Add(DefaultCatalogTTL); mode() != "c" {
		t.Error("stale after the TTL")
	}
	store.err = errors.New("down")
	if now = now.Add(DefaultCatalogTTL); mode() != "c" {
		t.Error("the last environment is not kept")
	}
}

// A replacement and a wake use what the database holds now.
func TestReplace_LiveRuntimeEnv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := NewRuntimeEnvCatalog(&fakeEnvStore{})
	s := New(Config{EnvCatalog: c})
	if got := s.wantEnv(ctx, "adjutant-acp", "dev"); len(got) != 1 {
		t.Errorf("before = %v", got)
	}
	if err := c.Put(ctx, &domain.RuntimeEnv{Runtime: "adjutant-acp", Env: map[string]string{"MODE": "a", FlowHoldTargetEnv: "x"}}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"MODE": "a", FlowHoldTargetEnv: "agent:dev"}
	if got := s.wantEnv(ctx, "adjutant-acp", "dev"); !maps.Equal(got, want) {
		t.Errorf("after = %v", got)
	}
}
