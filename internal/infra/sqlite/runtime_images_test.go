// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/runtime_images_test.go.

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestRuntimeImageStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	list, err := s.ListRuntimeImages(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("empty list = %v, %v", list, err)
	}
	dev := &domain.RuntimeImage{Runtime: " Adjutant-ACP ", ToolSet: "Dev", Image: "reg/acp-dev:v1", UpdatedBy: "kaz"}
	if err := s.PutRuntimeImage(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if dev.Runtime != "adjutant-acp" || dev.ToolSet != "dev" || dev.CreatedAt.IsZero() || dev.UpdatedBy != "kaz" {
		t.Errorf("put = %+v", dev)
	}
	created := dev.CreatedAt
	// Replacing keeps the entry, with a new image.
	again := &domain.RuntimeImage{Runtime: "adjutant-acp", ToolSet: "DEV", Image: "reg/acp-dev:v2"}
	if err := s.PutRuntimeImage(ctx, again); err != nil {
		t.Fatal(err)
	}
	if again.Image != "reg/acp-dev:v2" || !again.CreatedAt.Equal(created) {
		t.Errorf("replace = %+v, created %v", again, created)
	}
	// Setting the same image again is fine; another entry with it is not.
	if err := s.PutRuntimeImage(ctx, &domain.RuntimeImage{Runtime: "adjutant-acp", ToolSet: "dev", Image: "reg/acp-dev:v2"}); err != nil {
		t.Errorf("same image again: %v", err)
	}
	if err := s.PutRuntimeImage(ctx, &domain.RuntimeImage{Runtime: "adjutant-openai", ToolSet: "dev", Image: "reg/acp-dev:v2"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate image err = %v", err)
	}
	for _, bad := range []domain.RuntimeImage{
		{Runtime: " ", ToolSet: "dev", Image: "reg/x:v1"},
		{Runtime: "adjutant-acp", ToolSet: "", Image: "reg/x:v1"},
		{Runtime: "adjutant-acp", ToolSet: "base", Image: ""},
		{Runtime: "adjutant-acp", ToolSet: "base", Image: "reg/x v1"},
		{Runtime: "a/b", ToolSet: "base", Image: "reg/x:v1"},
	} {
		if err := s.PutRuntimeImage(ctx, &bad); !errors.Is(err, domain.ErrInvalidRuntimeImage) {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}

	// The import stores nothing once there are entries.
	ok, err := s.ImportRuntimeImages(ctx, []*domain.RuntimeImage{{Runtime: "adjutant-acp", ToolSet: "base", Image: "reg/acp-base:v1"}})
	if err != nil || ok {
		t.Errorf("import into a filled table = %v, %v", ok, err)
	}
	if err := s.DeleteRuntimeImage(ctx, "ADJUTANT-ACP", "Dev"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRuntimeImage(ctx, "adjutant-acp", "dev"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second delete err = %v", err)
	}

	// An import with a duplicate image stores nothing.
	ok, err = s.ImportRuntimeImages(ctx, []*domain.RuntimeImage{
		{Runtime: "adjutant-acp", ToolSet: "base", Image: "reg/same:v1"},
		{Runtime: "adjutant-openai", ToolSet: "base", Image: "reg/same:v1"},
	})
	if !errors.Is(err, domain.ErrAlreadyExists) || ok {
		t.Errorf("import with a duplicate = %v, %v", ok, err)
	}
	if list, _ := s.ListRuntimeImages(ctx); len(list) != 0 {
		t.Errorf("failed import left %v", list)
	}

	ok, err = s.ImportRuntimeImages(ctx, []*domain.RuntimeImage{
		{Runtime: "Adjutant-OpenAI", ToolSet: "dev", Image: "reg/openai-dev:v1"},
		{Runtime: "adjutant-acp", ToolSet: "base", Image: "reg/acp-base:v1"},
		{Runtime: "adjutant-acp", ToolSet: "dev", Image: "reg/acp-dev:v1"},
	})
	if err != nil || !ok {
		t.Fatalf("import = %v, %v", ok, err)
	}
	list, err = s.ListRuntimeImages(ctx)
	if err != nil || len(list) != 3 || list[0].ToolSet != "base" || list[1].ToolSet != "dev" || list[2].Runtime != "adjutant-openai" {
		t.Errorf("list after import = %v, %v", list, err)
	}
}
