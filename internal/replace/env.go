// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

// RuntimeEnvCatalog reads the environment variables of each runtime from the
// database, with a short cache that its own writes invalidate (see
// DefaultCatalogTTL).
type RuntimeEnvCatalog struct {
	Store domain.RuntimeEnvStore
	// TTL is how long a read stays cached; zero means DefaultCatalogTTL.
	TTL time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex
	env    map[string]map[string]string
	loaded time.Time
	valid  bool
}

// NewRuntimeEnvCatalog returns a catalog of store.
func NewRuntimeEnvCatalog(store domain.RuntimeEnvStore) *RuntimeEnvCatalog {
	return &RuntimeEnvCatalog{Store: store}
}

func (c *RuntimeEnvCatalog) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Env returns the variables by runtime; a runtime without variables has an
// empty map. When the database cannot be read, it returns the last map it
// read, if any, and the error otherwise. Callers must not change the map.
func (c *RuntimeEnvCatalog) Env(ctx context.Context) (map[string]map[string]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl := c.TTL
	if ttl <= 0 {
		ttl = DefaultCatalogTTL
	}
	if c.valid && c.now().Sub(c.loaded) < ttl {
		return c.env, nil
	}
	list, err := c.Store.ListRuntimeEnv(ctx)
	if err != nil {
		if c.env != nil {
			log.Warn("cannot read the runtime environment; using the last one read", "err", err)
			return c.env, nil
		}
		return nil, err
	}
	env := make(map[string]map[string]string, len(list))
	for _, e := range list {
		env[e.Runtime] = e.Env
	}
	c.env, c.loaded, c.valid = env, c.now(), true
	return env, nil
}

// List returns every entry ordered by runtime.
func (c *RuntimeEnvCatalog) List(ctx context.Context) ([]*domain.RuntimeEnv, error) {
	return c.Store.ListRuntimeEnv(ctx)
}

// Put creates or replaces one entry (see domain.RuntimeEnvStore).
func (c *RuntimeEnvCatalog) Put(ctx context.Context, e *domain.RuntimeEnv) error {
	defer c.Invalidate()
	return c.Store.PutRuntimeEnv(ctx, e)
}

// Delete removes one entry.
func (c *RuntimeEnvCatalog) Delete(ctx context.Context, runtime string) error {
	defer c.Invalidate()
	return c.Store.DeleteRuntimeEnv(ctx, runtime)
}

// Import stores envs unless the one-time import is over, and reports whether
// it did.
func (c *RuntimeEnvCatalog) Import(ctx context.Context, envs []*domain.RuntimeEnv) (bool, error) {
	defer c.Invalidate()
	return c.Store.ImportRuntimeEnv(ctx, envs)
}

// Invalidate makes the next read go to the database.
func (c *RuntimeEnvCatalog) Invalidate() {
	c.mu.Lock()
	c.valid = false
	c.mu.Unlock()
}

// runtimeEnv returns the environment variables of each runtime: those in the
// database when the service has an EnvCatalog, else Config.Env. It is the one
// place the lookups read them from.
func (s *Service) runtimeEnv(ctx context.Context) map[string]map[string]string {
	if s == nil {
		return nil
	}
	if s.EnvCatalog == nil {
		return s.Env
	}
	env, err := s.EnvCatalog.Env(ctx)
	if err != nil {
		s.log().Warn("cannot read the runtime environment", "err", err)
	}
	return env
}
