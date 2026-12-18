// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestRouting_CatalogPolicyAndCandidates(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	tok := h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"})

	team, err := c.CreateTeam(ctx(), "workfort")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAgentWithInput(ctx(), client.CreateAgentInput{ID: "agt_flow", Name: "flow-dev", TeamID: team.ID}); err != nil {
		t.Fatal(err)
	}

	// Accounts through the CLI flags and the Go client.
	if out, err := runHiveAs(t, h, tok, "catalog", "accounts", "create", "claude-work", "--kind", "claude-acp",
		"--credential-ref", "claude-work", "--allot-account", "work"); err != nil {
		t.Fatalf("create claude-work: %v\n%s", err, out)
	}
	if out, err := runHiveAs(t, h, tok, "catalog", "accounts", "create", "anthropic-key", "--kind", "anthropic-api",
		"--credential-ref", "anthropic-key", "--tier", "api"); err != nil {
		t.Fatalf("create anthropic-key: %v\n%s", err, out)
	}
	if out, err := runHiveAs(t, h, tok, "catalog", "accounts", "create", "claude-off", "--kind", "claude-acp",
		"--credential-ref", "claude-off", "--routable=false"); err != nil {
		t.Fatalf("create claude-off: %v\n%s", err, out)
	}
	routable := true
	agy, err := c.CreateProviderAccount(ctx(), client.CreateProviderAccountRequest{Name: "agy", Kind: "agy-acp", Routable: &routable})
	if err != nil || agy.Tier != client.AccountTierSubscription || !agy.Routable || agy.AllotProvider != "agy" || agy.AllotAccount != "agy" {
		t.Fatalf("create agy = %+v, %v", agy, err)
	}
	out, err := runHiveAs(t, h, tok, "catalog", "accounts", "update", "claude-off", "--allot-provider", "claude-max", "--json")
	if err != nil {
		t.Fatalf("update claude-off: %v\n%s", err, out)
	}
	var off client.ProviderAccount
	if err := json.Unmarshal([]byte(out), &off); err != nil || off.Routable || off.AllotProvider != "claude-max" {
		t.Fatalf("claude-off = %+v (%v): %s", off, err, out)
	}
	accts, err := c.ListProviderAccounts(ctx())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accts {
		if a.Name == "anthropic-key" && a.Tier != client.AccountTierOverflow {
			t.Errorf("anthropic-key tier = %q", a.Tier)
		}
	}

	// Catalog models with canonical mapping and Allot groups.
	for _, acct := range []string{"claude-work", "anthropic-key", "claude-off"} {
		if out, err := runHiveAs(t, h, tok, "catalog", "models", "add", acct, "claude-opus-5-5", "claude-sonnet-5-5"); err != nil {
			t.Fatalf("models add %s: %v\n%s", acct, err, out)
		}
	}
	out, err = runHiveAs(t, h, tok, "catalog", "models", "add", "agy", "agy-native-opus",
		"--canonical-model", "claude-opus-5-5", "--allot-group", "3p", "--json")
	if err != nil {
		t.Fatalf("models add agy: %v\n%s", err, out)
	}
	cat, err := c.PutCatalogModels(ctx(), "agy", []client.DiscoveredModelInput{{ID: "agy-native-opus", ContextWindow: 1000}})
	if err != nil || len(cat.Models) != 1 || cat.Models[0].CanonicalModel != "claude-opus-5-5" || cat.Models[0].AllotGroup != "3p" {
		t.Fatalf("agy catalog after refresh = %+v, %v", cat, err)
	}

	// Pinned profile only: one candidate.
	if out, err := runHiveAs(t, h, tok, "profile", "set", "agt_flow", "--account", "claude-work", "--model", "claude-sonnet-5-5"); err != nil {
		t.Fatalf("profile set: %v\n%s", err, out)
	}
	res, err := c.ResolveCandidates(ctx(), client.ResolveCandidatesRequest{Agent: "flow-dev"})
	if err != nil || len(res.Candidates) != 1 || res.Candidates[0].ID != "claude-work:claude-sonnet-5-5" ||
		res.Candidates[0].Allot != (client.CandidateAllot{Provider: "claude", Account: "work"}) || res.AvoidColdStart != nil {
		t.Fatalf("pinned candidates = %+v, %v", res, err)
	}

	// Routing policy through the CLI.
	out, err = runHiveAs(t, h, tok, "profile", "set", "agt_flow", "--account", "claude-work", "--model", "claude-sonnet-5-5",
		"--canonical-model", "claude-opus-5-5", "--strategy", "balance", "--avoid-cold-start=false",
		"--allowed-accounts", "anthropic-key,agy,claude-work,claude-off", "--allow-overflow", "--json")
	if err != nil {
		t.Fatalf("profile set routing: %v\n%s", err, out)
	}
	var ap client.AgentProfile
	if err := json.Unmarshal([]byte(out), &ap); err != nil || ap.Profile == nil || ap.Profile.CanonicalModel != "claude-opus-5-5" ||
		ap.Profile.AllowOverflow == nil || !*ap.Profile.AllowOverflow || len(ap.Profile.AllowedAccounts) != 4 {
		t.Fatalf("profile with routing = %+v (%v): %s", ap.Profile, err, out)
	}
	out, err = runHiveAs(t, h, tok, "profiles", "resolve-candidates", "flow-dev", "--json")
	if err != nil {
		t.Fatalf("resolve-candidates: %v\n%s", err, out)
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode: %v: %s", err, out)
	}
	var ids []string
	for _, cand := range res.Candidates {
		ids = append(ids, cand.ID)
	}
	if got := strings.Join(ids, ","); got != "agy:agy-native-opus,claude-work:claude-opus-5-5,anthropic-key:claude-opus-5-5" ||
		res.Strategy != "balance" || res.AvoidColdStart == nil || *res.AvoidColdStart {
		t.Fatalf("candidates = %s (%+v)", got, res)
	}
	if a := res.Candidates[0]; a.Allot.Group != "3p" || a.Profile.Model != "agy-native-opus" || a.Profile.Settings["context_window"] != float64(1000) {
		t.Errorf("agy candidate = %+v", a)
	}
	if o := res.Candidates[2]; o.Tier != client.AccountTierOverflow || o.CredentialSource != "secret" || o.Profile.CredentialRef != "anthropic-key" {
		t.Errorf("overflow candidate = %+v", o)
	}

	// --model overrides; text output lists the candidates.
	out, err = runHiveAs(t, h, tok, "profiles", "resolve-candidates", "flow-dev", "--model", "claude-sonnet-5-5")
	if err != nil || !strings.Contains(out, "canonical_model=claude-sonnet-5-5") ||
		!strings.Contains(out, "claude-work:claude-sonnet-5-5") || !strings.Contains(out, "anthropic-key:claude-sonnet-5-5") ||
		strings.Contains(out, "claude-off") {
		t.Fatalf("resolve-candidates --model: %v\n%s", err, out)
	}
}
