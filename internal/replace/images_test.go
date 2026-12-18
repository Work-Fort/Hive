// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestImagesTarget(t *testing.T) {
	images, err := NewImages(map[string]map[string]string{
		"ACP":    {"Sharkfin": "reg:5000/acp-sharkfin:v1", "allot": "reg:5000/acp-allot:v1", "media": "reg:5000/acp-media:v1"},
		"openai": {"sharkfin": "reg:5000/openai-sharkfin:v1", "allot": "reg:5000/openai-allot:v1"},
		// Told apart by tag only.
		"one": {"sharkfin": "reg:5000/agent:one", "allot": "reg:5000/agent:one-allot"},
		"two": {"sharkfin": "reg:5000/agent:two", "allot": "reg:5000/agent:two-allot"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ runtime, current, want, wantErr string }{
		// A variant of the wanted runtime stays, whatever its tag.
		{"acp", "reg:5000/acp-sharkfin:v1", "", ""},
		{"acp", "reg:5000/acp-allot:v1", "", ""},
		{"acp", "reg:5000/acp-allot:v9", "", ""},
		{"acp", "reg:5000/acp-allot@sha256:00", "", ""},
		{"Acp", "reg:5000/acp-media:v1", "", ""},
		// A variant of another runtime changes to the same variant.
		{"openai", "reg:5000/acp-sharkfin:v1", "reg:5000/openai-sharkfin:v1", ""},
		{"openai", "reg:5000/acp-allot:v9", "reg:5000/openai-allot:v1", ""},
		{"acp", "reg:5000/openai-allot:v1", "reg:5000/acp-allot:v1", ""},
		{"openai", "reg:5000/acp-media:v1", "", `variant "media" of runtime "openai"`},
		{"other", "reg:5000/acp-allot:v1", "", `variant "allot" of runtime "other"`},
		// An unlisted image never changes.
		{"acp", "reg:5000/acp-scope:v1", "", "reg:5000/acp-scope:v1 is not listed in --runtime-images"},
		{"acp", "elsewhere/acp-allot:v1", "", "is not listed"},
		{"other", "elsewhere/other:v1", "", "is not listed"},
		// Told apart by tag only: the exact tag decides.
		{"one", "reg:5000/agent:one-allot", "", ""},
		{"one", "reg:5000/agent:two-allot", "reg:5000/agent:one-allot", ""},
		{"one", "reg:5000/agent:new", "", ""},
		{"acp", "reg:5000/agent:new", "", "any of the variants allot, sharkfin"},
		// No runtime is wanted.
		{"", "elsewhere/acp:v1", "", ""},
	} {
		got, err := images.target(tc.runtime, tc.current)
		if got != tc.want || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("target(%q, %s) = %q, %v; want %q, %q", tc.runtime, tc.current, got, err, tc.want, tc.wantErr)
		}
	}
	for _, none := range []Images{nil, {}} {
		if got, err := none.target("acp", "elsewhere/acp:v1"); got != "" || err != nil {
			t.Errorf("without images: %q, %v", got, err)
		}
	}
}

func TestNewImages_Rejects(t *testing.T) {
	for name, m := range map[string]map[string]map[string]string{
		"same image in two runtimes": {"a": {"x": "img:v1"}, "b": {"x": "img:v1"}},
		"same image in one runtime":  {"a": {"x": "img:v1", "y": "img:v1"}},
		"runtimes differ in case":    {"a": {"x": "img:v1"}, "A": {"x": "img:v2"}},
		"variants differ in case":    {"a": {"x": "img:v1", "X": "img:v2"}},
		"no runtime":                 {"": {"x": "img:v1"}},
		"no variant":                 {"a": {"": "img:v1"}},
		"no image":                   {"a": {"x": ""}},
		"space in image":             {"a": {"x": "img v1"}},
		"no variants":                {"a": {}},
	} {
		if _, err := NewImages(m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestServiceRuntime(t *testing.T) {
	images := Images{"adjutant-acp": {"base": "acp:v1"}, "agy": {"base": "agy:v1"}}
	env := map[string]map[string]string{"openai": {"K": "v"}, "Claude": {"K": "v"}}
	for _, tc := range []struct{ record, profile, want string }{
		{"acp", "", "adjutant-acp"},
		{"Claude-Agent-ACP", "", "adjutant-acp"},
		{"antigravity", "", "adjutant-acp"},
		{"claude", "", "adjutant-acp"},
		{"copilot", "", "adjutant-acp"},
		{"Copilot", "", "adjutant-acp"},
		{"Claude", "", "Claude"}, // its own name is configured
		{"AGY", "", "agy"},
		{"OpenAI", "", "openai"},
		{"adjutant-acp", "", "adjutant-acp"},
		{"Custom", "", "Custom"},
		{"", "", ""},
		{"openai", "acp", "acp"}, // never mapped
	} {
		var prof *domain.ResolvedProfile
		if tc.profile != "" {
			prof = &domain.ResolvedProfile{Runtime: tc.profile}
		}
		s := New(Config{Images: images, Env: env})
		if got := s.runtime(&domain.Agent{Runtime: tc.record}, prof); got != tc.want {
			t.Errorf("record %q, profile %q: %q, want %q", tc.record, tc.profile, got, tc.want)
		}
	}
}
