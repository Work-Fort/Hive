// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestParseModelTier(t *testing.T) {
	for _, s := range []string{"", "frontier", "standard", "basic"} {
		if got, err := ParseModelTier(s); err != nil || string(got) != s {
			t.Errorf("ParseModelTier(%q) = %q, %v", s, got, err)
		}
	}
	if _, err := ParseModelTier("huge"); err == nil {
		t.Error("an unknown tier was accepted")
	}
	if ModelTier("").Effective() != ModelTierStandard {
		t.Error("unset tier is not standard")
	}
}

func TestScaffoldLoadValidation(t *testing.T) {
	if l, err := ParseDocumentLoad("scaffold"); err != nil || l != DocumentLoadScaffold {
		t.Errorf("ParseDocumentLoad(scaffold) = %q, %v", l, err)
	}
	if err := ValidateDocumentLoad(DocumentKindTeamMemory, DocumentLoadScaffold); err != nil {
		t.Errorf("scaffold team memory: %v", err)
	}
	if err := ValidateDocumentLoad(DocumentKindRole, DocumentLoadScaffold); err == nil {
		t.Error("scaffold role document accepted")
	}
}

func TestMemoryBudget(t *testing.T) {
	if got := MemoryBudget(32768, 0.25); got != 8192 {
		t.Errorf("budget = %d, want 8192", got)
	}
	if got := MemoryBudget(1001, 0.25); got != 250 {
		t.Errorf("budget = %d, want 250 (floor)", got)
	}
	if MemoryBudget(0, 0.25) != 0 || MemoryBudget(1000, 0) != 0 {
		t.Error("unknown window or share must mean no budget")
	}
	if got := EstimateTokens(strings.Repeat("a", 9)); got != 3 {
		t.Errorf("tokens = %d, want 3", got)
	}
}

func TestSelectScaffold(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cands := []ScaffoldCandidate{
		{ID: "org", Level: MemoryLevelOrg, UpdatedAt: t0, Tokens: 100},
		{ID: "team-old", Level: MemoryLevelTeam, UpdatedAt: t0, Tokens: 100},
		{ID: "team-new", Level: MemoryLevelTeam, UpdatedAt: t0.Add(time.Hour), Tokens: 100},
		{ID: "agent", Level: MemoryLevelAgent, UpdatedAt: t0, Tokens: 100},
	}
	cases := []struct {
		name        string
		tier        ModelTier
		always, bud int64
		keep, drop  []string
		wantTokens  int64
	}{
		{"frontier loads none", ModelTierFrontier, 50, 1000, nil, nil, 50},
		{"standard, no budget", ModelTierStandard, 50, 0, []string{"agent", "org", "team-new", "team-old"}, nil, 450},
		{"unset tier counts as standard", "", 0, 0, []string{"agent", "org", "team-new", "team-old"}, nil, 400},
		{"basic, all fit", ModelTierBasic, 50, 450, []string{"agent", "org", "team-new", "team-old"}, nil, 450},
		{"basic, over budget drops lowest first", ModelTierBasic, 50, 300, []string{"agent", "team-new"}, []string{"org", "team-old"}, 250},
		{"always docs alone exceed the budget", ModelTierBasic, 500, 300, nil, []string{"agent", "org", "team-new", "team-old"}, 500},
	}
	for _, c := range cases {
		keep, drop, tokens := SelectScaffold(c.tier, c.always, c.bud, cands)
		if !slices.Equal(keys(keep), c.keep) || !slices.Equal(keys(drop), c.drop) || tokens != c.wantTokens {
			t.Errorf("%s: keep=%v drop=%v tokens=%d, want keep=%v drop=%v tokens=%d", c.name, keys(keep), keys(drop), tokens, c.keep, c.drop, c.wantTokens)
		}
	}
	// A big important document is never dropped for a small unimportant one.
	keep, drop, _ := SelectScaffold(ModelTierBasic, 0, 150, []ScaffoldCandidate{
		{ID: "big-agent", Level: MemoryLevelAgent, UpdatedAt: t0, Tokens: 200},
		{ID: "small-org", Level: MemoryLevelOrg, UpdatedAt: t0, Tokens: 10},
	})
	if len(keep) != 0 || len(drop) != 2 {
		t.Errorf("keep=%v drop=%v, want everything dropped", keys(keep), keys(drop))
	}
}

func TestValidateModelPresetTier(t *testing.T) {
	p := &ModelPreset{Name: "p", Tier: "huge"}
	if err := ValidateModelPreset(p); err == nil {
		t.Error("an invalid tier was accepted")
	}
	p.Tier = ModelTierBasic
	if err := ValidateModelPreset(p); err != nil {
		t.Errorf("valid tier: %v", err)
	}
}
