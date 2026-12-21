// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// tieredFixture has an agent configured for a frontier model, always and
// scaffold memory of 100 estimated tokens each, and presets for three tiers.
func tieredFixture(t *testing.T) (*ProvisioningService, *domain.Agent) {
	t.Helper()
	store, err := openTestStore("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	must := func(errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	team := &domain.Team{ID: NewID("tm"), Name: "team"}
	agent := &domain.Agent{ID: "dev", Name: "dev", TeamID: team.ID, Model: "big-frontier-1"}
	must(store.CreateTeam(ctx, team), store.CreateAgent(ctx, agent),
		store.CreateModelPreset(ctx, &domain.ModelPreset{Name: "frontier", ProviderPattern: "*", ModelPattern: "*frontier*", Priority: 10, Tier: domain.ModelTierFrontier}),
		store.CreateModelPreset(ctx, &domain.ModelPreset{Name: "tiny", ProviderPattern: "*", ModelPattern: "*tiny*", Priority: 10, Tier: domain.ModelTierBasic,
			Settings: map[string]any{"context_window": int64(1600)}}), // budget 400 tokens
		store.CreateModelPreset(ctx, &domain.ModelPreset{Name: "mid", ProviderPattern: "*", ModelPattern: "*mid*", Priority: 10, Tier: domain.ModelTierStandard}))
	body := strings.Repeat("x", 400) // 100 tokens
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, d := range []*domain.Document{
		{ID: "org-always", Kind: domain.DocumentKindOrgMemory, Title: "", Content: body},
		{ID: "org-scaf", Kind: domain.DocumentKindOrgMemory, Title: "", Content: body, Load: domain.DocumentLoadScaffold},
		{ID: "team-scaf", Kind: domain.DocumentKindTeamMemory, TeamID: team.ID, Title: "", Content: body, Load: domain.DocumentLoadScaffold},
		{ID: "mem-scaf", Kind: domain.DocumentKindMemory, AgentID: agent.ID, Title: "", Content: body, Load: domain.DocumentLoadScaffold},
	} {
		d.UpdatedAt = t0
		must(store.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}
	return NewProvisioningService(store, NewHealthService(), 10), agent
}

func docIDs(resp *domain.ProvisioningResponse) []string {
	var out []string
	for _, l := range [][]domain.Document{resp.OrgMemory, resp.TeamMemory, resp.ProjectMemory, resp.Memory} {
		for _, d := range l {
			if !strings.HasPrefix(d.ID, "synthetic:") {
				out = append(out, d.ID)
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestProvisioning_TieredMemory(t *testing.T) {
	ps, agent := tieredFixture(t)
	ctx := context.Background()
	all := []string{"mem-scaf", "org-always", "org-scaf", "team-scaf"}

	// The configured model is frontier: scaffold documents are reference.
	resp, err := ps.Resolve(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, []string{"org-always"}) {
		t.Errorf("frontier loaded %v", got)
	}
	if resp.Model != "big-frontier-1" || resp.Tier != domain.ModelTierFrontier || resp.MemoryTokens != 100 || len(resp.ScaffoldDropped) != 0 {
		t.Errorf("frontier response = model %q tier %q tokens %d dropped %v", resp.Model, resp.Tier, resp.MemoryTokens, resp.ScaffoldDropped)
	}
	if resp.ReferenceCounts != (domain.ProvisioningReferenceCounts{Org: 1, Team: 1, Memory: 1}) {
		t.Errorf("reference counts = %+v", resp.ReferenceCounts)
	}

	// A reported standard model without a window loads everything, no budget.
	resp, err = ps.Resolve(ctx, agent.ID, ProvisioningOptions{Model: "x-mid-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, all) || resp.Tier != domain.ModelTierStandard || resp.MemoryBudgetTokens != 0 || resp.MemoryTokens != 400 {
		t.Errorf("standard loaded %v tier %q budget %d tokens %d", got, resp.Tier, resp.MemoryBudgetTokens, resp.MemoryTokens)
	}

	// An unknown model counts as standard.
	resp, err = ps.Resolve(ctx, agent.ID, ProvisioningOptions{Model: "mystery"})
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, all) || resp.Tier != domain.ModelTierStandard || resp.Model != "mystery" {
		t.Errorf("unknown model loaded %v tier %q model %q", got, resp.Tier, resp.Model)
	}

	// A basic model is held to 25% of its window (400 tokens): the always
	// document (100) plus three scaffold documents (300) just fit.
	resp, err = ps.Resolve(ctx, agent.ID, ProvisioningOptions{Model: "a-tiny-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, all) || resp.MemoryBudgetTokens != 400 || resp.MemoryTokens != 400 || resp.ContextWindow != 1600 {
		t.Errorf("basic loaded %v budget %d tokens %d window %d", got, resp.MemoryBudgetTokens, resp.MemoryTokens, resp.ContextWindow)
	}

	// A smaller reported window overrides the catalog's: 1200 -> 300 tokens;
	// the org scaffold document (lowest priority) goes first, then the team's.
	resp, err = ps.Resolve(ctx, agent.ID, ProvisioningOptions{Model: "a-tiny-1", ContextWindow: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, []string{"mem-scaf", "org-always", "team-scaf"}) {
		t.Errorf("over budget loaded %v", got)
	}
	if !slices.Equal(resp.ScaffoldDropped, []string{"org-scaf"}) || resp.MemoryBudgetTokens != 300 || resp.MemoryTokens != 300 || resp.ContextWindow != 1200 {
		t.Errorf("over budget: dropped %v budget %d tokens %d window %d", resp.ScaffoldDropped, resp.MemoryBudgetTokens, resp.MemoryTokens, resp.ContextWindow)
	}
	if resp.ReferenceCounts.Org != 1 {
		t.Errorf("dropped scaffold is not counted as reference: %+v", resp.ReferenceCounts)
	}

	// Always documents are never dropped, even when they exceed the budget.
	resp, err = ps.Resolve(ctx, agent.ID, ProvisioningOptions{Model: "a-tiny-1", ContextWindow: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, []string{"org-always"}) || len(resp.ScaffoldDropped) != 3 {
		t.Errorf("tiny window loaded %v dropped %v", got, resp.ScaffoldDropped)
	}

	// The reported model decides, not the configured one: frontier again.
	resp, err = ps.Resolve(ctx, agent.ID, ProvisioningOptions{Model: "z-frontier-9", ContextWindow: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if got := docIDs(resp); !slices.Equal(got, []string{"org-always"}) || resp.Tier != domain.ModelTierFrontier {
		t.Errorf("reported frontier loaded %v tier %q", got, resp.Tier)
	}
}

func TestProvisioningOptions(t *testing.T) {
	if o, err := provisioningOptions(" m ", " 4096 "); err != nil || o.Model != "m" || o.ContextWindow != 4096 {
		t.Errorf("valid = %+v, %v", o, err)
	}
	if o, err := provisioningOptions("", ""); err != nil || o != (ProvisioningOptions{}) {
		t.Errorf("empty = %+v, %v", o, err)
	}
	for _, w := range []string{"0", "-5", "abc", "1.5"} {
		if _, err := provisioningOptions("", w); err == nil {
			t.Errorf("context_window %q accepted", w)
		}
	}
}
