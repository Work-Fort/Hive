// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestAccountRoutingDefaults(t *testing.T) {
	for kind, want := range map[string]string{
		AccountKindClaudeACP: "claude", AccountKindAgyACP: "agy", AccountKindAnthropicAPI: "anthropic-api",
		AccountKindGoogleAPI: "google-api", AccountKindOpenAIChatGPT: "openai-chatgpt", AccountKindGitHubCopilot: "github-copilot",
		AccountKindGrokACP: "grok", AccountKindXAIAPI: "xai-api", "mistral-acp": "mistral",
	} {
		if got := DefaultAllotProvider(kind); got != want {
			t.Errorf("DefaultAllotProvider(%q) = %q, want %q", kind, got, want)
		}
	}
	a := &ProviderAccount{Name: "claude-work", Kind: AccountKindClaudeACP, Provider: "custom"}
	if a.EffectiveAllotProvider() != "claude" || a.EffectiveAllotAccount() != "claude-work" || a.EffectiveTier() != AccountTierSubscription {
		t.Errorf("defaults = %s/%s/%s", a.EffectiveAllotProvider(), a.EffectiveAllotAccount(), a.EffectiveTier())
	}
	a.AllotProvider, a.AllotAccount = "claude-max", "work"
	if a.EffectiveAllotProvider() != "claude-max" || a.EffectiveAllotAccount() != "work" {
		t.Errorf("overrides = %s/%s", a.EffectiveAllotProvider(), a.EffectiveAllotAccount())
	}
}

func TestValidateProviderAccount_Tier(t *testing.T) {
	for in, want := range map[string]string{"": "subscription", "subscription": "subscription", "overflow": "overflow", "api": "overflow"} {
		a := &ProviderAccount{Name: "a", Kind: AccountKindAgyACP, Tier: in}
		if err := ValidateProviderAccount(a); err != nil || a.Tier != want {
			t.Errorf("tier %q -> %q, %v; want %q", in, a.Tier, err, want)
		}
	}
	for _, a := range []*ProviderAccount{
		{Name: "a", Kind: AccountKindAgyACP, Tier: "premium"},
		{Name: "a", Kind: AccountKindAgyACP, AllotProvider: "Bad"},
		{Name: "a", Kind: AccountKindAgyACP, AllotAccount: "has space"},
	} {
		if err := ValidateProviderAccount(a); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("ValidateProviderAccount(%+v) = %v", a, err)
		}
	}
}

func TestValidateDiscoveredModel_Routing(t *testing.T) {
	if err := ValidateDiscoveredModel(&DiscoveredModel{ModelID: "n", CanonicalModel: "claude-opus-5-5", AllotGroup: "3p"}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*DiscoveredModel{{ModelID: "n", CanonicalModel: "a b"}, {ModelID: "n", AllotGroup: "A"}} {
		if err := ValidateDiscoveredModel(m); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("ValidateDiscoveredModel(%+v) = %v", m, err)
		}
	}
	m := &DiscoveredModel{ModelID: "native"}
	if m.EffectiveCanonicalModel() != "native" {
		t.Error("canonical defaults to the native ID")
	}
}

func TestMergedRouting(t *testing.T) {
	yes, no := true, false
	team := &ProfileSpec{Routing: RoutingPolicy{CanonicalModel: "opus", Strategy: RoutingStrategyBalance, AllowOverflow: &yes,
		AllowedAccounts: []string{"a", "b"}, DeniedAccounts: []string{"c"}}}
	agent := &ProfileSpec{Routing: RoutingPolicy{AllowOverflow: &no, AvoidColdStart: &yes, AllowedAccounts: []string{"b"}}}
	got := MergedRouting(agent, team)
	if got.CanonicalModel != "opus" || got.Strategy != RoutingStrategyBalance || got.OverflowAllowed() ||
		got.AvoidColdStart == nil || !*got.AvoidColdStart || strings.Join(got.AllowedAccounts, ",") != "b" ||
		strings.Join(got.DeniedAccounts, ",") != "c" {
		t.Errorf("merged = %+v", got)
	}
	got.AllowedAccounts[0] = "mutated"
	if agent.Routing.AllowedAccounts[0] != "b" {
		t.Error("MergedRouting must not alias the layers")
	}
	none := MergedRouting(nil, nil)
	if !none.IsZero() || none.EffectiveStrategy() != RoutingStrategyDrainSoonestReset || none.OverflowAllowed() {
		t.Errorf("empty = %+v", none)
	}
}

func TestValidateRoutingPolicy(t *testing.T) {
	ok := RoutingPolicy{CanonicalModel: "opus", Strategy: RoutingStrategySequential, AllowedAccounts: []string{"a"}, DeniedAccounts: []string{"b"}}
	if err := ValidateRoutingPolicy(&ok); err != nil {
		t.Fatal(err)
	}
	many := make([]string, MaxRoutingAccounts+1)
	for i := range many {
		many[i] = "a" + strings.Repeat("x", i)
	}
	for _, p := range []RoutingPolicy{
		{Strategy: "random"}, {CanonicalModel: "a b"}, {AllowedAccounts: []string{"A"}},
		{DeniedAccounts: []string{"a", "a"}}, {AllowedAccounts: many},
	} {
		if err := ValidateRoutingPolicy(&p); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("ValidateRoutingPolicy(%+v) = %v", p, err)
		}
	}
}

func TestRoutingPolicyFilterAndSort(t *testing.T) {
	yes := true
	accts := map[string]*ProviderAccount{
		"sub-b":   {Name: "sub-b", Kind: AccountKindClaudeACP, Routable: true},
		"sub-a":   {Name: "sub-a", Kind: AccountKindClaudeACP, Routable: true},
		"off":     {Name: "off", Kind: AccountKindClaudeACP, Routable: false},
		"api":     {Name: "api", Kind: AccountKindAnthropicAPI, Routable: true, Tier: AccountTierOverflow},
		"blocked": {Name: "blocked", Kind: AccountKindAgyACP, Routable: true},
	}
	filter := func(p RoutingPolicy) []RoutingCandidate {
		var out []RoutingCandidate
		for _, name := range []string{"sub-b", "sub-a", "off", "api", "blocked"} {
			a := accts[name]
			if p.AccountRoutable(a) {
				out = append(out, NewRoutingCandidate(a, &ResolvedProfile{Account: a.Name, Model: "m"}, "", ""))
			}
		}
		SortCandidates(out, p.AllowedAccounts)
		return out
	}
	ids := func(c []RoutingCandidate) string {
		s := make([]string, len(c))
		for i := range c {
			s[i] = c[i].ID
		}
		return strings.Join(s, ",")
	}
	if got := ids(filter(RoutingPolicy{DeniedAccounts: []string{"blocked"}})); got != "sub-a:m,sub-b:m" {
		t.Errorf("default = %s", got)
	}
	if got := ids(filter(RoutingPolicy{AllowOverflow: &yes})); got != "blocked:m,sub-a:m,sub-b:m,api:m" {
		t.Errorf("overflow = %s", got)
	}
	if got := ids(filter(RoutingPolicy{AllowOverflow: &yes, AllowedAccounts: []string{"api", "sub-b", "off", "sub-a"}})); got != "sub-b:m,sub-a:m,api:m" {
		t.Errorf("allowed = %s", got)
	}
	c := NewRoutingCandidate(accts["api"], &ResolvedProfile{Account: "api", Model: "m"}, "3p", "")
	if c.Tier != AccountTierOverflow || c.CredentialSource != CredentialSourceSecret || c.Allot != (AllotRef{"anthropic-api", "api", "3p"}) {
		t.Errorf("candidate = %+v", c)
	}
}

func TestRoutingEncodeDecode(t *testing.T) {
	raw, err := EncodeRouting(RoutingPolicy{})
	if err != nil || raw != "{}" {
		t.Fatalf("encode zero = %q, %v", raw, err)
	}
	no := false
	in := RoutingPolicy{CanonicalModel: "opus", AvoidColdStart: &no}
	raw, _ = EncodeRouting(in)
	out, err := DecodeRouting(raw)
	if err != nil || out.CanonicalModel != "opus" || out.AvoidColdStart == nil || *out.AvoidColdStart {
		t.Fatalf("round trip = %+v, %v", out, err)
	}
	if p, err := DecodeRouting(""); err != nil || !p.IsZero() {
		t.Fatalf("decode empty = %+v, %v", p, err)
	}
}

func TestAutoSwitchValidate(t *testing.T) {
	ok := &AutoSwitch{Enabled: true, Accounts: []AutoSwitchAccount{{Account: "claude-work", Model: "claude-opus-5-5"}, {Account: "claude-personal"}}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid: %v", err)
	}
	if err := (*AutoSwitch)(nil).Validate(); err != nil {
		t.Errorf("nil: %v", err)
	}
	for name, a := range map[string]*AutoSwitch{
		"empty and on": {Enabled: true},
		"duplicate":    {Enabled: true, Accounts: []AutoSwitchAccount{{Account: "a"}, {Account: "a", Model: "m"}}},
		"bad slug":     {Enabled: true, Accounts: []AutoSwitchAccount{{Account: "No Way"}}},
		"too many": {Enabled: false, Accounts: func() []AutoSwitchAccount {
			var l []AutoSwitchAccount
			for i := 0; i <= MaxAutoSwitchAccounts; i++ {
				l = append(l, AutoSwitchAccount{Account: "a" + string(rune('a'+i))})
			}
			return l
		}()},
	} {
		if err := a.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Off with a list is fine; Lists is exact about the model.
	off := &AutoSwitch{Accounts: []AutoSwitchAccount{{Account: "a", Model: "m"}, {Account: "b"}}}
	if err := off.Validate(); err != nil || off.On() {
		t.Errorf("off: %v", err)
	}
	if !off.Lists("a", "") || !off.Lists("a", "m") || off.Lists("a", "x") || !off.Lists("b", "") || off.Lists("b", "m") || off.Lists("c", "") {
		t.Error("Lists")
	}
}

func TestAutoSwitchIsNotMergedOrHashed(t *testing.T) {
	as := &AutoSwitch{Enabled: true, Accounts: []AutoSwitchAccount{{Account: "a"}}}
	team := &ProfileSpec{Routing: RoutingPolicy{AutoSwitch: as}}
	if m := MergedRouting(nil, team); m.AutoSwitch != nil {
		t.Errorf("team default merged: %+v", m)
	}
	plain := &ProfileSpec{Account: "a", Model: "m"}
	with := &ProfileSpec{Account: "a", Model: "m", Routing: RoutingPolicy{AutoSwitch: as}}
	if OwnProfileHash(plain) != OwnProfileHash(with) {
		t.Error("auto switch changes the hash of what a VM runs on")
	}
	if with.Routing.IsZero() {
		t.Error("IsZero ignores auto switch")
	}
	c := with.Routing.Clone()
	c.AutoSwitch.Accounts[0].Account = "z"
	if as.Accounts[0].Account != "a" {
		t.Error("Clone is shallow")
	}
}

func TestAutoSwitchOffList(t *testing.T) {
	as := &AutoSwitch{Enabled: true, Accounts: []AutoSwitchAccount{{Account: "claude-work", Model: "m"}, {Account: "claude-personal"}}}
	for _, c := range []struct {
		as      *AutoSwitch
		account string
		want    bool
	}{
		{as, "claude-work", false}, // listed with a model: the account is what counts
		{as, "claude-personal", false},
		{as, "chatgpt-work", true},
		{as, "", false},
		{&AutoSwitch{Enabled: false, Accounts: as.Accounts}, "chatgpt-work", false},
		{nil, "chatgpt-work", false},
	} {
		if got := c.as.OffList(c.account); got != c.want {
			t.Errorf("OffList(%q) on %+v = %v, want %v", c.account, c.as, got, c.want)
		}
	}
}

func TestCandidateShare(t *testing.T) {
	for _, tc := range []struct{ source, ref, parent, want string }{
		{CredentialSourceAuthShare, "claude-work", "workfort-auth", "workfort-auth/claude-work"},
		{CredentialSourceAuthShare, "claude-work", "", "claude-work"},
		{CredentialSourceAuthShare, "", "workfort-auth", ""},
		{CredentialSourceAuthShare, "a/b", "workfort-auth", ""},
		{CredentialSourceAuthShare, "..", "", ""},
		{CredentialSourceSecret, "anthropic-key", "workfort-auth", ""},
		{"", "claude-work", "workfort-auth", ""},
	} {
		if got := CandidateShare(tc.source, tc.ref, tc.parent); got != tc.want {
			t.Errorf("CandidateShare(%q, %q, %q) = %q, want %q", tc.source, tc.ref, tc.parent, got, tc.want)
		}
	}
	c := NewRoutingCandidate(&ProviderAccount{Name: "claude-work", Kind: AccountKindClaudeACP},
		&ResolvedProfile{Account: "claude-work", Model: "m", CredentialRef: "claude-work"}, "", "workfort-auth")
	if c.CredentialShare != "workfort-auth/claude-work" {
		t.Errorf("candidate share = %q", c.CredentialShare)
	}
}
