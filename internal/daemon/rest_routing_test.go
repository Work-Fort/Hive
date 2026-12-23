// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

type candidatesBody struct {
	AgentID        string                     `json:"agent_id"`
	CanonicalModel string                     `json:"canonical_model"`
	Strategy       string                     `json:"strategy"`
	AvoidColdStart *bool                      `json:"avoid_cold_start"`
	Candidates     []routingCandidateResponse `json:"candidates"`
}

func candidateIDs(b candidatesBody) string {
	ids := make([]string, len(b.Candidates))
	for i, c := range b.Candidates {
		ids[i] = c.ID
	}
	return strings.Join(ids, ",")
}

func TestResolveCandidates_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	root := "root-tok"

	flowDev := &domain.Agent{ID: "agt_flowdev", Name: "flow-dev", TeamID: e.teamA.ID}
	if err := e.store.CreateAgent(ctx, flowDev); err != nil {
		t.Fatal(err)
	}
	e.tokens["flow-tok"] = hiveauth.Identity{Subject: "flow-svc", Username: "flow-svc", AuthMethod: "mtls"}

	// Accounts with routing metadata.
	for _, a := range []map[string]any{
		{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work", "allot_account": "work"},
		{"name": "claude-home", "kind": "claude-acp", "credential_ref": "claude-home"},
		{"name": "agy", "kind": "agy-acp"},
		{"name": "anthropic-key", "kind": "anthropic-api", "credential_ref": "anthropic-key", "tier": "api"},
		{"name": "claude-off", "kind": "claude-acp", "credential_ref": "claude-off", "routable": false},
	} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root, a)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "bad-tier", "kind": "agy-acp", "tier": "premium"})
	acct := decodeJSON[providerAccountResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/anthropic-key", root, nil))
	if acct.Tier != "overflow" || !acct.Routable || acct.AllotProvider != "anthropic-api" || acct.AllotAccount != "anthropic-key" {
		t.Errorf("anthropic-key = %+v", acct)
	}
	acct = decodeJSON[providerAccountResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/claude-off", root, nil))
	if acct.Tier != "subscription" || acct.Routable || acct.AllotProvider != "claude" {
		t.Errorf("claude-off = %+v", acct)
	}
	acct = decodeJSON[providerAccountResponse](t, e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/claude-off", root,
		map[string]any{"allot_provider": "claude-max"}))
	if acct.Routable || acct.AllotProvider != "claude-max" {
		t.Errorf("patched claude-off = %+v", acct)
	}

	// Catalog: native IDs mapped to canonical models.
	opus := map[string]any{"id": "claude-opus-5-5"}
	for account, models := range map[string][]map[string]any{
		"claude-work":   {opus, {"id": "claude-sonnet-5-5"}},
		"claude-home":   {opus},
		"claude-off":    {opus},
		"anthropic-key": {opus},
		"agy":           {{"id": "agy-opus-native", "canonical_model": "claude-opus-5-5", "allot_group": "3p"}},
	} {
		e.expect(http.StatusOK, http.MethodPut, "/v1/catalog/accounts/"+account+"/models", root, map[string]any{"models": models})
	}
	cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/catalog/accounts/agy/models", root,
		map[string]any{"models": []map[string]any{{"id": "agy-opus-native", "context_window": 1000000}}}))
	if len(cat.Models) != 1 || cat.Models[0].CanonicalModel != "claude-opus-5-5" || cat.Models[0].AllotGroup != "3p" {
		t.Errorf("agy catalog after refresh = %+v", cat)
	}

	// Pinned profile, no routing policy.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+flowDev.ID+"/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-sonnet-5-5", "settings": map[string]any{"temperature": 0.5}})

	// RBAC: profile:resolve (or agent:manage) is required.
	req := map[string]any{"agent": "flow-dev"}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok", req)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok", map[string]any{"agent": "nobody"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/profiles/resolve-candidates", "agent-tok", req)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "*", "principals": []string{"flow-svc"}, "capabilities": []string{"profile:resolve"}})
	e.expect(http.StatusNotFound, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok", map[string]any{"agent": "nobody"})
	// profile:resolve does not grant agent management.
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/"+flowDev.ID+"/profile", "flow-tok",
		map[string]any{"account": "claude-home", "model": "claude-opus-5-5"})

	// Without a canonical model the pinned profile is the only candidate.
	raw := e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok", req)
	if strings.Contains(string(raw), "avoid_cold_start") || strings.Contains(string(raw), "profile_revision") {
		t.Errorf("unexpected fields: %s", raw)
	}
	res := decodeJSON[candidatesBody](t, raw)
	if res.AgentID != flowDev.ID || res.CanonicalModel != "claude-sonnet-5-5" || res.Strategy != "drain_soonest_reset" ||
		candidateIDs(res) != "claude-work:claude-sonnet-5-5" {
		t.Fatalf("pinned = %s", raw)
	}
	c := res.Candidates[0]
	if c.Tier != "subscription" || c.CredentialSource != "auth_share" || c.CredentialShare != "claude-work" ||
		c.Allot != (candidateAllotResponse{Provider: "claude", Account: "work", Group: ""}) ||
		c.Profile.Account != "claude-work" || c.Profile.AccountKind != "claude-acp" || c.Profile.Runtime != "adjutant-acp" ||
		c.Profile.Harness != "claude-agent-acp" || c.Profile.Provider != "anthropic" || c.Profile.CredentialRef != "claude-work" ||
		c.Profile.Settings["temperature"] != 0.5 ||
		c.Profile.AllotProvider != "claude" || c.Profile.AllotAccount != "work" {
		t.Errorf("pinned candidate = %+v", c)
	}
	// By agent ID too; the pinned account is used even when not routable.
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/claude-work", root, map[string]any{"routable": false})
	res = decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok",
		map[string]any{"agent": flowDev.ID}))
	if candidateIDs(res) != "claude-work:claude-sonnet-5-5" {
		t.Errorf("pinned non-routable = %+v", res)
	}
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/claude-work", root, map[string]any{"routable": true})

	// A model override routes dynamically with the default policy: no
	// overflow, no non-routable accounts, ordered by account name.
	res = decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok",
		map[string]any{"agent": "flow-dev", "model": "claude-opus-5-5"}))
	if res.CanonicalModel != "claude-opus-5-5" || candidateIDs(res) != "agy:agy-opus-native,claude-home:claude-opus-5-5,claude-work:claude-opus-5-5" {
		t.Fatalf("override = %+v", res)
	}
	agy := res.Candidates[0]
	if agy.Allot != (candidateAllotResponse{Provider: "agy", Account: "agy", Group: "3p"}) || agy.Profile.Model != "agy-opus-native" ||
		agy.Profile.Harness != "agy" || agy.CredentialSource != "auth_share" || agy.CredentialShare != "" || agy.Profile.Settings["context_window"] != float64(1000000) ||
		agy.Profile.Settings["temperature"] != 0.5 ||
		agy.Profile.AllotProvider != "agy" || agy.Profile.AllotAccount != "agy" {
		t.Errorf("agy candidate = %+v", agy)
	}

	// Routing policy on the agent profile: allowlist order, overflow last.
	raw = e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+flowDev.ID+"/profile", root, map[string]any{
		"account": "claude-work", "model": "claude-sonnet-5-5",
		"canonical_model": "claude-opus-5-5", "strategy": "sequential", "avoid_cold_start": false,
		"allowed_accounts": []string{"anthropic-key", "claude-work", "agy", "claude-off"}, "allow_overflow": true,
	})
	prof := decodeJSON[agentProfileResponse](t, raw)
	if prof.Profile == nil || prof.Profile.CanonicalModel != "claude-opus-5-5" || prof.Profile.Strategy != "sequential" ||
		prof.Profile.AllowOverflow == nil || !*prof.Profile.AllowOverflow || len(prof.Profile.AllowedAccounts) != 4 {
		t.Errorf("profile with routing = %s", raw)
	}
	raw = e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok", req)
	res = decodeJSON[candidatesBody](t, raw)
	if res.Strategy != "sequential" || res.AvoidColdStart == nil || *res.AvoidColdStart ||
		candidateIDs(res) != "claude-work:claude-opus-5-5,agy:agy-opus-native,anthropic-key:claude-opus-5-5" {
		t.Fatalf("policy = %s", raw)
	}
	if o := res.Candidates[2]; o.Tier != "overflow" || o.CredentialSource != "secret" || o.CredentialShare != "" || o.Profile.Runtime != "adjutant-native" ||
		o.Allot.Provider != "anthropic-api" {
		t.Errorf("overflow candidate = %+v", o)
	}
	if !strings.Contains(string(raw), `"credential_share":""`) {
		t.Errorf("credential_share must always be present: %s", raw)
	}
	// With --nexus-auth-share, an auth_share login is the folder below it.
	shared := NewProfileService(e.store)
	shared.SetAuthShare("workfort-auth")
	rc, err := shared.ResolveCandidates(ctx, flowDev, "")
	if err != nil {
		t.Fatal(err)
	}
	var shares []string
	for _, c := range rc.Candidates {
		shares = append(shares, c.ID+"="+c.CredentialShare)
	}
	if got := strings.Join(shares, ","); got != "claude-work:claude-opus-5-5=workfort-auth/claude-work,agy:agy-opus-native=,anthropic-key:claude-opus-5-5=" {
		t.Errorf("credential shares with auth share = %s", got)
	}
	// The pinned profile (provisioning contract) is unchanged by routing.
	full := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+flowDev.ID+"/profile", root, nil))
	if full.Effective == nil || full.Effective.Account != "claude-work" || full.Effective.Model != "claude-sonnet-5-5" {
		t.Errorf("effective = %+v", full.Effective)
	}

	// Team default policy is inherited; agent fields override it.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+flowDev.ID+"/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-sonnet-5-5", "allow_overflow": false})
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root, map[string]any{
		"account": "claude-home", "model": "claude-opus-5-5", "canonical_model": "claude-opus-5-5",
		"denied_accounts": []string{"agy"}, "allow_overflow": true,
	})
	res = decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok", req))
	if res.CanonicalModel != "claude-opus-5-5" || res.Strategy != "drain_soonest_reset" || res.AvoidColdStart != nil ||
		candidateIDs(res) != "claude-home:claude-opus-5-5,claude-work:claude-opus-5-5" {
		t.Errorf("inherited = %+v", res)
	}
	// A canonical model nobody serves yields no candidates.
	res = decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok",
		map[string]any{"agent": "flow-dev", "model": "gpt-9"}))
	if res.Candidates == nil || len(res.Candidates) != 0 {
		t.Errorf("unknown model = %+v", res)
	}

	// Validation.
	for _, bad := range []map[string]any{
		{"account": "claude-work", "model": "m", "strategy": "random"},
		{"account": "claude-work", "model": "m", "allowed_accounts": []string{"Bad Name"}},
		{"account": "claude-work", "model": "m", "denied_accounts": []string{"agy", "agy"}},
		{"account": "claude-work", "model": "m", "canonical_model": "has space"},
	} {
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/"+flowDev.ID+"/profile", root, bad)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/profiles/resolve-candidates", "flow-tok",
		map[string]any{"agent": "flow-dev", "model": "has space"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/catalog/accounts/agy/models", root,
		map[string]any{"models": []map[string]any{{"id": "x", "allot_group": "Not A Slug"}}})

	// agent:manage holders may resolve too.
	e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", root, req)
}
