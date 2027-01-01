// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Admins hold every capability of their tier in each way that Hive checks one,
// also a capability that a later Hive adds.
func TestPolicyManageImpliesAllNonSuperAdminCapabilities(t *testing.T) {
	const future = "zz-future:frobnicate"
	policy.KnownCapabilities[future] = struct{}{}
	t.Cleanup(func() { delete(policy.KnownCapabilities, future) })

	manage := func(c string) bool { return c != "policy:admin" && !policy.IsExplicitOnlyCapability(c) }
	admin := func(c string) bool { return !policy.IsExplicitOnlyCapability(c) }
	only := func(name string) func(string) bool { return func(c string) bool { return c == name } }
	none := only("")

	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: "tm-b", Name: "team-b"}
	must(t, e.store.CreateTeam(ctx, teamB))
	principals := []string{"rule-manage", "rule-admin", "bundle-manage", "bundle-admin", "team-manage", "wildcard", "plain"}
	for _, id := range principals {
		must(t, e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: e.teamA.ID}))
		e.tokens[id] = hiveauth.Identity{Subject: id, Username: id, AuthMethod: "mtls"}
	}
	e.grant("rule-manage", "*", "policy:manage")
	e.grant("rule-admin", "*", "policy:admin")
	e.grant("team-manage", "team-a", "policy:manage")
	for target, permission := range map[string]string{
		"bundle-manage": "hive:policy:manage", "bundle-admin": "hive:policy:admin", "wildcard": "*:*:manage",
	} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "root-tok",
			map[string]any{"name": target, "label": target, "grants": []map[string]any{{"permission": permission}}})
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "root-tok",
			map[string]any{"id": target, "bundle": target, "principals": []string{target}})
	}
	e.authz.InvalidateBundles()

	// holds asks every check about one capability and wants the same answer.
	// teamID and team name the same team ("" is global).
	holds := func(t *testing.T, token, capability, teamID, team string, want bool) {
		t.Helper()
		id := e.tokens[token]
		c := hiveauth.ContextWithIdentity(ctx, id)
		if got := e.authz.AuthorizeREST(c, capability, teamID) == nil; got != want {
			t.Errorf("%s: AuthorizeREST %s on %q = %v, want %v", token, capability, team, got, want)
		}
		if teamID != "" { // MCP checks are always on a team
			if got := e.authz.CheckPermission(c, id.Username, capability, teamID) == nil; got != want {
				t.Errorf("%s: CheckPermission %s on %q = %v, want %v", token, capability, team, got, want)
			}
		}
		body := map[string]any{"capability": capability}
		if teamID != "" {
			body["resource"] = map[string]any{"type": "team", "team": teamID}
		}
		if got, reason := e.authzCheck(token, body); got != want {
			t.Errorf("%s: authz check %s on %q = %v (%s), want %v", token, capability, team, got, reason, want)
		}
		if len(id.Scopes) > 0 {
			return // evaluate knows no API key scopes
		}
		var dec policyEvaluateResponse
		must(t, json.Unmarshal(e.expect(http.StatusOK, http.MethodPost, "/v1/policy/evaluate", "root-tok", map[string]any{
			"subject": id.Subject, "username": id.Username, "auth_method": "mtls", "capability": capability, "team": team, "caller_team": "team-a",
		}), &dec))
		if dec.Allowed != want {
			t.Errorf("%s: evaluate %s on %q = %+v, want %v", token, capability, team, dec, want)
		}
	}
	sweep := func(t *testing.T, token string, global, onA, onB func(string) bool) {
		t.Helper()
		for c := range policy.KnownCapabilities {
			holds(t, token, c, "", "", global(c))
			holds(t, token, c, e.teamA.ID, "team-a", onA(c))
			holds(t, token, c, teamB.ID, "team-b", onB(c))
		}
	}

	for token, want := range map[string]func(string) bool{
		"rule-manage": manage, "bundle-manage": manage, "rule-admin": admin, "bundle-admin": admin, "plain": none,
	} {
		t.Run(token, func(t *testing.T) { sweep(t, token, want, want, want) })
	}
	t.Run("team-manage", func(t *testing.T) { sweep(t, "team-manage", none, only("policy:manage"), none) })
	t.Run("wildcard", func(t *testing.T) {
		for _, c := range []string{"policy:manage", "policy:admin", "agent:manage", "role:lock", future} {
			holds(t, "wildcard", c, "", "", false)
			holds(t, "wildcard", c, e.teamA.ID, "team-a", false)
		}
		holds(t, "wildcard", "team:manage", "", "", true)
	})

	// The scopes of a key only narrow what its principal holds.
	t.Run("API key scopes", func(t *testing.T) {
		for name, c := range map[string]struct {
			principal string
			scopes    []string
			want      func(string) bool
		}{
			"manage":              {"rule-manage", []string{"policy:manage"}, manage},
			"manage alias":        {"bundle-manage", []string{"hive:policy:manage"}, manage},
			"manage of an admin":  {"rule-admin", []string{"policy:manage"}, manage},
			"admin":               {"rule-admin", []string{"policy:admin"}, admin},
			"admin alias":         {"bundle-admin", []string{"hive:policy:admin"}, admin},
			"star":                {"rule-admin", []string{"*"}, admin},
			"star of a manager":   {"rule-manage", []string{"*"}, manage},
			"narrow":              {"rule-manage", []string{"agent:read"}, only("agent:read")},
			"narrow of an admin":  {"rule-admin", []string{"memory:read"}, only("memory:read")},
			"manage without role": {"plain", []string{"policy:manage"}, none},
			"star without role":   {"plain", []string{"*"}, none},
		} {
			t.Run(name, func(t *testing.T) {
				token := "key " + name
				e.tokens[token] = hiveauth.Identity{Subject: c.principal, Username: c.principal, AuthMethod: hiveauth.AuthMethodAPIKey, Scopes: c.scopes}
				for capability := range policy.KnownCapabilities {
					holds(t, token, capability, "", "", c.want(capability))
					holds(t, token, capability, teamB.ID, "team-b", c.want(capability))
				}
			})
		}
	})

	// The routes themselves, for one that each kind of capability guards.
	t.Run("routes", func(t *testing.T) {
		rule := func(c string) map[string]any {
			return map[string]any{"team": "team-a", "principals": []string{"somebody"}, "capabilities": []string{c}}
		}
		for token, tier := range map[string]string{
			"rule-manage": "manage", "bundle-manage": "manage", "rule-admin": "admin", "bundle-admin": "admin",
			"team-manage": "", "wildcard": "", "plain": "",
		} {
			ordinary, created, super := http.StatusForbidden, http.StatusForbidden, http.StatusForbidden
			if tier != "" {
				ordinary, created = http.StatusOK, http.StatusCreated
			}
			if tier == "admin" {
				super = http.StatusCreated
			}
			e.expect(ordinary, http.MethodGet, runtimeEnvPath, token, nil)
			e.expect(ordinary, http.MethodGet, "/v1/policy", token, nil)
			e.expect(ordinary, http.MethodPut, keeperSettingsPath, token, map[string]any{"default_keeper": "k1"})
			e.expect(created, http.MethodPost, "/v1/roles", token, map[string]any{"name": "rl-" + token})
			e.expect(created, http.MethodPost, "/v1/policy/rules", token, rule("role:lock"))
			e.expect(created, http.MethodPost, "/v1/policy/rules", token, rule("provisioning:delegate"))
			e.expect(super, http.MethodPost, "/v1/policy/rules", token, rule("policy:admin"))
			e.expect(super, http.MethodPost, "/v1/policy/rules", token, rule("*"))
			e.expect(super, http.MethodPost, "/v1/policy/groups", token, map[string]any{"name": "super-" + token, "protected": true})
			e.expect(super, http.MethodPost, "/v1/policy/bundles", token,
				map[string]any{"name": "super-" + token, "label": "x", "grants": []map[string]any{{"permission": "hive:policy:admin"}}})
		}
	})
}
