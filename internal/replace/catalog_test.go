// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

// failingImages fails every read while fail is set.
type failingImages struct {
	domain.RuntimeImageStore
	fail bool
}

func (f *failingImages) ListRuntimeImages(ctx context.Context) ([]*domain.RuntimeImage, error) {
	if f.fail {
		return nil, errors.New("database is down")
	}
	return f.RuntimeImageStore.ListRuntimeImages(ctx)
}

func TestRuntimeImageCatalog(t *testing.T) {
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	now := time.Unix(1000, 0)
	src := &failingImages{RuntimeImageStore: store}
	c := &RuntimeImageCatalog{Store: src, TTL: time.Minute, Now: func() time.Time { return now }}
	svc := New(Config{Catalog: c})

	if _, err := svc.ResolveRuntimeImage(ctx, "acp", "dev", ""); err == nil {
		t.Fatal("resolved an image before any was set")
	}
	// Writes through the catalog take effect at once.
	if err := c.Put(ctx, &domain.RuntimeImage{Runtime: "adjutant-acp", ToolSet: "dev", Image: "reg/acp-dev:v1"}); err != nil {
		t.Fatal(err)
	}
	if img, err := svc.ResolveRuntimeImage(ctx, "acp", "dev", ""); err != nil || img.Image != "reg/acp-dev:v1" {
		t.Errorf("after put = %v, %v", img, err)
	}
	// Writes by another Hive show after the TTL.
	if err := store.PutRuntimeImage(ctx, &domain.RuntimeImage{Runtime: "adjutant-acp", ToolSet: "dev", Image: "reg/acp-dev:v2"}); err != nil {
		t.Fatal(err)
	}
	if img, _ := svc.ResolveRuntimeImage(ctx, "acp", "dev", ""); img.Image != "reg/acp-dev:v1" {
		t.Errorf("within the TTL = %v", img)
	}
	now = now.Add(time.Minute)
	if img, _ := svc.ResolveRuntimeImage(ctx, "acp", "dev", ""); img.Image != "reg/acp-dev:v2" {
		t.Errorf("after the TTL = %v", img)
	}
	// The agent's runtime aliases follow the database too.
	if got := svc.runtime(ctx, &domain.Agent{Runtime: "acp"}, nil); got != "adjutant-acp" {
		t.Errorf("runtime = %q", got)
	}
	// When the database cannot be read, the last map read is used.
	src.fail = true
	now = now.Add(time.Hour)
	if img, err := svc.ResolveRuntimeImage(ctx, "acp", "dev", ""); err != nil || img.Image != "reg/acp-dev:v2" {
		t.Errorf("database down = %v, %v", img, err)
	}
	src.fail = false
	if err := c.Delete(ctx, "adjutant-acp", "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResolveRuntimeImage(ctx, "acp", "dev", ""); err == nil {
		t.Error("resolved a deleted image")
	}

	// The import only fills an empty table.
	images, err := NewImages(map[string]map[string]string{"adjutant-acp": {"base": "reg/acp-base:v1"}})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := c.Import(ctx, images); err != nil || !ok {
		t.Fatalf("import = %v, %v", ok, err)
	}
	if img, _ := svc.ResolveRuntimeImage(ctx, "acp", "base", ""); img.Image != "reg/acp-base:v1" {
		t.Errorf("after import = %v", img)
	}
	if ok, err := c.Import(ctx, images); err != nil || ok {
		t.Errorf("second import = %v, %v", ok, err)
	}
}
