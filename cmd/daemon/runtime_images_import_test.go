// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"testing"

	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/replace"
)

func TestImportRuntimeImages(t *testing.T) {
	t.Cleanup(viper.Reset)
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	catalog := replace.NewRuntimeImageCatalog(store)
	list := func() []*domain.RuntimeImage {
		t.Helper()
		l, err := store.ListRuntimeImages(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}

	// Without the flag nothing is imported.
	viper.Reset()
	if err := importRuntimeImages(ctx, catalog); err != nil || len(list()) != 0 {
		t.Fatalf("no flag: %v, %v", err, list())
	}
	// An invalid flag still stops the start.
	viper.Set("runtime-images", `{"a":{"b":"c","d":"c"}}`)
	if err := importRuntimeImages(ctx, catalog); err == nil {
		t.Error("accepted a duplicate image")
	}
	// The first start with the flag imports it.
	viper.Set("runtime-images", `{"Adjutant-ACP":{"Dev":"reg/acp-dev:v1","base":"reg/acp-base:v1"}}`)
	if err := importRuntimeImages(ctx, catalog); err != nil {
		t.Fatal(err)
	}
	if l := list(); len(l) != 2 || l[0].Runtime != "adjutant-acp" || l[1].ToolSet != "dev" || l[1].Image != "reg/acp-dev:v1" {
		t.Errorf("imported %v", l)
	}
	// Afterwards the flag is ignored, also when it changes.
	viper.Set("runtime-images", `{"adjutant-acp":{"dev":"reg/acp-dev:v9"}}`)
	if err := importRuntimeImages(ctx, catalog); err != nil {
		t.Fatal(err)
	}
	if l := list(); len(l) != 2 || l[1].Image != "reg/acp-dev:v1" {
		t.Errorf("flag was not ignored: %v", l)
	}
}
