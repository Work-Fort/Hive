// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

type dbPolicyEnv struct {
	t       *testing.T
	store   domain.Store
	prov    *policy.DBProvider
	srv     *http.Server
	authz   *AuthzService
	tokens  mapTokenValidator
	teamA   *domain.Team
	agentA  *domain.Agent
	opsName string
}

func newDBPolicyEnv(t *testing.T, bootstrap []string) *dbPolicyEnv {
	t.Helper()
	store, err := openTestStore(t)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return newDBPolicyEnvOn(t, store, bootstrap)
}

// newDBPolicyEnvOn is newDBPolicyEnv on an open, empty store.
func newDBPolicyEnvOn(t *testing.T, store domain.Store, bootstrap []string) *dbPolicyEnv {
	t.Helper()
	ctx := context.Background()

	teamA := &domain.Team{ID: NewID("tm"), Name: "team-a"}
	if err := store.CreateTeam(ctx, teamA); err != nil {
		t.Fatalf("create team: %v", err)
	}
	agentA := &domain.Agent{ID: "agent-alpha-claude", Name: "agent-alpha", TeamID: teamA.ID}
	if err := store.CreateAgent(ctx, agentA); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	ops := &domain.Agent{ID: "agent-infrastructure-antigravity", Name: "agent-infra", TeamID: teamA.ID}
	if err := store.CreateAgent(ctx, ops); err != nil {
		t.Fatalf("create ops agent: %v", err)
	}

	prov, err := policy.NewDBProvider(ctx, store, 0)
	if err != nil {
		t.Fatalf("NewDBProvider: %v", err)
	}
	t.Cleanup(prov.Close)

	tokens := mapTokenValidator{
		"root-tok":   {Subject: "sub-root", Username: "root-admin", AuthMethod: "oidc"},
		"ops-tok":    {Subject: ops.ID, Username: ops.ID, AuthMethod: "mtls"},
		"agent-tok":  {Subject: agentA.ID, Username: agentA.ID, AuthMethod: "mtls"},
		"carol-tok":  {Subject: "sub-carol", Username: "carol", Groups: []string{"admin"}, AuthMethod: "oidc"},
		"reader-tok": {Subject: "sub-rita", Username: "rita", AuthMethod: "oidc"},
	}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator:   tokens,
		Policy:          prov,
		BootstrapAdmins: bootstrap,
		Health:          health,
		Store:           store,
		Provisioning:    NewProvisioningService(store, health, 10),
	})
	return &dbPolicyEnv{
		t: t, store: store, prov: prov, srv: srv, tokens: tokens, teamA: teamA, agentA: agentA, opsName: ops.ID,
		authz: NewAuthzServiceWithOptions(store, AuthzOptions{Provider: prov, BootstrapAdmins: bootstrap}),
	}
}

func (e *dbPolicyEnv) do(method, path, token string, body any) (int, []byte) {
	e.t.Helper()
	var r *http.Request
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal: %v", err)
		}
		r = httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	return rr.Code, rr.Body.Bytes()
}

func (e *dbPolicyEnv) expect(want int, method, path, token string, body any) []byte {
	e.t.Helper()
	code, out := e.do(method, path, token, body)
	if code != want {
		e.t.Errorf("%s %s as %s = %d, want %d (%s)", method, path, token, code, want, out)
	}
	return out
}

func (e *dbPolicyEnv) mcpTools(token string) map[string]bool {
	e.t.Helper()
	all := make([]mcp.Tool, 0, len(permissionMap))
	for name := range permissionMap {
		all = append(all, mcp.NewTool(name))
	}
	id := e.tokens[token]
	ctx := hiveauth.ContextWithIdentity(context.Background(), id)
	ctx = contextWithAgentID(ctx, id.Username)
	got := map[string]bool{}
	for _, tl := range toolFilter(e.store, e.authz)(ctx, all) {
		got[tl.Name] = true
	}
	return got
}

func TestDBPolicy_DefaultDenyOnEmptyPolicy(t *testing.T) {
	e := newDBPolicyEnv(t, nil)
	// Legacy agent_permissions must NOT grant anything when the DB policy is active.
	if err := e.store.SeedPermissions(context.Background(), []string{"task:read", "team:manage"}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetAgentPermissions(context.Background(), e.agentA.ID, []domain.AgentPermission{
		{AgentID: e.agentA.ID, PermissionID: "task:read"}, {AgentID: e.agentA.ID, PermissionID: "team:manage"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"root-tok", "agent-tok", "carol-tok"} {
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/teams", tok, nil)
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/policy", tok, nil)
	}
	if tools := e.mcpTools("agent-tok"); len(tools) != 0 {
		t.Errorf("MCP tools exposed on empty policy: %v", tools)
	}
	if !e.authz.PolicyActive() {
		t.Error("PolicyActive() = false with DB provider")
	}
}

func TestDBPolicy_BootstrapAdminAndRuntimeEdits(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})

	// Bootstrap admin works on an empty DB.
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams", "root-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/policy", "root-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/teams", "agent-tok", nil)

	// Runtime edit: grant agent-ops self-team task rights; takes effect immediately on REST and MCP.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", "root-tok",
		map[string]any{"name": "agents", "members": []string{e.agentA.ID}})
	body := e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "self", "principals": []string{"group:agents"}, "capabilities": []string{"task:read", "task:write", "role:read", "memory:read"}})
	var rule policyRuleResponse
	_ = json.Unmarshal(body, &rule)

	e.expect(http.StatusOK, http.MethodGet, "/v1/teams/"+e.teamA.ID+"/tasks", "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/teams", "agent-tok", nil)
	if tools := e.mcpTools("agent-tok"); !tools["create_task"] || tools["create_memory"] {
		t.Errorf("MCP tools after grant = %v", tools)
	}

	// Remove the member: revoked immediately.
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/agents/members/"+e.agentA.ID, "root-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/teams/"+e.teamA.ID+"/tasks", "agent-tok", nil)
	if tools := e.mcpTools("agent-tok"); tools["create_task"] {
		t.Errorf("MCP tools after revoke = %v", tools)
	}

	// Evaluate endpoint.
	out := e.expect(http.StatusOK, http.MethodPost, "/v1/policy/evaluate", "root-tok",
		map[string]any{"username": "root-admin", "capability": "policy:admin"})
	var dec policyEvaluateResponse
	_ = json.Unmarshal(out, &dec)
	if !dec.Allowed || dec.Reason != "bootstrap admin" {
		t.Errorf("evaluate root-admin = %+v", dec)
	}

	// Bootstrap admin survives a wipe of the policy.
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/rules/"+rule.ID, "root-tok", nil)
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/import", "root-tok",
		map[string]any{"document": `{"hive": []}`, "replace": true})
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams", "root-tok", nil)
}

func TestDBPolicy_TwoTierAdminBoundary(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()

	// Seed: OIDC-only "admin" super-admin rule, delegated ops group with policy:manage.
	doc := `{
	  "groups": {"agent-operations": ["agent-infrastructure-antigravity"], "humans": ["root-admin", "rita"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["group:oidc-root"], "capabilities": ["policy:admin"]},
	    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "policy:read", "agent:manage", "team:manage"]},
	    {"team": "*", "principals": ["root-admin"], "capabilities": ["task:read"]},
	    {"team": "*", "principals": ["rita"], "capabilities": ["policy:read"]},
	  ],
	}`
	out := e.expect(http.StatusOK, http.MethodPost, "/v1/policy/import", "root-tok",
		map[string]any{"document": doc, "replace": true})
	var imp policyImportResponse
	_ = json.Unmarshal(out, &imp)
	if !imp.Applied || len(imp.Mismatches) != 0 {
		t.Fatalf("import = %+v", imp)
	}
	g, err := e.store.GetPolicyGroup(ctx, "admin")
	if err != nil || !g.Protected {
		t.Fatalf("admin group auto-protect: %+v %v", g, err)
	}

	ops := "ops-tok"
	// policy:read caller can read, but not write.
	e.expect(http.StatusOK, http.MethodGet, "/v1/policy", "reader-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", "reader-tok", map[string]any{"name": "x"})

	// Allowed onboarding by delegated admin.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "workers"})
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/workers/members", ops, map[string]any{"principal": e.agentA.ID})
	body := e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", ops,
		map[string]any{"team": "self", "principals": []string{"group:workers"}, "capabilities": []string{"task:read"}})
	var rule policyRuleResponse
	_ = json.Unmarshal(body, &rule)
	e.expect(http.StatusOK, http.MethodPut, "/v1/policy/rules/"+rule.ID, ops,
		map[string]any{"team": "self", "principals": []string{"group:workers"}, "capabilities": []string{"task:read", "task:write"}})
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams/"+e.teamA.ID+"/tasks", "agent-tok", nil)

	// (a) mutate group:admin
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups/admin/members", ops, map[string]any{"principal": e.opsName})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/groups/admin", ops, map[string]any{"description": "x"})
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/admin", ops, nil)
	// (b) OIDC-only privileged group hijack: create it and join.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", ops,
		map[string]any{"name": "oidc-root", "members": []string{e.opsName}})
	// Delegated admins cannot grow their own privileged group either.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups/agent-operations/members", ops, map[string]any{"principal": e.agentA.ID})
	// ... nor create protected groups or toggle protection.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", ops, map[string]any{"name": "p2", "protected": true})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/groups/workers", ops, map[string]any{"protected": true})
	// (c) remove super-admin from any group.
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/humans/members/root-admin", ops, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/humans", ops, nil)
	// ... nor anyone else from a group that lists one.
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/groups/humans/members/rita", ops, nil)
	// (d) privileged rules / protected principals / protected groups.
	for _, caps := range [][]string{{"*"}, {"policy:admin"}, {"policy:manage"}} {
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops,
			map[string]any{"team": "*", "principals": []string{"group:workers"}, "capabilities": caps})
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/rules/"+rule.ID, ops,
			map[string]any{"team": "*", "principals": []string{"group:workers"}, "capabilities": caps})
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops,
		map[string]any{"team": "*", "principals": []string{"root-admin"}, "capabilities": []string{"task:read"}})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", ops,
		map[string]any{"team": "*", "principals": []string{"group:admin"}, "capabilities": []string{"task:read"}})
	snap, _ := e.store.GetPolicySnapshot(ctx)
	for _, r := range snap.Rules {
		if r.ID == rule.ID || (len(r.Principals) == 1 && r.Principals[0] == "rita") {
			continue // non-privileged rules are fair game for delegated admins
		}
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/rules/"+r.ID, ops, nil)
	}
	// (e) bulk import.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/import", ops, map[string]any{"document": `{"hive": []}`, "replace": true})

	fresh := &domain.Agent{ID: "fresh-bot", Name: "fresh-bot", TeamID: e.teamA.ID}
	if err := e.store.CreateAgent(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	// (f) API keys: no keys for root-admin, non-agents, or privileged principals; no privileged scopes.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, map[string]any{"name": "k", "principal": "root-admin"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, map[string]any{"name": "k", "principal": "someone-human"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops, map[string]any{"name": "k", "principal": e.opsName})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": fresh.ID, "scopes": []string{"policy:manage"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": fresh.ID, "scopes": []string{"task:read"}})
	// Unscoped keys from non-admins are rejected outright (see test (g)).
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": fresh.ID})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", ops,
		map[string]any{"name": "k", "principal": fresh.ID, "scopes": []string{" "}})
	rootKey := &domain.APIKey{ID: "ak_root", Name: "root", Principal: "root-admin", KeyPrefix: "hvk_x", KeyHash: "h1"}
	if err := e.store.CreateAPIKey(ctx, rootKey); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys/ak_root", ops, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/api-keys/ak_root", ops, nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys?principal=root-admin", ops, nil)
	var keys []apiKeyResponse
	_ = json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys", ops, nil), &keys)
	for _, k := range keys {
		if k.Principal != fresh.ID {
			t.Errorf("delegated admin listed key for %s", k.Principal)
		}
	}
	if len(keys) != 1 {
		t.Errorf("delegated list = %d keys, want 1", len(keys))
	}

	// Super-admin tier: OIDC admin group and bootstrap can do all of it.
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/agent-operations/members", "carol-tok", map[string]any{"principal": e.agentA.ID})
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/agent-operations/members/"+e.agentA.ID, "root-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys/ak_root", "root-tok", nil)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "carol-tok", map[string]any{"name": "k", "principal": "root-admin"})
}

// (g) An agent:manage caller mints a key for a non-privileged agent; a
// super-admin later promotes that agent to policy:admin. The key must not
// inherit the promotion: it was pinned to explicit scopes at mint time.
func TestDBPolicy_DelegatedKeyDoesNotInheritPromotion(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.srv.Handler = NewServer(ServerConfig{
		OIDCValidator:   e.tokens,
		APIKeyValidator: hiveauth.NewAPIKeyValidator(e.store),
		Policy:          e.prov,
		BootstrapAdmins: []string{"root-admin"},
		Health:          NewHealthService(),
		Store:           e.store,
		Provisioning:    NewProvisioningService(e.store, NewHealthService(), 10),
	}).Handler
	doc := `{
	  "groups": {"agent-operations": ["agent-infrastructure-antigravity"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["agent:manage", "policy:read"]},
	    {"team": "*", "principals": ["group:workers"], "capabilities": ["task:read"]},
	  ],
	}`
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/import", "root-tok", map[string]any{"document": doc, "replace": true})

	// agent:manage alone (no policy:manage/admin) cannot mint an unscoped key.
	code, out := e.do(http.MethodPost, "/v1/api-keys", "ops-tok", map[string]any{"name": "u", "principal": e.agentA.ID})
	if code != http.StatusForbidden || !strings.Contains(string(out), "unscoped key") {
		t.Fatalf("unscoped mint = %d %s, want 403 unscoped key", code, out)
	}
	var created createAPIKeyResponse
	_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "ops-tok",
		map[string]any{"name": "s", "principal": e.agentA.ID, "scopes": []string{"task:read"}}), &created)
	if created.Key == "" {
		t.Fatal("no plaintext key returned")
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", "root-tok",
		map[string]any{"name": "workers", "members": []string{e.agentA.ID}})
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams/"+e.teamA.ID+"/tasks", created.Key, nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/policy", created.Key, nil)

	// Super-admin promotes the agent into the protected admin group.
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/admin/members", "root-tok", map[string]any{"principal": e.agentA.ID})
	e.expect(http.StatusOK, http.MethodGet, "/v1/policy", "agent-tok", nil) // the agent itself is now admin

	// The previously minted key stays capped at task:read.
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/policy", created.Key, nil)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/groups", created.Key, map[string]any{"name": "x"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/import", created.Key, map[string]any{"document": `{"hive": []}`, "replace": true})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", created.Key, map[string]any{"name": "z", "principal": "root-admin"})

	// policy:admin may still mint unscoped keys.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "root-tok", map[string]any{"name": "u", "principal": e.agentA.ID})
}

// TestDBPolicy_RemoveMemberTrimsPrincipal checks remove matches add's trimming.
func TestDBPolicy_RemoveMemberTrimsPrincipal(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", "root-tok", map[string]any{"name": "workers"})
	e.expect(http.StatusOK, http.MethodPost, "/v1/policy/groups/workers/members", "root-tok", map[string]any{"principal": " bob "})
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/groups/workers/members/%20bob%20", "root-tok", nil)
	g, err := e.store.GetPolicyGroup(context.Background(), "workers")
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Members) != 0 {
		t.Errorf("members after trimmed remove = %v, want none", g.Members)
	}
}

func TestDBPolicy_ScopedKeyIntersectsBootstrap(t *testing.T) {
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	raw, pref, hash, _ := hiveauth.GenerateAPIKey()
	if err := store.CreateAPIKey(context.Background(), &domain.APIKey{
		ID: "ak_s", Name: "s", Principal: "root-admin", KeyPrefix: pref, KeyHash: hash, Scopes: []string{"task:read"},
	}); err != nil {
		t.Fatal(err)
	}
	prov, err := policy.NewDBProvider(context.Background(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		APIKeyValidator: hiveauth.NewAPIKeyValidator(store), Policy: prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: store, Provisioning: NewProvisioningService(store, health, 10),
	})
	r := httptest.NewRequest(http.MethodGet, "/v1/teams", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, r)
	if rr.Code != http.StatusForbidden {
		t.Errorf("task:read-scoped bootstrap key GET /v1/teams = %d, want 403", rr.Code)
	}
	r = httptest.NewRequest(http.MethodGet, "/v1/policy", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	rr = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, r)
	if rr.Code != http.StatusForbidden {
		t.Errorf("scoped bootstrap key GET /v1/policy = %d, want 403", rr.Code)
	}
}

func TestFilePolicy_MutationsConflict(t *testing.T) {
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{"groups": {"admin": ["alice"]}, "hive": [{"team": "*", "principals": ["group:admin"], "capabilities": ["*"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rel, err := policy.NewReloader(ctx, polPath, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer rel.Close()
	tokens := mapTokenValidator{"alice": {Subject: "alice", Username: "alice", AuthMethod: "oidc"}}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator: tokens, Policy: rel, Health: health, Store: store, Provisioning: NewProvisioningService(store, health, 10),
	})
	e := &dbPolicyEnv{t: t, srv: srv}
	var pol policyResponse
	_ = json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/policy", "alice", nil), &pol)
	if pol.Source != "file" || len(pol.Rules) != 1 || len(pol.Groups) != 1 || !pol.Groups[0].Protected {
		t.Errorf("file policy view = %+v", pol)
	}
	e.expect(http.StatusConflict, http.MethodPost, "/v1/policy/groups", "alice", map[string]any{"name": "x"})
	e.expect(http.StatusConflict, http.MethodPost, "/v1/policy/rules", "alice",
		map[string]any{"team": "*", "principals": []string{"bob"}, "capabilities": []string{"task:read"}})
	e.expect(http.StatusConflict, http.MethodDelete, "/v1/policy/groups/admin/members/"+url.PathEscape("alice"), "alice", nil)
	e.expect(http.StatusConflict, http.MethodPost, "/v1/policy/import", "alice", map[string]any{"document": `{}`})
}
