// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestImagesTarget(t *testing.T) {
	t.Parallel()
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
		{"acp", "reg:5000/acp-scope:v1", "", "reg:5000/acp-scope:v1 is not listed in the runtime images"},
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
	t.Parallel()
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
	t.Parallel()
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
		if got := s.runtime(context.Background(), &domain.Agent{Runtime: tc.record}, prof); got != tc.want {
			t.Errorf("record %q, profile %q: %q, want %q", tc.record, tc.profile, got, tc.want)
		}
	}
}

func TestImagesTarget_NativeAlias(t *testing.T) {
	t.Parallel()
	const (
		openaiBase = "reg:5000/openai:v1"
		nativeBase = "reg:5000/native:v1"
		acpBase    = "reg:5000/acp:v1"
	)
	onlyOpenAI := Images{"adjutant-acp": {"base": acpBase}, "adjutant-openai": {"base": openaiBase}}
	onlyNative := Images{"adjutant-acp": {"base": acpBase}, "adjutant-native": {"base": nativeBase}}
	both := Images{"adjutant-acp": {"base": acpBase}, "adjutant-openai": {"base": openaiBase}, "adjutant-native": {"base": nativeBase}}
	short := Images{"adjutant-acp": {"base": acpBase}, "openai": {"base": openaiBase}}
	for _, tc := range []struct {
		name             string
		images           Images
		runtime, current string
		want             string
	}{
		// Only one of the pair is configured: the other one stands in for it.
		{"native on openai, only openai", onlyOpenAI, "adjutant-native", openaiBase, ""},
		{"native from acp, only openai", onlyOpenAI, "Adjutant-Native", acpBase, openaiBase},
		{"openai on native, only native", onlyNative, "adjutant-openai", nativeBase, ""},
		{"openai from acp, only native", onlyNative, "adjutant-openai", acpBase, nativeBase},
		{"native from acp, only short openai", short, "native", acpBase, openaiBase},
		// Both are configured: the exact match wins, so agents move between them.
		{"native from openai, both", both, "adjutant-native", openaiBase, nativeBase},
		{"openai from native, both", both, "adjutant-openai", nativeBase, openaiBase},
		{"native stays, both", both, "adjutant-native", nativeBase, ""},
		{"openai stays, both", both, "adjutant-openai", openaiBase, ""},
	} {
		got, err := tc.images.target(tc.runtime, tc.current)
		if err != nil || got != tc.want {
			t.Errorf("%s: target(%q, %s) = %q, %v; want %q", tc.name, tc.runtime, tc.current, got, err, tc.want)
		}
	}
}

func TestServiceRuntime_NativeAlias(t *testing.T) {
	t.Parallel()
	agent := func(rt string) *domain.Agent { return &domain.Agent{Runtime: rt} }
	prof := func(rt string) *domain.ResolvedProfile { return &domain.ResolvedProfile{Runtime: rt} }
	for _, tc := range []struct {
		name   string
		images Images
		env    map[string]map[string]string
		agent  *domain.Agent
		prof   *domain.ResolvedProfile
		want   string
	}{
		{"native profile, only openai images", Images{"adjutant-openai": {"b": "o:1"}}, nil, agent(""), prof("adjutant-native"), "adjutant-openai"},
		{"openai profile, only native env", nil, map[string]map[string]string{"Adjutant-Native": {"K": "v"}}, agent(""), prof("adjutant-openai"), "adjutant-native"},
		{"native profile, both", Images{"adjutant-openai": {"b": "o:1"}, "adjutant-native": {"b": "n:1"}}, nil, agent(""), prof("adjutant-native"), "adjutant-native"},
		{"openai profile, both", Images{"adjutant-openai": {"b": "o:1"}, "adjutant-native": {"b": "n:1"}}, nil, agent(""), prof("adjutant-openai"), "adjutant-openai"},
		{"native record, only openai", Images{"adjutant-openai": {"b": "o:1"}}, nil, agent("native"), nil, "adjutant-openai"},
		{"native record, native configured", Images{"adjutant-native": {"b": "n:1"}}, nil, agent("Native"), nil, "adjutant-native"},
		{"openai record, only native", Images{"adjutant-native": {"b": "n:1"}}, nil, agent("openai"), nil, "adjutant-native"},
		{"openai record, short native", Images{"native": {"b": "n:1"}}, nil, agent("openai"), nil, "adjutant-openai"},
		{"adjutant-native record, only openai", Images{"adjutant-openai": {"b": "o:1"}}, nil, agent("adjutant-native"), nil, "adjutant-openai"},
		{"neither configured", Images{"adjutant-acp": {"b": "a:1"}}, nil, agent(""), prof("adjutant-native"), "adjutant-native"},
		{"acp unaffected", Images{"adjutant-openai": {"b": "o:1"}}, nil, agent(""), prof("adjutant-acp"), "adjutant-acp"},
	} {
		s := New(Config{Images: tc.images, Env: tc.env})
		if got := s.runtime(context.Background(), tc.agent, tc.prof); got != tc.want {
			t.Errorf("%s: runtime = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestEnvFor_NativeAlias(t *testing.T) {
	t.Parallel()
	openai := map[string]string{"K": "openai"}
	native := map[string]string{"K": "native"}
	for _, tc := range []struct {
		name    string
		env     map[string]map[string]string
		runtime string
		want    map[string]string
	}{
		{"exact", map[string]map[string]string{"adjutant-openai": openai}, "adjutant-openai", openai},
		{"case-insensitive", map[string]map[string]string{"Adjutant-OpenAI": openai}, "adjutant-openai", openai},
		{"native falls back to openai", map[string]map[string]string{"adjutant-openai": openai}, "adjutant-native", openai},
		{"openai falls back to native", map[string]map[string]string{"adjutant-native": native}, "Adjutant-OpenAI", native},
		{"short pair", map[string]map[string]string{"openai": openai}, "native", openai},
		{"exact wins: native", map[string]map[string]string{"adjutant-openai": openai, "adjutant-native": native}, "adjutant-native", native},
		{"exact wins: openai", map[string]map[string]string{"adjutant-openai": openai, "adjutant-native": native}, "adjutant-openai", openai},
		{"no alias for acp", map[string]map[string]string{"adjutant-openai": openai}, "adjutant-acp", nil},
	} {
		s := New(Config{Env: tc.env})
		if got := s.envFor(context.Background(), tc.runtime); got["K"] != tc.want["K"] || len(got) != len(tc.want) {
			t.Errorf("%s: envFor(%q) = %v, want %v", tc.name, tc.runtime, got, tc.want)
		}
	}
}
