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
	"github.com/Work-Fort/Hive/internal/policy"
)

// newDelegatedEnv has the delegated admin "ops-tok" (every routine right plus
// policy:manage and agent:manage) and bundles assigned so that:
//   - bundle-admin is a super-admin only through a bundle, and bundle-mgr holds
//     policy:manage through the role "policy";
//   - team "secure", role "locker" and the name "locker-name" carry policy:admin;
//   - team "readers" carries an ordinary bundle.
//
// "agents-tok" holds agent:manage and team:manage without policy:manage.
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
	e.tokens["agents-tok"] = hiveauth.Identity{Subject: "sub-agents", Username: "agents-only", AuthMethod: hiveauth.AuthMethodOIDC}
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
		"reader": {Permission: "*:*:read"},
	} {
		_, err := e.store.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: []domain.BundleGrant{grant}}, domain.BundleGuard{})
		must(err)
	}
	for _, a := range []domain.BundleAssignment{
		{ID: "a-admin", Bundle: "admin", Target: "bundle-admin"},
		{ID: "a-manage", Bundle: "manage", Target: "role:policy"},
		{ID: "a-secure", Bundle: "admin", Target: "team:secure"},
		{ID: "a-locker", Bundle: "admin", Target: "role:locker"},
		{ID: "a-readers", Bundle: "reader", Target: "team:readers"},
		{ID: "a-boss", Bundle: "reader", Target: "bundle-mgr"},
		{ID: "a-renamed", Bundle: "admin", Target: "locker-name"},
	} {
		_, err := e.store.CreateBundleAssignment(ctx, &a, domain.BundleGuard{})
		must(err)
	}
	e.importPolicy(`{
	  "groups": {"agent-operations": ["agent-infrastructure-antigravity"], "mixed": ["plain", "bundle-admin"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "policy:read", "agent:manage", "team:manage", "role:write"]},
	    {"team": "*", "principals": ["rule-mgr"], "capabilities": ["policy:manage"]},
	    {"team": "*", "principals": ["agents-only"], "capabilities": ["agent:manage", "team:manage"]},
	    {"team": "self", "principals": ["self-locker"], "capabilities": ["policy:admin"]},
	  ],
	}`)
	return e, teams
}

func ruleBody(team, principal string, caps ...string) map[string]any {
	return map[string]any{"team": team, "principals": []string{principal}, "capabilities": caps}
}

// policy:manage may grant, change and revoke every capability to everyone,
// except policy:admin and "*".
func TestDelegated_ProtectedCapabilities(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	for _, c := range []string{"policy:admin", "hive:policy:admin", "*"} {
		for _, team := range []string{"*", "self", "team-a"} {
			e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops, ruleBody(team, "plain", c, "task:read"))
		}
		// Revoking one needs policy:admin as well.
		var r policyRuleResponse
		_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, ruleBody("self", "plain", c)), &r)
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "plain", "task:read"))
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "other", c))
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+r.ID, root, nil)
	}
	for c := range policy.KnownCapabilities {
		if c == "policy:admin" {
			continue
		}
		var r policyRuleResponse
		_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops, ruleBody("*", "plain", c)), &r)
		e.expect(http.StatusOK, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "plain", c))
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("self", "plain", c, "policy:admin"))
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)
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
		{"hive:policy:admin", "", 403},
		{"*:policy:admin", "", 403},
		{"flow:policy:super_admin", "", 403},
		{"allot:policy:admin", "", 403},
		{"flow:policy:admin", "", 201},
		{"combine:policy:admin", "", 201},
		{"hive:policy:manage", "", 201},
		{"*:policy:manage", "", 201},
		{"combine:policy:manage", "", 201},
		{"combine:repo:forge_admin", "", 201},
		{"combine:agent-key:manage", "", 201},
		{"hive:directory:read", "", 201},
		{"hive:agent:manage", "", 201},
		{"hive:agent:manage", "team:other", 201},
		{"hive:role:lock", "self", 201},
		{"hive:history:purge", "", 201},
		{"hive:role:write", "", 201},
		{"hive:role:write", "team:*", 201},
	} {
		name := strings.Trim(strings.NewReplacer(":", "-", "*", "all").Replace("t-"+c.perm+"-"+c.team), "-")
		assignment := map[string]any{"id": name, "bundle": name, "principals": []string{"team:secure"}}
		e.expect(c.want, http.MethodPost, "/v1/policy/bundles", ops, body(name, c.perm, c.team))
		if c.want == 403 {
			e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", root, body(name, c.perm, c.team))
			e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/"+name, ops, body(name, "*:*:read", ""))
			e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/bundles/"+name, ops, nil)
			e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/assignments", ops, assignment)
			e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", root, assignment)
			e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/assignments/"+name, ops, nil)
			continue
		}
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", ops, assignment)
		e.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/"+name, ops, body(name, "*:*:read", ""))
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/"+name, ops, body(name, "hive:policy:admin", ""))
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/"+name, ops, nil)
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/bundles/"+name, ops, nil)
	}

	// An operational bundle may be limited to a team, and it works.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", ops, body("agents", "hive:agent:manage", ""))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", ops, map[string]any{
		"id": "scoped", "bundle": "agents", "principals": []string{"plain"}, "scope": map[string]string{"team": "team:other"}})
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

// policy:manage may change ordinary rules, groups and assignments, also when
// they apply to a super-admin, but no protected group.
func TestDelegated_ManagesWhatAppliesToAdmins(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	principals := []string{e.opsName, "rule-mgr", "root-admin", "bundle-admin", "agent:bundle-admin", "bundle-mgr"}
	for _, p := range append([]string{"*", "agent:*", "user:*", "bundle-*", "group:admin", "group:agent-operations", "group:mixed"}, principals...) {
		var r policyRuleResponse
		_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops, ruleBody("self", p, "task:read")), &r)
		e.expect(http.StatusOK, http.MethodPut, "/v1/policy/rules/"+r.ID, ops, ruleBody("*", p, "agent:manage"))
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)
	}

	// Groups.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "workers", "members": []string{"plain", "root-admin"}})
	for _, group := range []string{"workers", "mixed", "agent-operations"} {
		for _, p := range principals {
			e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/"+group+"/members", ops, map[string]any{"principal": p})
		}
		e.expect(http.StatusOK, http.MethodPut, "/v1/policy/groups/"+group, ops, map[string]any{"description": "x"})
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/"+group+"/members/root-admin", ops, nil)
	}
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/workers", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/mixed", ops, nil)

	// Protected groups: named admin, given policy:admin by a rule, or flagged.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, ruleBody("*", "group:roots", "policy:admin"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", root, map[string]any{"name": "flagged", "protected": true})
	for _, group := range []string{"admin", "roots", "flagged"} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": group, "members": []string{"plain"}})
		if group == "roots" {
			e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", root, map[string]any{"name": group})
		}
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups/"+group+"/members", ops, map[string]any{"principal": "plain"})
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/"+group+"/members/plain", ops, nil)
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/groups/"+group, ops, map[string]any{"protected": false})
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/"+group, ops, nil)
	}

	// Central assignments of an ordinary bundle.
	assign := func(target string) map[string]any {
		return map[string]any{"id": "tmp", "bundle": "reader", "principals": []string{target}}
	}
	for _, target := range []string{e.opsName, "bundle-admin", "bundle-mgr-name", "rule-mgr", "team:team-a", "team:secure", "role:policy", "role:locker"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", ops, assign(target))
		e.expect(http.StatusOK, http.MethodPut, "/v1/policy/assignments/tmp", ops, map[string]any{"bundle": "manage", "principals": []string{target}})
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/assignments/tmp", ops, map[string]any{"bundle": "admin", "principals": []string{target}})
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/tmp", ops, nil)
	}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/assignments/a-secure", ops, map[string]any{"bundle": "reader", "principals": []string{"team:other"}})
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/assignments/a-secure", ops, nil)
}

// An ordinary bundle that applies to a super-admin, through any kind of
// target, is for policy:manage to change, and can_replace says so.
func TestDelegated_BundleAssignedToAdmin(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	for _, target := range []string{"team:team-a", "role:policy", "bundle-admin"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", root, map[string]any{"bundle": "reader", "principals": []string{target}})
	}
	type item struct {
		Name       string `json:"name"`
		CanReplace bool   `json:"can_replace"`
	}
	for bundle, may := range map[string]map[string]bool{
		"reader": {ops: true, root: true},
		"manage": {ops: true, root: true},
		"admin":  {ops: false, root: true},
	} {
		for tok, want := range may {
			for _, path := range []string{"/v1/policy/bundles", "/v1/policy/shared/bundles"} {
				var list struct {
					Bundles []item `json:"bundles"`
				}
				if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, path, tok, nil), &list); err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(list.Bundles, item{bundle, want}) {
					t.Errorf("%s as %s: %v, want %s can_replace = %v", path, tok, list.Bundles, bundle, want)
				}
			}
			var one item
			if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/"+bundle, tok, nil), &one); err != nil || one.CanReplace != want {
				t.Errorf("get %s as %s: %+v, %v", bundle, tok, one, err)
			}
			code := http.StatusForbidden
			if want {
				code = http.StatusOK
			}
			e.expect(code, http.MethodPut, "/v1/policy/bundles/"+bundle, tok, map[string]any{
				"name": bundle, "label": "x", "grants": []map[string]any{{"permission": "hive:policy:" + map[string]string{"reader": "read", "manage": "manage", "admin": "admin"}[bundle]}}})
		}
	}
}

// A policy:manage caller may import everything but changes of super-admins.
func TestDelegated_Import(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e, _ := newDelegatedEnvOn(t, store)
		const ops = "ops-tok"
		// The policy of newDelegatedEnvOn without its ordinary rules.
		const admins = `{"team": "*", "principals": ["group:admin"], "capabilities": ["*"]}, {"team": "self", "principals": ["self-locker"], "capabilities": ["policy:admin"]}`
		const self = `{"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "history:purge"]}`
		const groups = `"groups": {"agent-operations": ["agent-infrastructure-antigravity"]}`
		run := func(want int, tok, doc string, replace, dryRun bool) policyImportResponse {
			t.Helper()
			var out policyImportResponse
			_ = json.Unmarshal(e.expect(want, http.MethodPost, "/v1/policy/import", tok, map[string]any{"document": doc, "replace": replace, "dry_run": dryRun}), &out)
			return out
		}
		run(http.StatusForbidden, "agents-tok", `{}`, false, false)
		run(http.StatusForbidden, "reader-tok", `{}`, false, true)

		before := guardedRecords(t, store)
		for name, c := range map[string]struct {
			doc     string
			replace bool
		}{
			"adds a policy:admin rule": {`{"hive": [{"team": "*", "principals": ["agent-infrastructure-antigravity"], "capabilities": ["policy:admin"]}]}`, false},
			"adds a * rule":            {`{"hive": [{"team": "team-a", "principals": ["plain"], "capabilities": ["*"]}]}`, false},
			"joins the admin group":    {`{"groups": {"admin": ["plain"]}}`, false},
			"drops the admin rules":    {`{` + groups + `, "hive": [` + self + `]}`, true},
		} {
			for _, dryRun := range []bool{true, false} {
				run(http.StatusForbidden, ops, c.doc, c.replace, dryRun)
			}
			if after := guardedRecords(t, store); after != before {
				t.Errorf("%s: the refused import changed\n%s\nto\n%s", name, before, after)
			}
		}

		merge := `{"groups": {"mixed": ["root-admin"], "crew": ["plain"]}, "hive": [{"team": "*", "principals": ["agent:*"], "capabilities": ["agent:manage", "policy:manage"]}]}`
		if out := run(http.StatusOK, ops, merge, false, true); out.Applied {
			t.Error("a dry run was applied")
		}
		if after := guardedRecords(t, store); after != before {
			t.Error("a dry run changed the policy")
		}
		merged := run(http.StatusOK, ops, merge, false, false)
		if g, err := store.GetPolicyGroup(context.Background(), "crew"); err != nil || !merged.Applied || g.Protected {
			t.Errorf("merge = %+v, crew = %+v, %v", merged, g, err)
		}
		// A replace import that keeps the super-admins may drop all the rest.
		replaced := run(http.StatusOK, ops, `{"groups": {"admin": [], "agent-operations": ["agent-infrastructure-antigravity"]}, "hive": [`+admins+`, `+self+`]}`, true, false)
		if !replaced.Applied || replaced.Rules != 3 || replaced.Revision <= merged.Revision {
			t.Errorf("replace = %+v", replaced)
		}
		e.expect(http.StatusNotFound, http.MethodGet, "/v1/policy/groups/crew", ops, nil)
		// Applied at once: agents-only lost team:manage with its rule, and
		// policy:manage alone still gives it to ops.
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/teams", "agents-tok", map[string]any{"name": "nope"})
		e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", ops, map[string]any{"name": "yes"})
	})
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
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-locker")) // an admin now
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

	// Agent records of super-admins.
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/agents/bundle-admin", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/bundle-admin", root, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/bundle-mgr", ops, nil)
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
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/plain/roles", ops, roles("rl-policy"))
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/bundle-mgr/roles", ops, roles())
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/bundle-admin/roles", ops, roles("rl-writer"))
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/bundle-mgr/roles", ops, roles("rl-policy"))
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
		e.expect(want, http.MethodPut, path, ops, member("agent", "bundle-mgr"))
		e.expect(http.StatusForbidden, http.MethodPut, path, ops, member("agent", "bundle-admin"))
	}
	readers := "/v1/teams/" + teams["readers"].ID
	e.expect(http.StatusOK, http.MethodPut, readers+"/members", root, member("agent", "bundle-admin"))
	e.expect(http.StatusOK, http.MethodPut, readers+"/members", ops, member("agent", "bundle-admin")) // unchanged
	e.expect(http.StatusForbidden, http.MethodDelete, readers+"/members/agent/bundle-admin", ops, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, readers, ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, readers+"/members/agent/plain", ops, nil)

	// Primary teams and names.
	agent := func(id, name, team string) map[string]any {
		return map[string]any{"id": id, "name": name, "team_id": teams[team].ID}
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, agent("new-1", "new-1", "secure"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, agent("new-1", "locker-name", "other"))
	// A name that the policy uses is for policy:manage only; an admin's for nobody.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, agent("locker-name", "new-1", "other"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", "agents-tok", agent("rule-mgr", "rule-mgr", "other"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", ops, agent("rule-mgr", "rule-mgr", "other"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", ops, agent("new-1", "new-1", "other"))
	put := func(want int, tok, id, name, team string) {
		t.Helper()
		b := agent(id, name, team)
		delete(b, "id")
		e.expect(want, http.MethodPut, "/v1/agents/"+id, tok, b)
	}
	put(http.StatusForbidden, ops, "plain", "plain-name", "secure")
	put(http.StatusForbidden, ops, "plain", "locker-name", "team-a")
	put(http.StatusForbidden, ops, "bundle-admin", "bundle-admin-name", "other")
	put(http.StatusForbidden, ops, "self-locker", "self-locker-name", "other")
	put(http.StatusOK, ops, "bundle-admin", "bundle-admin-name", "team-a") // unchanged
	put(http.StatusOK, ops, "bundle-mgr", "bundle-mgr-name", "other")
	put(http.StatusOK, ops, "plain", "plainer", "other")
	put(http.StatusOK, root, "plain", "plainer", "secure")
}

// With only agent:manage, a caller may issue the first key of an agent without
// any rights.
func TestDelegated_APIKeys(t *testing.T) {
	e, teams := newDelegatedEnv(t)
	ctx := context.Background()
	const agents, root = "agents-tok", "root-tok"
	for id, team := range map[string]string{"fresh": "other", "teamed": "readers", "roled": "other", "ruled": "other", "grouped": "other"} {
		must(t, e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: teams[team].ID}))
	}
	must(t, e.store.SetAgentRoles(ctx, "roled", []domain.AgentRole{{AgentID: "roled", RoleID: "rl-policy"}}))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, ruleBody("self", "ruled", "task:read"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", root, map[string]any{"name": "idle", "members": []string{"grouped"}})

	for _, p := range []string{"teamed", "roled", "ruled", "grouped", "bundle-mgr", "bundle-admin", "root-admin", e.opsName, "unregistered"} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", agents, keyFor(p, "task:read"))
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", agents, keyFor("fresh", "policy:admin"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", agents, keyFor("fresh"))

	var key createAPIKeyResponse
	_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", agents, keyFor("fresh", "task:read")), &key)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", agents, keyFor("fresh", "task:read"))
	// The caller may still see and revoke it, but a revoked key counts.
	e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys?principal=fresh", agents, nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys/"+key.ID, agents, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/api-keys/"+key.ID, agents, nil)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", agents, keyFor("fresh", "task:read"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "ops-tok", keyFor("fresh", "task:read"))

	// It may revoke keys of agents with rights, but not those of super-admins.
	for id, want := range map[string]int{"ruled": 204, "bundle-mgr": 204, "bundle-admin": 403} {
		must(t, e.store.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-" + id, Name: id, Principal: id, KeyPrefix: "p", KeyHash: "h-" + id, CreatedAt: time.Now()}))
		e.expect(want, http.MethodDelete, "/v1/api-keys/ak-"+id, agents, nil)
	}
}

// policy:manage manages every key but those of super-admins and people, and
// those with the scope policy:admin. It needs no agent:manage.
func TestDelegated_ManagerAPIKeys(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	ctx := context.Background()
	const mgr, root = "mgr-tok", "root-tok"
	e.tokens[mgr] = hiveauth.Identity{Subject: "rule-mgr", Username: "rule-mgr", AuthMethod: "mtls"}
	// Seen once, so Hive knows carol, an admin only through token groups, and rita.
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams", "carol-tok", nil)
	e.do(http.MethodGet, "/v1/teams", "reader-tok", nil)

	for _, p := range []string{"plain", "bundle-mgr", e.opsName, "rule-mgr", "unregistered"} {
		for _, scopes := range [][]string{nil, {"task:read"}, {"policy:manage", "agent:manage", "role:write"}} {
			var key createAPIKeyResponse
			_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", mgr, keyFor(p, scopes...)), &key)
			e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys/"+key.ID, mgr, nil)
			for _, query := range []string{"", "?principal=" + p} {
				if out := e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys"+query, mgr, nil); !strings.Contains(string(out), key.ID) {
					t.Errorf("%s: %q doesn't list the key", p, query)
				}
			}
			e.expect(http.StatusNoContent, http.MethodDelete, "/v1/api-keys/"+key.ID, mgr, nil)
		}
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", mgr, keyFor(p, "task:read", "policy:admin"))
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", mgr, keyFor(p, "hive:policy:admin"))
	}
	for _, p := range []string{"root-admin", "bundle-admin", "self-locker", "locker-name", "carol", "sub-carol", "rita", "sub-rita"} {
		must(t, e.store.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-" + p, Name: p, Principal: p, KeyPrefix: "p", KeyHash: "h-" + p, CreatedAt: time.Now()}))
		for _, scopes := range [][]string{nil, {"task:read"}} {
			e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", mgr, keyFor(p, scopes...))
		}
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys/ak-"+p, mgr, nil)
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys?principal="+p, mgr, nil)
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/api-keys/ak-"+p, mgr, nil)
		if out := e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys", mgr, nil); strings.Contains(string(out), "ak-"+p) {
			t.Errorf("the key of %s is listed", p)
		}
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/api-keys/ak-"+p, root, nil)
	}
	// policy:admin alone is enough for everything.
	e.tokens["padm"] = hiveauth.Identity{Subject: "sub-padm", Username: "padm", AuthMethod: hiveauth.AuthMethodOIDC}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, ruleBody("*", "padm", "policy:admin"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "padm", keyFor("root-admin", "policy:admin"))
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys", "reader-tok", nil)
}

// Without policy:admin, keys with a protected scope can't be read, listed or
// revoked, whoever they belong to.
func TestDelegated_ProtectedScopeKeys(t *testing.T) {
	e, _ := newDelegatedEnv(t)
	const ops, root = "ops-tok", "root-tok"
	for scope, visible := range map[string]bool{
		"policy:admin": false, "hive:policy:admin": false,
		"agent:manage": true, "role:write": true, "policy:manage": true, "task:read": true,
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
