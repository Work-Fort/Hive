// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

// DefaultCatalogTTL is how long a RuntimeImageCatalog trusts what it read.
// Writes through the catalog take effect at once; the TTL only covers writes
// by other Hive instances.
const DefaultCatalogTTL = 10 * time.Second

// RuntimeImageCatalog reads the runtime images from the database, with a
// short cache that its own writes invalidate.
type RuntimeImageCatalog struct {
	Store domain.RuntimeImageStore
	// TTL is how long a read stays cached; zero means DefaultCatalogTTL.
	TTL time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex
	images Images
	loaded time.Time
	valid  bool
}

// NewRuntimeImageCatalog returns a catalog of store.
func NewRuntimeImageCatalog(store domain.RuntimeImageStore) *RuntimeImageCatalog {
	return &RuntimeImageCatalog{Store: store}
}

func (c *RuntimeImageCatalog) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *RuntimeImageCatalog) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}
	return DefaultCatalogTTL
}

// Images returns the map. When the database cannot be read, it returns the
// last map it read, if any, and the error otherwise.
func (c *RuntimeImageCatalog) Images(ctx context.Context) (Images, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.valid && c.now().Sub(c.loaded) < c.ttl() {
		return c.images, nil
	}
	list, err := c.Store.ListRuntimeImages(ctx)
	if err != nil {
		if c.images != nil {
			log.Warn("cannot read the runtime images; using the last ones read", "err", err)
			return c.images, nil
		}
		return nil, err
	}
	images := Images{}
	for _, i := range list {
		if images[i.Runtime] == nil {
			images[i.Runtime] = map[string]string{}
		}
		images[i.Runtime][i.ToolSet] = i.Image
	}
	c.images, c.loaded, c.valid = images, c.now(), true
	return images, nil
}

// List returns every entry ordered by runtime and tool set.
func (c *RuntimeImageCatalog) List(ctx context.Context) ([]*domain.RuntimeImage, error) {
	return c.Store.ListRuntimeImages(ctx)
}

// Put creates or replaces one entry (see domain.RuntimeImageStore).
func (c *RuntimeImageCatalog) Put(ctx context.Context, i *domain.RuntimeImage) error {
	defer c.Invalidate()
	return c.Store.PutRuntimeImage(ctx, i)
}

// Delete removes one entry.
func (c *RuntimeImageCatalog) Delete(ctx context.Context, runtime, toolSet string) error {
	defer c.Invalidate()
	return c.Store.DeleteRuntimeImage(ctx, runtime, toolSet)
}

// Invalidate makes the next read go to the database.
func (c *RuntimeImageCatalog) Invalidate() {
	c.mu.Lock()
	c.valid = false
	c.mu.Unlock()
}

// Import stores images while the database has none (the one-time import of
// --runtime-images) and reports whether it did.
func (c *RuntimeImageCatalog) Import(ctx context.Context, images Images) (bool, error) {
	var list []*domain.RuntimeImage
	for runtime, variants := range images {
		for variant, image := range variants {
			list = append(list, &domain.RuntimeImage{Runtime: runtime, ToolSet: variant, Image: image, UpdatedBy: "--runtime-images"})
		}
	}
	defer c.Invalidate()
	return c.Store.ImportRuntimeImages(ctx, list)
}
