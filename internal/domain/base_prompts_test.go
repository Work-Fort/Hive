// SPDX-License-Identifier: Apache-2.0
package domain_test

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestMatchPromptPattern(t *testing.T) {
	cases := []struct {
		pattern, value string
		want           bool
	}{
		{"", "", true},
		{"", "anything", true},
		{"*", "", true},
		{"agy", "agy", true},
		{"agy", "AGY", true},
		{"AGY", "agy", true},
		{"agy", "agy-2", false},
		{"agy|antigravity*", "antigravity-cli", true},
		{"agy|antigravity*", "claude-cli", false},
		{" agy | claude-* ", "claude-code", true},
		{"claude-opus-*", "claude-opus-5-5", true},
		{"claude-opus-*", "claude-sonnet-5-5", false},
		{"[", "x", false}, // malformed never matches
		{"|", "x", false}, // only empty alternatives: nothing to match
	}
	for _, c := range cases {
		if got := domain.MatchPromptPattern(c.pattern, c.value); got != c.want {
			t.Errorf("MatchPromptPattern(%q, %q) = %v, want %v", c.pattern, c.value, got, c.want)
		}
	}
}

func TestValidatePromptPattern(t *testing.T) {
	for _, ok := range []string{"", "*", "agy|antigravity*", "claude-[a-z]*"} {
		if err := domain.ValidatePromptPattern(ok); err != nil {
			t.Errorf("ValidatePromptPattern(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"[", "agy|[abc"} {
		if err := domain.ValidatePromptPattern(bad); err == nil {
			t.Errorf("ValidatePromptPattern(%q) = nil, want error", bad)
		}
	}
}

func TestInferProvider(t *testing.T) {
	cases := map[string]string{
		"":                             "",
		"claude-opus-5-5":              "anthropic",
		"us.anthropic.claude-sonnet-4": "anthropic",
		"anthropic/claude-haiku-5-5":   "anthropic",
		"gemini-3-pro":                 "google",
		"google/whatever":              "google",
		"gpt-5":                        "openai",
		"o3-mini":                      "openai",
		"llama-4":                      "",
	}
	for model, want := range cases {
		if got := domain.InferProvider(model); got != want {
			t.Errorf("InferProvider(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestSelectBasePrompts_FiltersAndOrders(t *testing.T) {
	all := []*domain.BasePrompt{
		{ID: "c", Name: "zeta", Priority: 10, Enabled: true},
		{ID: "b", Name: "alpha", Priority: 10, Enabled: true},
		{ID: "a", Name: "global", Priority: 0, Enabled: true},
		{ID: "d", Name: "disabled", Priority: 0, Enabled: false},
		{ID: "e", Name: "agy-only", Priority: 5, Enabled: true, RuntimePattern: "agy"},
		{ID: "f", Name: "openai-only", Priority: 1, Enabled: true, ProviderPattern: "openai"},
		{ID: "g", Name: "opus-only", Priority: 2, Enabled: true, ModelPattern: "claude-opus-*"},
	}
	got := domain.SelectBasePrompts(all, "anthropic", "agy", "claude-opus-5-5")
	var names []string
	for _, b := range got {
		names = append(names, b.Name)
	}
	want := []string{"global", "opus-only", "agy-only", "alpha", "zeta"}
	if len(names) != len(want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("got %v, want %v", names, want)
		}
	}
}

func TestSelectBasePrompts_ExcludesShutdownHandoff(t *testing.T) {
	all := []*domain.BasePrompt{
		{ID: domain.ShutdownHandoffPromptID, Name: "renamed", Enabled: true},
		{ID: "bp_x", Name: "x", Enabled: true},
	}
	got := domain.SelectBasePrompts(all, "anthropic", "claude-cli", "claude-opus-5-5")
	if len(got) != 1 || got[0].ID != "bp_x" {
		t.Fatalf("selected = %+v", got)
	}
}
