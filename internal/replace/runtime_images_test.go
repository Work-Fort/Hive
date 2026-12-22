// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func runtimeImagesService(t *testing.T) *Service {
	t.Helper()
	images, err := NewImages(map[string]map[string]string{
		"adjutant-acp":    {"dev": "reg/acp-dev:v1", "base": "reg/acp-base:v1"},
		"adjutant-openai": {"dev": "reg/openai-dev:v1"},
		"codex":           {"dev": "reg/agent:codex-dev", "base": "reg/agent:codex-base"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return New(Config{Images: images})
}

func TestListRuntimeImages(t *testing.T) {
	t.Parallel()
	got, err := runtimeImagesService(t).ListRuntimeImages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []RuntimeImage{
		{"adjutant-acp", "base", "reg/acp-base:v1"},
		{"adjutant-acp", "dev", "reg/acp-dev:v1"},
		{"adjutant-openai", "dev", "reg/openai-dev:v1"},
		{"codex", "base", "reg/agent:codex-base"},
		{"codex", "dev", "reg/agent:codex-dev"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	var none *Service
	if got, err := none.ListRuntimeImages(context.Background()); err != nil || len(got) != 0 || got == nil {
		t.Errorf("without Nexus: %#v, %v", got, err)
	}
}

func TestResolveRuntimeImage(t *testing.T) {
	t.Parallel()
	s := runtimeImagesService(t)
	for _, tc := range []struct {
		name, runtime, toolSet, current string
		want                            RuntimeImage
	}{
		{"exact runtime", "adjutant-acp", "dev", "", RuntimeImage{"adjutant-acp", "dev", "reg/acp-dev:v1"}},
		{"case", "Adjutant-ACP", "Base", "", RuntimeImage{"adjutant-acp", "base", "reg/acp-base:v1"}},
		{"acp alias", "acp", "dev", "", RuntimeImage{"adjutant-acp", "dev", "reg/acp-dev:v1"}},
		{"claude alias", "claude", "base", "", RuntimeImage{"adjutant-acp", "base", "reg/acp-base:v1"}},
		{"native pairs with openai", "adjutant-native", "dev", "", RuntimeImage{"adjutant-openai", "dev", "reg/openai-dev:v1"}},
		{"short native", "native", "dev", "", RuntimeImage{"adjutant-openai", "dev", "reg/openai-dev:v1"}},
		{"openai alias", "openai", "dev", "", RuntimeImage{"adjutant-openai", "dev", "reg/openai-dev:v1"}},
		// The variant of the current image, under the wanted runtime.
		{"variant from current", "adjutant-openai", "", "reg/acp-dev:v1", RuntimeImage{"adjutant-openai", "dev", "reg/openai-dev:v1"}},
		{"current, tag ignored", "acp", "", "reg/openai-dev:v7", RuntimeImage{"adjutant-acp", "dev", "reg/acp-dev:v1"}},
		{"current, digest ignored", "acp", "", "reg/openai-dev@sha256:00", RuntimeImage{"adjutant-acp", "dev", "reg/acp-dev:v1"}},
		{"current of the same runtime", "acp", "", "reg/acp-base:v1", RuntimeImage{"adjutant-acp", "base", "reg/acp-base:v1"}},
		{"current, exact tag decides", "acp", "", "reg/agent:codex-base", RuntimeImage{"adjutant-acp", "base", "reg/acp-base:v1"}},
	} {
		got, err := s.ResolveRuntimeImage(context.Background(), tc.runtime, tc.toolSet, tc.current)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
}

func TestResolveRuntimeImage_NotFound(t *testing.T) {
	t.Parallel()
	s := runtimeImagesService(t)
	for _, tc := range []struct {
		name, runtime, toolSet, current string
		want                            NoRuntimeImageError
	}{
		{"missing variant", "adjutant-openai", "base", "", NoRuntimeImageError{"adjutant-openai", "base", `no image for runtime "adjutant-openai" and tool set "base"`}},
		{"unknown runtime", "other", "dev", "", NoRuntimeImageError{"other", "dev", `no image for runtime "other" and tool set "dev"`}},
		{"variant of current missing", "openai", "", "reg/acp-base:v1", NoRuntimeImageError{"adjutant-openai", "base", `no image for runtime "adjutant-openai" and tool set "base"`}},
		{"current not listed", "acp", "", "elsewhere/acp-dev:v1", NoRuntimeImageError{"adjutant-acp", "", "image elsewhere/acp-dev:v1 is not listed, so its tool set is unknown"}},
		{"current ambiguous", "acp", "", "reg/agent:new", NoRuntimeImageError{"adjutant-acp", "", "image reg/agent:new could be any of base, dev; list its exact tag"}},
	} {
		_, err := s.ResolveRuntimeImage(context.Background(), tc.runtime, tc.toolSet, tc.current)
		var nf *NoRuntimeImageError
		if !errors.As(err, &nf) || *nf != tc.want {
			t.Errorf("%s: got %v, want %+v", tc.name, err, tc.want)
		}
	}

	var none *Service
	_, err := none.ResolveRuntimeImage(context.Background(), "ACP", "dev", "")
	var nf *NoRuntimeImageError
	if !errors.As(err, &nf) || nf.Runtime != "acp" {
		t.Errorf("without Nexus: %v", err)
	}
}

func TestResolveRuntimeImage_BadRequest(t *testing.T) {
	t.Parallel()
	s := runtimeImagesService(t)
	for _, tc := range []struct{ runtime, toolSet, current, want string }{
		{"", "dev", "", "runtime is required"},
		{" ", "", "reg/acp-dev:v1", "runtime is required"},
		{"acp", "", "", "exactly one"},
		{"acp", "dev", "reg/acp-dev:v1", "exactly one"},
	} {
		_, err := s.ResolveRuntimeImage(context.Background(), tc.runtime, tc.toolSet, tc.current)
		if !errors.Is(err, ErrRuntimeImageRequest) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("(%q, %q, %q): %v", tc.runtime, tc.toolSet, tc.current, err)
		}
	}
}
