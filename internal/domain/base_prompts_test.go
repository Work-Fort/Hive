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

func TestComposeBasePrompts_TeamAfterSystem(t *testing.T) {
	all := []*domain.BasePrompt{
		{ID: "t-late", Name: "z", Priority: 5, Enabled: true, TeamID: "t1"},
		{ID: "t-neg", Name: "a", Priority: -50, Enabled: true, TeamID: "t2"},
		{ID: "t-tie", Name: "b", Priority: 5, Enabled: true, TeamID: "t1"},
		{ID: "t-other", Name: "c", Priority: 1, Enabled: true, TeamID: "t3"},
		{ID: "t-off", Name: "d", Priority: 1, TeamID: "t1"},
		{ID: "t-model", Name: "e", Priority: 1, Enabled: true, TeamID: "t1", ModelPattern: "gpt*"},
		{ID: "s-high", Name: "s2", Priority: 900, Enabled: true},
		{ID: "s-low", Name: "s1", Priority: -3, Enabled: true},
	}
	check := func(all []*domain.BasePrompt, want ...domain.ProvisioningBasePrompt) {
		t.Helper()
		got := domain.ComposeBasePrompts(all, "anthropic", "acp", "claude-opus-5-5", "t1", "t2")
		if len(got) != len(want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i].ID != want[i].ID || got[i].Priority != want[i].Priority {
				t.Errorf("prompt %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	}
	p := func(id string, priority int) domain.ProvisioningBasePrompt {
		return domain.ProvisioningBasePrompt{ID: id, Priority: priority}
	}
	check(all, p("s-low", -3), p("s-high", 900), p("t-neg", 901), p("t-tie", 902), p("t-late", 903))
	check(all[:3], p("t-neg", 1), p("t-tie", 2), p("t-late", 3))
}

func TestMatchAnyPromptPattern(t *testing.T) {
	cases := []struct {
		pattern string
		values  []string
		want    bool
	}{
		{"", nil, true},
		{"  ", []string{"", ""}, true},
		{"", []string{"acp"}, true},
		{"agy|antigravity*", []string{"agy", "adjutant-acp", "agy-acp", "acp"}, true},
		{"agy|antigravity*", []string{"", "adjutant-acp", "", "Antigravity-CLI"}, true},
		{"agy|antigravity*", []string{"claude-agent-acp", "adjutant-acp", "claude-acp", "acp"}, false},
		{"claude-*", []string{"claude-agent-acp", "adjutant-acp"}, true},
		{"acp", []string{"", "", "acp"}, true},
		{"x", nil, false},
		{"x", []string{"", " "}, false},
		{"*", nil, true}, // all empty: matched against "" like a single value
	}
	for _, c := range cases {
		if got := domain.MatchAnyPromptPattern(c.pattern, c.values...); got != c.want {
			t.Errorf("MatchAnyPromptPattern(%q, %q) = %v, want %v", c.pattern, c.values, got, c.want)
		}
	}
}

func TestProfileBasePromptTarget(t *testing.T) {
	legacy := domain.ProfileBasePromptTarget(nil, "agy", "gemini-3-pro")
	if legacy.Provider != "google" || legacy.Model != "gemini-3-pro" || len(legacy.Runtimes) != 1 || legacy.Runtimes[0] != "agy" {
		t.Fatalf("legacy target = %+v", legacy)
	}
	agy := domain.ProfileBasePromptTarget(&domain.ResolvedProfile{
		AccountKind: "agy-acp", Runtime: "adjutant-acp", Harness: "agy", Provider: "google", Model: "gemini-4-neon",
	}, "acp", "")
	neon := &domain.BasePrompt{Enabled: true, RuntimePattern: "agy|antigravity*", ProviderPattern: "google", ModelPattern: "*neon*"}
	if !neon.MatchesTarget(agy) {
		t.Fatalf("neon prompt should match %+v", agy)
	}
	// Empty profile fields fall back to the agent's model and an inferred provider.
	fb := domain.ProfileBasePromptTarget(&domain.ResolvedProfile{Harness: "custom"}, "acp", "claude-opus-5-5")
	if fb.Provider != "anthropic" || fb.Model != "claude-opus-5-5" {
		t.Fatalf("fallback target = %+v", fb)
	}
	if !(&domain.BasePrompt{Enabled: true, RuntimePattern: "acp"}).MatchesTarget(fb) {
		t.Fatal("agent runtime should stay a runtime candidate")
	}
	if (&domain.BasePrompt{RuntimePattern: ""}).MatchesTarget(fb) {
		t.Fatal("disabled prompt must not match")
	}
}

func TestBasePromptRuntimeAliases(t *testing.T) {
	cases := []struct {
		pattern, runtime string
		want             bool
	}{
		{"adjutant-openai", "adjutant-openai", true},
		{"adjutant-openai", "adjutant-native", true},
		{"adjutant-native", "adjutant-openai", true},
		{"adjutant-native", "Adjutant-Native", true},
		{"openai", "native", true},
		{"native", "openai", true},
		{"openai|acp", "NATIVE", true},
		// Pairs only: the short and the long names stay apart.
		{"openai", "adjutant-native", false},
		{"adjutant-openai", "native", false},
		// Unrelated runtimes are not affected.
		{"adjutant-acp", "adjutant-native", false},
		{"acp", "native", false},
		{"adjutant-native", "adjutant-acp", false},
		{"native", "acp", false},
		{"", "", true},
		{"native", "", false},
	}
	for _, c := range cases {
		b := &domain.BasePrompt{Enabled: true, RuntimePattern: c.pattern}
		if got := b.Matches("", c.runtime, ""); got != c.want {
			t.Errorf("Matches(runtime %q) with pattern %q = %v, want %v", c.runtime, c.pattern, got, c.want)
		}
		target := domain.BasePromptTarget{Runtimes: []string{"", c.runtime}}
		if got := b.MatchesTarget(target); got != c.want {
			t.Errorf("MatchesTarget(runtimes %q) with pattern %q = %v, want %v", target.Runtimes, c.pattern, got, c.want)
		}
	}

	// An adjutant-native profile matches prompts written for adjutant-openai.
	prof := &domain.ResolvedProfile{Harness: "adjutant", Runtime: "adjutant-native", AccountKind: "adjutant-native"}
	b := &domain.BasePrompt{Enabled: true, RuntimePattern: "adjutant-openai"}
	if !b.MatchesTarget(domain.ProfileBasePromptTarget(prof, "native", "")) {
		t.Error("adjutant-native profile does not match an adjutant-openai prompt")
	}
	prof.Runtime, prof.AccountKind = "adjutant-openai", "adjutant-openai"
	b.RuntimePattern = "native"
	if !b.MatchesTarget(domain.ProfileBasePromptTarget(prof, "openai", "")) {
		t.Error("an agent with runtime openai does not match a native prompt")
	}
}

func TestRuntimeAliases(t *testing.T) {
	for a, want := range map[string]string{"adjutant-openai": "adjutant-native", "Adjutant-Native": "adjutant-openai", "openai": "native", "NATIVE": "openai"} {
		if got, ok := domain.PairedRuntime(a); !ok || got != want {
			t.Errorf("PairedRuntime(%q) = %q, %v; want %q", a, got, ok, want)
		}
	}
	for _, a := range []string{"", "adjutant-acp", "acp", "claude"} {
		if got, ok := domain.PairedRuntime(a); ok {
			t.Errorf("PairedRuntime(%q) = %q", a, got)
		}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"adjutant-openai", "adjutant-native", true},
		{"openai", "adjutant-native", true},
		{"native", "adjutant-openai", true},
		{"ACP", "acp", true},
		{"adjutant-acp", "adjutant-native", false},
		{"acp", "openai", false},
	} {
		if got := domain.RuntimesEquivalent(c.a, c.b); got != c.want {
			t.Errorf("RuntimesEquivalent(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestBasePromptTarget_WithReportedModel(t *testing.T) {
	base := domain.BasePromptTarget{Provider: "anthropic", Runtimes: []string{"claude-agent-acp"}, Model: "claude-opus-5-5"}
	if got := base.WithReportedModel(" "); got.Model != base.Model || got.Provider != base.Provider {
		t.Fatalf("empty report changed target: %+v", got)
	}
	if got := base.WithReportedModel("claude-opus-5-6"); got.Model != "claude-opus-5-6" || got.Provider != "anthropic" {
		t.Fatalf("same family: %+v", got)
	}
	if got := base.WithReportedModel("gpt-6"); got.Model != "gpt-6" || got.Provider != "openai" {
		t.Fatalf("other family: %+v", got)
	}
	compat := domain.BasePromptTarget{Provider: "openai-compatible", Model: "gpt-6"}
	if got := compat.WithReportedModel("gpt-6-mini"); got.Provider != "openai-compatible" {
		t.Fatalf("same family must keep the profile provider: %+v", got)
	}
	if got := base.WithReportedModel("mystery-1"); got.Model != "mystery-1" || got.Provider != "anthropic" {
		t.Fatalf("unknown family: %+v", got)
	}
}
