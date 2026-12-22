// SPDX-License-Identifier: Apache-2.0
package daemon_test

import (
	"context"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
)

func basePromptNames(resp *domain.ProvisioningResponse) []string {
	out := make([]string, len(resp.BasePrompts))
	for i, b := range resp.BasePrompts {
		out[i] = b.Name
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestResolve_BasePrompts_GlobalOnlyForNonAntigravity(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	team := seedTeam(t, ctx, store, "t")
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: team, Model: "claude-opus-5-5", Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
	resp, err := ps.Resolve(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if got := basePromptNames(resp); !equalStrings(got, []string{"global-bounded-execution"}) {
		t.Fatalf("base prompts = %v", got)
	}
	if resp.Agent.Provider != "anthropic" {
		t.Fatalf("provider = %q", resp.Agent.Provider)
	}
}

func TestResolve_BasePrompts_NeonGuardrailForFreeAndClaimedAntigravity(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	team := seedTeam(t, ctx, store, "t")
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "neon", Name: "neon", TeamID: team, Model: "gemini-3-pro", Runtime: "agy"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"global-bounded-execution", "team-lead-neon"}

	free, err := ps.Resolve(ctx, "neon")
	if err != nil {
		t.Fatal(err)
	}
	if got := basePromptNames(free); !equalStrings(got, want) {
		t.Fatalf("free agent base prompts = %v, want %v", got, want)
	}

	seedRole(t, ctx, store, "team-lead", "")
	if _, err := store.ClaimAgent(ctx, "team-lead", "workfort", "wf-1", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("claim: %v", err)
	}
	claimed, err := ps.Resolve(ctx, "neon")
	if err != nil {
		t.Fatal(err)
	}
	if claimed.CurrentAssignment == nil {
		t.Fatal("expected current assignment")
	}
	if got := basePromptNames(claimed); !equalStrings(got, want) {
		t.Fatalf("claimed agent base prompts = %v, want %v", got, want)
	}
}

func TestResolve_BasePrompts_DisabledAndCustomProfiles(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	team := seedTeam(t, ctx, store, "t")
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: team, Model: "claude-opus-5-5", Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
	g, err := store.GetBasePrompt(ctx, "bp_global_bounded")
	if err != nil {
		t.Fatal(err)
	}
	g.Enabled = false
	if err := store.UpdateBasePrompt(ctx, g); err != nil {
		t.Fatal(err)
	}
	for _, b := range []*domain.BasePrompt{
		{ID: "bp_opus", Name: "opus", ProviderPattern: "anthropic", ModelPattern: "claude-opus-*", Priority: 20, Enabled: true, Content: "opus"},
		{ID: "bp_openai", Name: "openai", ProviderPattern: "openai", Priority: 1, Enabled: true, Content: "openai"},
		{ID: "bp_cli", Name: "cli", RuntimePattern: "claude-*", Priority: 5, Enabled: true, Content: "cli"},
	} {
		if err := store.CreateBasePrompt(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := ps.Resolve(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if got := basePromptNames(resp); !equalStrings(got, []string{"cli", "opus"}) {
		t.Fatalf("base prompts = %v", got)
	}
	if resp.BasePrompts[1].Content != "opus" || resp.BasePrompts[1].Priority != 20 {
		t.Fatalf("base prompt payload = %+v", resp.BasePrompts[1])
	}
}

// seedProfileAgent creates a profile-managed ACP agent (runtime "acp", no
// model) whose effective attributes come from a provider account profile.
func seedProfileAgent(t *testing.T, ctx context.Context, store domain.Store, id, kind, model string) {
	t.Helper()
	team := seedTeam(t, ctx, store, id)
	if err := store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: team, Runtime: "acp"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: id + "-acct", Kind: kind, CredentialRef: "ref"}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutAgentProfile(ctx, &domain.AgentProfile{AgentID: id, ProfileSpec: domain.ProfileSpec{Account: id + "-acct", Model: model}}); err != nil {
		t.Fatal(err)
	}
}

func seedMatchPrompts(t *testing.T, ctx context.Context, store domain.Store) {
	t.Helper()
	for _, b := range []*domain.BasePrompt{
		{ID: "bp_google", Name: "p-google", ProviderPattern: "google", Priority: 40, Enabled: true, Content: "g"},
		{ID: "bp_neonmodel", Name: "p-neon-model", ModelPattern: "*neon*", Priority: 41, Enabled: true, Content: "n"},
		{ID: "bp_claude_rt", Name: "p-claude-runtime", RuntimePattern: "claude-*", Priority: 42, Enabled: true, Content: "c"},
		{ID: "bp_anthropic", Name: "p-anthropic", ProviderPattern: "anthropic", Priority: 43, Enabled: true, Content: "a"},
		{ID: "bp_opus", Name: "p-opus", ModelPattern: "*opus*", Priority: 44, Enabled: true, Content: "o"},
	} {
		if err := store.CreateBasePrompt(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolve_BasePrompts_AgyACPProfile(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	seedProfileAgent(t, ctx, store, "agy-lead", domain.AccountKindAgyACP, "gemini-4-neon")
	seedMatchPrompts(t, ctx, store)
	resp, err := ps.Resolve(ctx, "agy-lead")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Profile == nil || resp.Profile.Harness != "agy" || resp.Profile.Provider != "google" {
		t.Fatalf("profile = %+v", resp.Profile)
	}
	want := []string{"global-bounded-execution", "team-lead-neon", "p-google", "p-neon-model"}
	if got := basePromptNames(resp); !equalStrings(got, want) {
		t.Fatalf("base prompts = %v, want %v", got, want)
	}
	if resp.Agent.Runtime != "acp" || resp.Agent.Model != "" || resp.Agent.Provider != "google" {
		t.Fatalf("agent identity = %+v", resp.Agent)
	}
}

func TestResolve_BasePrompts_ClaudeACPProfile(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	seedProfileAgent(t, ctx, store, "claude-lead", domain.AccountKindClaudeACP, "claude-opus-4-6")
	seedMatchPrompts(t, ctx, store)
	resp, err := ps.Resolve(ctx, "claude-lead")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Profile == nil || resp.Profile.Harness != "claude-agent-acp" {
		t.Fatalf("profile = %+v", resp.Profile)
	}
	want := []string{"global-bounded-execution", "p-claude-runtime", "p-anthropic", "p-opus"}
	if got := basePromptNames(resp); !equalStrings(got, want) {
		t.Fatalf("base prompts = %v, want %v", got, want)
	}
	if resp.Agent.Runtime != "acp" || resp.Agent.Model != "" || resp.Agent.Provider != "anthropic" {
		t.Fatalf("agent identity = %+v", resp.Agent)
	}
}

func TestResolve_BasePrompts_LegacyAgentWithoutProfile(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	team := seedTeam(t, ctx, store, "t")
	// Legacy ACP agent without a profile: runtime "acp" and no model match
	// neither the neon guardrail nor provider/model patterns.
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: team, Runtime: "acp"}); err != nil {
		t.Fatal(err)
	}
	seedMatchPrompts(t, ctx, store)
	resp, err := ps.Resolve(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Profile != nil {
		t.Fatalf("profile = %+v", resp.Profile)
	}
	if got := basePromptNames(resp); !equalStrings(got, []string{"global-bounded-execution"}) {
		t.Fatalf("base prompts = %v", got)
	}
	if resp.Agent.Provider != "" {
		t.Fatalf("provider = %q", resp.Agent.Provider)
	}
}

// seedTimeBoxPrompt adds a model-matched prompt for 5.6 models and an
// OpenAI-only one, like the 5.6 time box.
func seedTimeBoxPrompt(t *testing.T, ctx context.Context, store domain.Store) {
	t.Helper()
	for _, b := range []*domain.BasePrompt{
		{ID: "bp_56", Name: "time-box-5-6", ModelPattern: "claude-*-5-6*", Priority: 50, Enabled: true, Content: "t"},
		{ID: "bp_oai", Name: "p-openai", ProviderPattern: "openai", Priority: 51, Enabled: true, Content: "x"},
	} {
		if err := store.CreateBasePrompt(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolve_BasePrompts_ReportedModel(t *testing.T) {
	tests := []struct {
		name, profileModel, reported string
		want                         []string
	}{
		{"5.5 profile runs 5.6", "claude-opus-5-5", "claude-opus-5-6",
			[]string{"global-bounded-execution", "p-claude-runtime", "p-anthropic", "p-opus", "time-box-5-6"}},
		{"5.6 profile runs 5.5", "claude-opus-5-6", "claude-opus-5-5",
			[]string{"global-bounded-execution", "p-claude-runtime", "p-anthropic", "p-opus"}},
		{"no report keeps 5.6 profile", "claude-opus-5-6", "",
			[]string{"global-bounded-execution", "p-claude-runtime", "p-anthropic", "p-opus", "time-box-5-6"}},
		{"no report keeps 5.5 profile", "claude-opus-5-5", "",
			[]string{"global-bounded-execution", "p-claude-runtime", "p-anthropic", "p-opus"}},
		{"other family infers provider", "claude-opus-5-5", "gpt-6",
			[]string{"global-bounded-execution", "p-claude-runtime", "p-openai"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, ps := testSetup(t, 10)
			ctx := context.Background()
			seedProfileAgent(t, ctx, store, "w", domain.AccountKindClaudeACP, tc.profileModel)
			seedMatchPrompts(t, ctx, store)
			seedTimeBoxPrompt(t, ctx, store)
			resp, err := ps.Resolve(ctx, "w", daemon.ProvisioningOptions{Model: tc.reported})
			if err != nil {
				t.Fatal(err)
			}
			if got := basePromptNames(resp); !equalStrings(got, tc.want) {
				t.Fatalf("base prompts = %v, want %v", got, tc.want)
			}
		})
	}
}
