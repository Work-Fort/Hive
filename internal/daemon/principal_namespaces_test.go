// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// importPolicy replaces the DB policy as the bootstrap admin.
func (e *dbPolicyEnv) importPolicy(doc string) {
	e.t.Helper()
	out := e.expect(http.StatusOK, http.MethodPost, "/v1/policy/import", "root-tok",
		map[string]any{"document": doc, "replace": true})
	var imp policyImportResponse
	_ = json.Unmarshal(out, &imp)
	if !imp.Applied {
		e.t.Fatalf("import = %+v", imp)
	}
}

func (e *dbPolicyEnv) newAgentBody(id string) map[string]any {
	return map[string]any{"id": id, "name": id, "team_id": e.teamA.ID}
}

// delegatedOpsDoc grants the ops agent the delegated (non-admin) tier.
const delegatedOpsDoc = `{
  "groups": {"agent-operations": ["agent-infrastructure-antigravity"]},
  "hive": [
    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "policy:read", "agent:manage", "team:manage"]},
  ],
}`

// An admin only through an OIDC group claim is protected once Hive has seen
// them authenticate: policy:manage may change ordinary rules and groups naming
// them, but can't register an agent with their sub or username, or mint them a
// key.
func TestPrincipalNamespaces_OIDCGroupOnlyAdminIsProtected(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	e.importPolicy(delegatedOpsDoc)
	ops := "ops-tok"

	// carol is admin only via her token's groups. She authenticates once.
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams", "carol-tok", nil)
	seen, err := e.store.ListOIDCPrincipals(ctx)
	if err != nil || len(seen) == 0 {
		t.Fatalf("observed principals = %+v, %v", seen, err)
	}

	// Rules naming carol, exactly, by sub, typed, or by a covering prefix.
	for _, p := range []string{"carol", "sub-carol", "user:carol", "ca*", "sub-*", "user:c*"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops,
			map[string]any{"team": "*", "principals": []string{p}, "capabilities": []string{"task:read"}})
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops,
			map[string]any{"team": "*", "principals": []string{p}, "capabilities": []string{"policy:admin"}})
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops,
		map[string]any{"team": "*", "principals": []string{"worker-*"}, "capabilities": []string{"task:read"}})

	// Existing rule naming carol.
	var rule policyRuleResponse
	_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "*", "principals": []string{"carol"}, "capabilities": []string{"task:read"}}), &rule)
	e.expect(http.StatusOK, http.MethodPut, "/v1/policy/rules/"+rule.ID, ops,
		map[string]any{"team": "*", "principals": []string{"nobody"}, "capabilities": []string{"task:read"}})
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+rule.ID, ops, nil)

	// Group membership.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", "root-tok",
		map[string]any{"name": "humans", "members": []string{"carol"}})
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/humans/members/carol", ops, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/humans", ops, nil)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "workers"})
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/workers/members", ops, map[string]any{"principal": "carol"})
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/workers/members", ops, map[string]any{"principal": "sub-carol"})
	// No joining her in the group that makes her an admin.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", ops,
		map[string]any{"name": "admin", "members": []string{"worker-1"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", ops,
		map[string]any{"name": "bots", "members": []string{"worker-1"}})

	// Agent registration with carol's sub or username.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, e.newAgentBody("carol"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, e.newAgentBody("sub-carol"))

	// API keys for carol, even if an agent row with her name exists.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": "carol", "scopes": []string{"task:read"}})
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "carol", Name: "carol", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": "carol", "scopes": []string{"task:read"}})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": "sub-carol", "scopes": []string{"task:read"}})

	// Positive control: a plain agent still gets a scoped key.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": e.agentA.ID, "scopes": []string{"task:read"}})
}

// A human who never authenticated but holds a direct, non-privileged rule
// cannot have their grants stolen by registering an agent with their name.
func TestPrincipalNamespaces_ReferencedNameCannotBeRegisteredAsAgent(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.importPolicy(`{
	  "groups": {"agent-operations": ["agent-infrastructure-antigravity"], "readers": ["frank"]},
	  "hive": [
	    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["agent:manage", "team:manage"]},
	    {"team": "*", "principals": ["erin"], "capabilities": ["memory:read", "team:read"]},
	    {"team": "*", "principals": ["group:readers"], "capabilities": ["team:read"]},
	  ],
	}`)
	ops := "ops-tok"
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, e.newAgentBody("erin"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, e.newAgentBody("frank"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", ops, e.newAgentBody("fresh-bot"))
	// A policy:admin may still register a referenced name on purpose.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", "root-tok", e.newAgentBody("erin"))
}

func TestPrincipalNamespaces_AgentIDsRejected(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.importPolicy(delegatedOpsDoc)
	// rita (OIDC) authenticates and becomes a known human.
	e.tokens["rita-reader"] = hiveauth.Identity{Subject: "sub-rita", Username: "rita", AuthMethod: "oidc"}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/teams", "rita-reader", nil)

	for _, id := range []string{"a*", "group:x", "user:x", "agent:x", "oidc:x"} {
		e.expect(http.StatusBadRequest, http.MethodPost, "/v1/agents", "root-tok", e.newAgentBody(id))
	}
	// Bootstrap admins and known humans: refused for everyone, admins too.
	for _, tok := range []string{"root-tok", "carol-tok", "ops-tok"} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", tok, e.newAgentBody("root-admin"))
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", tok, e.newAgentBody("rita"))
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", tok, e.newAgentBody("sub-rita"))
	}
}

// An OIDC caller never resolves as the agent row that shares its name: no
// team from it ("self" rules), no team membership, no agent-only access.
func TestPrincipalNamespaces_OIDCCallerIsNotSameNamedAgent(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	// A legacy agent row named like the human rita, on team-a.
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "rita", Name: "rita", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	e.importPolicy(`{"hive": [
	  {"team": "self", "principals": ["rita"], "capabilities": ["task:read"]},
	]}`)
	e.tokens["rita-mtls"] = hiveauth.Identity{Subject: "rita", Username: "rita", AuthMethod: "mtls"}

	tasks := "/v1/teams/" + e.teamA.ID + "/tasks"
	e.expect(http.StatusOK, http.MethodGet, tasks, "rita-mtls", nil)
	e.expect(http.StatusForbidden, http.MethodGet, tasks, "reader-tok", nil)

	oidc := hiveauth.ContextWithIdentity(ctx, e.tokens["reader-tok"])
	mtls := hiveauth.ContextWithIdentity(ctx, e.tokens["rita-mtls"])
	if err := e.authz.AuthorizeTeamMemoryRead(oidc, e.teamA.ID); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Errorf("OIDC rita team memory read = %v, want denied", err)
	}
	if err := e.authz.AuthorizeTeamMemoryRead(mtls, e.teamA.ID); err != nil {
		t.Errorf("agent rita team memory read = %v", err)
	}
	if err := e.authz.AuthorizeOrgMemoryRead(oidc); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Errorf("OIDC rita org memory read = %v, want denied", err)
	}
	if err := e.authz.AuthorizeOrgMemoryRead(mtls); err != nil {
		t.Errorf("agent rita org memory read = %v", err)
	}
	_, _, _, _, team, err := e.authz.resolveCaller(oidc, "rita")
	if err != nil || team != "" {
		t.Errorf("OIDC resolveCaller team = %q, %v; want none", team, err)
	}

	// The package-level callerAgent helper and everything built on it.
	if a := callerAgent(oidc, e.store); a != nil {
		t.Errorf("OIDC callerAgent = %+v, want nil", a)
	}
	if a := callerAgent(mtls, e.store); a == nil || a.ID != "rita" {
		t.Errorf("agent callerAgent = %+v, want rita", a)
	}
	if err := authorizeAnyTeam(oidc, e.store, e.authz, "task:read"); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Errorf("OIDC rita authorizeAnyTeam = %v, want denied", err)
	}
	if err := authorizeAnyTeam(mtls, e.store, e.authz, "task:read"); err != nil {
		t.Errorf("agent rita authorizeAnyTeam = %v", err)
	}
	e.importPolicy(`{"hive": [
	  {"team": "self", "principals": ["rita"], "capabilities": ["task:read"]},
	  {"team": "*", "principals": ["rita"], "capabilities": ["agent:configure"]},
	]}`)
	led := &domain.Agent{ID: "rita-worker", Name: "rita-worker", TeamID: e.teamA.ID, LeadID: "rita"}
	if err := e.store.CreateAgent(ctx, led); err != nil {
		t.Fatal(err)
	}
	if err := authorizeConfigureAgent(oidc, e.store, e.authz, led); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Errorf("OIDC rita configure led agent = %v, want denied", err)
	}
	if err := authorizeConfigureAgent(mtls, e.store, e.authz, led); err != nil {
		t.Errorf("agent rita configure led agent = %v", err)
	}
	ritaAgent, err := e.store.GetAgent(ctx, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if err := refuseSelf(oidc, e.store, ritaAgent, "restart"); err != nil {
		t.Errorf("OIDC rita refuseSelf = %v, want nil (not the agent)", err)
	}
	if err := refuseSelf(mtls, e.store, ritaAgent, "restart"); err == nil {
		t.Error("agent rita refuseSelf = nil, want refused")
	}

	// An explicit user membership still counts for the OIDC caller.
	if err := e.store.UpsertTeamMember(ctx, &domain.TeamMember{
		TeamID: e.teamA.ID, Kind: domain.MemberKindUser, Principal: "sub-rita", Username: "rita",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.authz.AuthorizeTeamMemoryRead(oidc, e.teamA.ID); err != nil {
		t.Errorf("OIDC rita as user member = %v", err)
	}
}

// user: principals match only OIDC callers, agent: only mTLS and API key
// callers; bare principals match all of them as before.
func TestPrincipalNamespaces_TypedPrincipalsIsolateAuthMethods(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.importPolicy(`{"hive": [
	  {"team": "*", "principals": ["user:sam"], "capabilities": ["team:read"]},
	  {"team": "*", "principals": ["agent:bot"], "capabilities": ["team:read"]},
	  {"team": "*", "principals": ["both"], "capabilities": ["team:read"]},
	]}`)
	for _, name := range []string{"sam", "bot", "both"} {
		for _, m := range []string{"oidc", "mtls", "api_key"} {
			e.tokens[name+"-"+m] = hiveauth.Identity{Subject: name, Username: name, AuthMethod: m}
		}
	}
	for tok, want := range map[string]int{
		"sam-oidc": http.StatusOK, "sam-mtls": http.StatusForbidden, "sam-api_key": http.StatusForbidden,
		"bot-oidc": http.StatusForbidden, "bot-mtls": http.StatusOK, "bot-api_key": http.StatusOK,
		"both-oidc": http.StatusOK, "both-mtls": http.StatusOK, "both-api_key": http.StatusOK,
	} {
		e.expect(want, http.MethodGet, "/v1/teams", tok, nil)
	}

	eval := func(user, method string) bool {
		var dec policyEvaluateResponse
		_ = json.Unmarshal(e.expect(http.StatusOK, http.MethodPost, "/v1/policy/evaluate", "root-tok",
			map[string]any{"username": user, "auth_method": method, "capability": "team:read"}), &dec)
		return dec.Allowed
	}
	if !eval("sam", "oidc") || eval("sam", "mtls") || eval("sam", "") || !eval("bot", "api_key") || eval("bot", "oidc") || !eval("both", "") {
		t.Error("evaluate ignores auth_method")
	}
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/policy/evaluate", "root-tok",
		map[string]any{"username": "sam", "auth_method": "kerberos", "capability": "team:read"})
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "*", "principals": []string{"user:"}, "capabilities": []string{"task:read"}})
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/policy/groups", "root-tok",
		map[string]any{"name": "g", "members": []string{"agent:bo*"}})
}

type countingOIDCStore struct {
	domain.Store
	writes []domain.OIDCPrincipal
	fail   bool
}

func (c *countingOIDCStore) UpsertOIDCPrincipal(_ context.Context, p *domain.OIDCPrincipal) error {
	if c.fail {
		return errors.New("db down")
	}
	c.writes = append(c.writes, *p)
	return nil
}

func TestOIDCObserver_Throttles(t *testing.T) {
	st := &countingOIDCStore{}
	o := newOIDCObserver(st)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	o.now = func() time.Time { return now }
	ctx := context.Background()
	alice := hiveauth.Identity{Subject: "s1", Username: "alice", Groups: []string{"b", "a", "a"}, AuthMethod: "oidc"}

	o.Observe(ctx, alice)
	o.Observe(ctx, alice)
	if len(st.writes) != 1 || len(st.writes[0].Groups) != 2 || st.writes[0].Groups[0] != "a" {
		t.Fatalf("writes = %+v", st.writes)
	}
	// Same groups in another order: unchanged.
	o.Observe(ctx, hiveauth.Identity{Subject: "s1", Username: "alice", Groups: []string{"a", "b"}, AuthMethod: "oidc"})
	if len(st.writes) != 1 {
		t.Fatalf("reordered groups rewrote: %d", len(st.writes))
	}
	// Changed groups write immediately.
	o.Observe(ctx, hiveauth.Identity{Subject: "s1", Username: "alice", Groups: []string{"admin"}, AuthMethod: "oidc"})
	if len(st.writes) != 2 {
		t.Fatalf("changed groups not written: %d", len(st.writes))
	}
	// Unchanged after the interval: refreshed.
	now = now.Add(oidcObserveInterval)
	o.Observe(ctx, hiveauth.Identity{Subject: "s1", Username: "alice", Groups: []string{"admin"}, AuthMethod: "oidc"})
	if len(st.writes) != 3 {
		t.Fatalf("not refreshed after interval: %d", len(st.writes))
	}
	// Non-OIDC identities are ignored.
	o.Observe(ctx, hiveauth.Identity{Subject: "bot", Username: "bot", AuthMethod: "mtls"})
	if len(st.writes) != 3 {
		t.Fatalf("mtls identity recorded")
	}
	// Failed writes are retried on the next request.
	st.fail = true
	o.Observe(ctx, hiveauth.Identity{Subject: "s2", Username: "bob", AuthMethod: "oidc"})
	st.fail = false
	o.Observe(ctx, hiveauth.Identity{Subject: "s2", Username: "bob", AuthMethod: "oidc"})
	if len(st.writes) != 4 || st.writes[3].Subject != "s2" {
		t.Fatalf("failed write not retried: %+v", st.writes)
	}
}

// New agent IDs must fit Flow and Sharkfin hold targets ("agent:<id>").
func TestPrincipalNamespaces_AgentIDFormat(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.importPolicy(delegatedOpsDoc)
	for _, id := range []string{"has space", "a:b", "a/b", strings.Repeat("a", 129)} {
		body := e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/agents", "root-tok", e.newAgentBody(id))
		if !strings.Contains(string(body), "1 to 128 characters") {
			t.Errorf("%q: %s", id, body)
		}
	}
	for _, id := range []string{"agent-hive-claude.v2_x", strings.Repeat("a", 128)} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", "root-tok", e.newAgentBody(id))
	}
}
