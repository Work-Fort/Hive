// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// newDelegatedEnv has the delegated admin "ops-tok" (every routine right plus
// policy:manage and agent:manage) and bundles assigned so that:
//   - bundle-admin (policy:admin) and bundle-mgr (policy:manage, through the
//     role "policy") are admins only through bundles;
//   - team "secure" and role "locker" carry protected capabilities;
//   - team "readers" carries an ordinary bundle.
//
// "plain" is an ordinary agent on team-a.
func newDelegatedEnv(t *testing.T) (*dbPolicyEnv, map[string]*domain.Team) {
	t.Helper()
	store, err := openTestStore(t)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return newDelegatedEnvOn(t, store)
}

// newDelegatedEnvOn is newDelegatedEnv on an open, empty store.
func newDelegatedEnvOn(t *testing.T, store domain.Store) (*dbPolicyEnv, map[string]*domain.Team) {
	t.Helper()
	e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	teams := map[string]*domain.Team{"team-a": e.teamA}
	for _, name := range []string{"secure", "readers", "other", "mgrs"} {
		teams[name] = &domain.Team{ID: "tm-" + name, Name: name}
		must(e.store.CreateTeam(ctx, teams[name]))
	}
	for id, team := range map[string]string{"plain": "team-a", "bundle-admin": "team-a", "bundle-mgr": "mgrs", "self-locker": "team-a"} {
		must(e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id + "-name", TeamID: teams[team].ID}))
	}
	for _, name := range []string{"policy", "locker", "writer"} {
		must(e.store.CreateRole(ctx, &domain.Role{ID: "rl-" + name, Name: name}))
	}
	must(e.store.SetAgentRoles(ctx, "bundle-mgr", []domain.AgentRole{{AgentID: "bundle-mgr", RoleID: "rl-policy"}}))
	for name, grant := range map[string]domain.BundleGrant{
		"admin":  {Permission: "hive:policy:admin"},
		"manage": {Permission: "hive:policy:manage"},
		"agents": {Permission: "hive:agent:manage", Scope: map[string]string{"team": "self"}},
		"locks":  {Permission: "hive:role:lock"},
		"reader": {Permission: "*:*:read"},
	} {
		_, err := e.store.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: []domain.BundleGrant{grant}}, domain.BundleGuard{})
		must(err)
	}
	for _, a := range []domain.BundleAssignment{
		{ID: "a-admin", Bundle: "admin", Target: "bundle-admin"},
		{ID: "a-manage", Bundle: "manage", Target: "role:policy"},
		{ID: "a-secure", Bundle: "agents", Target: "team:secure"},
		{ID: "a-locker", Bundle: "locks", Target: "role:locker"},
		{ID: "a-readers", Bundle: "reader", Target: "team:readers"},
		{ID: "a-boss", Bundle: "reader", Target: "bundle-mgr"},
		{ID: "a-renamed", Bundle: "locks", Target: "locker-name"},
	} {
		_, err := e.store.CreateBundleAssignment(ctx, &a, domain.BundleGuard{})
		must(err)
	}
	e.importPolicy(`{
	  "groups": {"agent-operations": ["agent-infrastructure-antigravity"], "mixed": ["plain", "bundle-mgr"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "policy:read", "agent:manage", "team:manage", "role:write"]},
	    {"team": "*", "principals": ["rule-mgr"], "capabilities": ["policy:manage"]},
	    {"team": "self", "principals": ["self-locker"], "capabilities": ["role:lock"]},
	  ],
	}`)
	return e, teams
}

func ruleBody(team, principal string, caps ...string) map[string]any {
	return map[string]any{"team": team, "principals": []string{principal}, "capabilities": caps}
}

func TestDelegated_ProtectedCapabilities(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	for _, c := range []string{"agent:manage", "role:lock", "agent:wake", "profile:resolve", "history:purge", "device:use", "policy:admin", "policy:manage"} {
		for _, team := range []string{"*", "self", "team-a"} {
			e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops, ruleBody(team, "plain", c))
		}
		// Revoking one needs policy:admin as well.
		var r policyRuleResponse
		_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, ruleBody("self", "plain", c)), &r)
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "plain", "task:read"))
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+r.ID, root, nil)
	}
	for team, want := range map[string]int{"*": 403, "**": 403, "?*": 403, "self": 201, "team-a": 201} {
		e.expect(want, http.MethodPost, "/v1/policy/rules", ops, ruleBody(team, "plain", "role:write"))
	}
	for _, c := range []string{"role:read", "memory:write", "task:write", "agent:configure", "team:manage", "policy:read"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops, ruleBody("*", "plain", c))
	}
}

func TestDelegated_ProtectedBundles(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	body := func(name, perm, team string) map[string]any {
		g := map[string]any{"permission": perm}
		if team != "" {
			g["scope"] = map[string]string{"team": team}
		}
		return map[string]any{"name": name, "grants": []map[string]any{g}}
	}
	for _, c := range []struct {
		perm, team string
		want       int
	}{
		{"hive:agent:manage", "", 403},
		{"hive:agent:manage", "team:other", 403},
		{"hive:role:lock", "self", 403},
		{"hive:history:purge", "", 403},
		{"flow:policy:manage", "", 403},
		{"hive:role:write", "", 403},
		{"hive:role:write", "*", 403},
		{"hive:role:write", "team:*", 403},
		{"hive:role:write", "self", 201},
		{"hive:role:write", "team:other", 201},
	} {
		name := strings.Trim(strings.NewReplacer(":", "-", "*", "all").Replace(c.perm+"-"+c.team), "-")
		e.expect(c.want, http.MethodPost, "/v1/policy/bundles", ops, body(name, c.perm, c.team))
		if c.want == 403 {
			e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", root, body(name, c.perm, c.team))
			e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/"+name, ops, body(name, "*:*:read", ""))
			e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/bundles/"+name, ops, nil)
		}
	}

	// policy:admin may limit an operational bundle to a team, and it works.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", root, map[string]any{
		"id": "scoped", "bundle": "hive-agent-manage", "principals": []string{"plain"}, "scope": map[string]string{"team": "team:other"}})
	authz := NewAuthzServiceWithOptions(e.store, AuthzOptions{Provider: e.prov})
	if err := authz.AuthorizeREST(agentCtx("plain"), "agent:manage", "tm-other"); err != nil {
		t.Errorf("scoped agent:manage: %v", err)
	}
	if authz.AuthorizeREST(agentCtx("plain"), "agent:manage", e.teamA.ID) == nil {
		t.Error("scoped agent:manage applies on another team")
	}
	// Policy administration stays unscoped.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/assignments", root, map[string]any{
		"bundle": "manage", "principals": []string{"plain"}, "scope": map[string]string{"team": "self"}})
}

func TestDelegated_CannotTouchAdmins(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	admins := []string{e.opsName, "rule-mgr", "root-admin", "bundle-admin", "bundle-mgr", "agent:bundle-mgr"}
	covering := append([]string{"*", "agent:*", "user:*", "bundle-*", "rule-*", "agent-infra*", "group:agent-operations", "group:mixed"}, admins...)
	for _, p := range covering {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops, ruleBody("self", p, "task:read"))
		var r policyRuleResponse
		_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, ruleBody("self", p, "task:read")), &r)
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "plain", "task:read"))
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+r.ID, root, nil)
	}
	var r policyRuleResponse
	_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops, ruleBody("self", "plain", "task:read")), &r)
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "*", "task:read"))
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)

	// Groups.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "workers", "members": []string{"plain"}})
	for _, p := range admins {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups/workers/members", ops, map[string]any{"principal": p})
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "sneaky", "members": []string{p}})
	}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/groups/mixed", ops, map[string]any{"description": "x"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups/mixed/members", ops, map[string]any{"principal": "nobody"})
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/mixed/members/plain", ops, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/mixed", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/workers", ops, nil)

	// Central assignments of an ordinary bundle.
	assign := func(target string) map[string]any {
		return map[string]any{"bundle": "reader", "principals": []string{target}}
	}
	for _, target := range []string{e.opsName, "agent-infra", "bundle-admin", "bundle-mgr-name", "rule-mgr", "team:team-a", "team:mgrs", "role:policy"} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/assignments", ops, assign(target))
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/assignments/a-readers", ops, assign(target))
	}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/assignments/a-boss", ops, assign("plain"))
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/assignments/a-boss", ops, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/assignments/a-secure", ops, nil)
	e.expect(http.StatusOK, http.MethodPut, "/v1/policy/assignments/a-readers", ops, assign("team:other"))
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/a-readers", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/a-boss", root, nil)

	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/bundles/rollback", ops, map[string]any{"revision": 1})
}

// An ordinary bundle that applies to an admin, through any kind of target, is
// for policy:admin to change, and can_replace says so.
func TestDelegated_BundleAssignedToAdmin(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	body := map[string]any{"name": "reader", "grants": []map[string]any{{"permission": "*:*:read"}}}
	canReplace := func(tok string) []bool {
		t.Helper()
		type item struct {
			Name       string `json:"name"`
			CanReplace bool   `json:"can_replace"`
		}
		var out []bool
		for _, path := range []string{"/v1/policy/bundles", "/v1/policy/shared/bundles"} {
			var list struct {
				Bundles []item `json:"bundles"`
			}
			if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, path, tok, nil), &list); err != nil {
				t.Fatal(err)
			}
			for _, b := range list.Bundles {
				if b.Name == "reader" {
					out = append(out, b.CanReplace)
				}
			}
		}
		var one item
		if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/reader", tok, nil), &one); err != nil {
			t.Fatal(err)
		}
		return append(out, one.CanReplace)
	}
	check := func(tok string, want bool) {
		t.Helper()
		if got := canReplace(tok); !slices.Equal(got, []bool{want, want, want}) {
			t.Errorf("%s can_replace (list, shared, get) = %v, want all %v", tok, got, want)
		}
		code := http.StatusForbidden
		if want {
			code = http.StatusOK
		}
		e.expect(code, http.MethodPut, "/v1/policy/bundles/reader", tok, body)
	}
	check(ops, false) // a-boss names bundle-mgr
	check(root, true)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/a-boss", root, nil)
	check(ops, true)
	for _, target := range []string{"team:mgrs", "role:policy", "bundle-admin"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", root,
			map[string]any{"id": "tmp", "bundle": "reader", "principals": []string{target}})
		check(ops, false)
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/tmp", root, nil)
	}
	check(ops, true)
}

// Without policy:admin, nobody can take a protected capability away by
// removing members or roles, or by deleting the team, role or agent.
func TestDelegated_RemovalsAndDeletes(t *testing.T) {
	e, teams := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	ctx := context.Background()
	roles := func(ids ...string) map[string]any {
		out := []map[string]any{}
		for i, id := range ids {
			out = append(out, map[string]any{"role_id": id, "priority": i})
		}
		return map[string]any{"roles": out}
	}
	// Roles.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", root, roles("rl-writer", "rl-locker"))
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-writer"))
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-locker"))
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", root, roles())
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/roles/rl-locker", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/roles/rl-writer", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/roles/rl-locker", root, nil)

	// Teams.
	secure := "/v1/teams/" + teams["secure"].ID
	member := map[string]any{"kind": "agent", "principal": "plain"}
	e.expect(http.StatusOK, http.MethodPut, secure+"/members", root, member)
	e.expect(http.StatusForbidden, http.MethodDelete, secure+"/members/agent/plain", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, secure+"/members/agent/plain", root, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, secure, ops, nil) // no members left

	// Primary team.
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "guarded", Name: "guarded", TeamID: teams["secure"].ID}); err != nil {
		t.Fatal(err)
	}
	move := map[string]any{"name": "guarded", "team_id": teams["other"].ID}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/guarded", ops, move)
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/guarded", root, move)
	e.expect(http.StatusNoContent, http.MethodDelete, secure, root, nil)

	// Agent records of admins.
	for _, id := range []string{"bundle-mgr", "bundle-admin"} {
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/agents/"+id, ops, nil)
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/"+id, root, nil)
	}
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/plain", ops, nil)
}

func TestDelegated_RolesAndTeams(t *testing.T) {
	e, teams := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	roles := func(ids ...string) map[string]any {
		out := []map[string]any{}
		for i, id := range ids {
			out = append(out, map[string]any{"role_id": id, "priority": i})
		}
		return map[string]any{"roles": out}
	}
	// Roles.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-writer"))
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-writer", "rl-locker"))
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-policy"))
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/bundle-mgr/roles", ops, roles())
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/bundle-admin/roles", ops, roles("rl-writer"))
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/bundle-mgr/roles", ops, roles("rl-policy")) // unchanged
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", root, roles("rl-writer", "rl-locker"))
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-writer", "rl-locker")) // unchanged
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", root, roles("rl-writer"))
	// A role can't take over a privileged name either.
	e.expect(http.StatusOK, http.MethodPut, "/v1/roles/rl-locker", root, map[string]any{"name": "old-locker", "parent_id": ""})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/roles/rl-writer", ops, map[string]any{"name": "locker", "parent_id": ""})
	e.expect(http.StatusOK, http.MethodPut, "/v1/roles/rl-writer", ops, map[string]any{"name": "scribe", "parent_id": ""})

	// Explicit team members.
	member := func(kind, principal string) map[string]any {
		return map[string]any{"kind": kind, "principal": principal, "username": principal}
	}
	for team, want := range map[string]int{"secure": 403, "readers": 200} {
		path := "/v1/teams/" + teams[team].ID + "/members"
		e.expect(want, http.MethodPut, path, ops, member("agent", "plain"))
		e.expect(want, http.MethodPut, path, ops, member("user", "sub-human"))
		e.expect(http.StatusForbidden, http.MethodPut, path, ops, member("agent", "bundle-mgr"))
	}
	readers := "/v1/teams/" + teams["readers"].ID
	e.expect(http.StatusOK, http.MethodPut, readers+"/members", root, member("agent", "bundle-mgr"))
	e.expect(http.StatusOK, http.MethodPut, readers+"/members", ops, member("agent", "bundle-mgr")) // unchanged
	e.expect(http.StatusForbidden, http.MethodDelete, readers+"/members/agent/bundle-mgr", ops, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, readers, ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, readers+"/members/agent/plain", ops, nil)

	// Primary teams and names.
	agent := func(id, name, team string) map[string]any {
		return map[string]any{"id": id, "name": name, "team_id": teams[team].ID}
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, agent("new-1", "new-1", "secure"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, agent("new-1", "locker-name", "other"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, agent("locker-name", "new-1", "other"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", ops, agent("new-1", "new-1", "other"))
	put := func(want int, tok, id, name, team string) {
		t.Helper()
		b := agent(id, name, team)
		delete(b, "id")
		e.expect(want, http.MethodPut, "/v1/agents/"+id, tok, b)
	}
	put(http.StatusForbidden, ops, "plain", "plain-name", "secure")
	put(http.StatusForbidden, ops, "plain", "locker-name", "team-a")
	put(http.StatusForbidden, ops, "bundle-mgr", "bundle-mgr-name", "other")
	put(http.StatusForbidden, ops, "self-locker", "self-locker-name", "other")
	put(http.StatusOK, ops, "bundle-mgr", "bundle-mgr-name", "mgrs") // unchanged
	put(http.StatusOK, ops, "plain", "plainer", "other")
	put(http.StatusOK, root, "plain", "plainer", "secure")
}

func TestDelegated_APIKeys(t *testing.T) {
	e, teams := newDelegatedEnv(t)
	ctx := context.Background()
	const ops, root = "ops-tok", "root-tok"
	for id, team := range map[string]string{"fresh": "other", "fresh-2": "other", "teamed": "readers", "roled": "other", "ruled": "other", "grouped": "other"} {
		if err := e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: teams[team].ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.SetAgentRoles(ctx, "roled", []domain.AgentRole{{AgentID: "roled", RoleID: "rl-locker"}}); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops, ruleBody("self", "ruled", "task:read"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "idle", "members": []string{"grouped"}})

	for _, p := range []string{"teamed", "roled", "ruled", "grouped", "bundle-mgr", e.opsName, "unregistered"} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, keyFor(p, "task:read"))
	}
	for _, scope := range []string{"agent:manage", "role:lock", "role:write", "history:purge", "policy:manage"} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, keyFor("fresh", scope))
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, keyFor("fresh"))

	var key createAPIKeyResponse
	_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", ops, keyFor("fresh", "task:read")), &key)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, keyFor("fresh", "task:read"))
	// The caller may still see and revoke it, but a revoked key counts.
	e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys?principal=fresh", ops, nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys/"+key.ID, ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/api-keys/"+key.ID, ops, nil)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, keyFor("fresh", "task:read"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", root, keyFor("fresh", "task:read"))

	// An agent:manage caller may revoke keys of agents with rights, but not
	// those of admins.
	for id, want := range map[string]int{"ruled": 204, "bundle-mgr": 403} {
		_, prefix, hash, err := hiveauth.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-" + id, Name: id, Principal: id, KeyPrefix: prefix, KeyHash: hash, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		e.expect(want, http.MethodDelete, "/v1/api-keys/ak-"+id, ops, nil)
	}
}

// Without policy:admin, keys with a protected scope can't be read, listed or
// revoked, whoever they belong to.
func TestDelegated_ProtectedScopeKeys(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	for scope, visible := range map[string]bool{
		"agent:manage": false, "agent:wake": false, "role:lock": false, "profile:resolve": false,
		"history:purge": false, "device:use": false, "role:write": false, "policy:manage": false,
		"task:read": true, "role:read": true,
	} {
		var key createAPIKeyResponse
		if err := json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", root, keyFor("plain", "memory:read", scope)), &key); err != nil {
			t.Fatal(err)
		}
		for _, query := range []string{"", "?principal=plain"} {
			for tok, want := range map[string]bool{ops: visible, root: true} {
				if got := strings.Contains(string(e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys"+query, tok, nil)), key.ID); got != want {
					t.Errorf("%s: %s lists the key (%q) = %v, want %v", scope, tok, query, got, want)
				}
			}
		}
		get, del := http.StatusForbidden, http.StatusForbidden
		if visible {
			get, del = http.StatusOK, http.StatusNoContent
		}
		e.expect(get, http.MethodGet, "/v1/api-keys/"+key.ID, ops, nil)
		e.expect(del, http.MethodDelete, "/v1/api-keys/"+key.ID, ops, nil)
		if !visible {
			e.expect(http.StatusNoContent, http.MethodDelete, "/v1/api-keys/"+key.ID, root, nil)
		}
	}
}
