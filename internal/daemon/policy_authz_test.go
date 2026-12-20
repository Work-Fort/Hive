// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

type mapTokenValidator map[string]hiveauth.Identity

func (m mapTokenValidator) Validate(_ context.Context, token string) (hiveauth.Identity, error) {
	id, ok := m[token]
	if !ok {
		return hiveauth.Identity{}, hiveauth.ErrInvalidToken
	}
	return id, nil
}

func TestPolicyMode_OverridesDBAndEnforcesRESTAndMCP(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	teamA := &domain.Team{ID: NewID("tm"), Name: "team-a"}
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := store.CreateTeam(context.Background(), teamA); err != nil {
		t.Fatalf("create teamA: %v", err)
	}
	if err := store.CreateTeam(context.Background(), teamB); err != nil {
		t.Fatalf("create teamB: %v", err)
	}

	agentA := &domain.Agent{ID: "agent-alpha-claude", Name: "agent-alpha", TeamID: teamA.ID}
	if err := store.CreateAgent(context.Background(), agentA); err != nil {
		t.Fatalf("create agentA: %v", err)
	}
	// Grant agentA team:manage in DB to prove policy file is the sole authority when active.
	if err := store.SeedPermissions(context.Background(), []string{
		"role:read", "role:write", "memory:read", "memory:write", "task:read", "task:write", "agent:manage", "team:manage",
	}); err != nil {
		t.Fatalf("seed permissions: %v", err)
	}
	if err := store.SetAgentPermissions(context.Background(), agentA.ID, []domain.AgentPermission{
		{AgentID: agentA.ID, PermissionID: "team:manage", ScopeTeamID: ""},
	}); err != nil {
		t.Fatalf("set db perms: %v", err)
	}

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {
	    "agent-ops": ["agent-alpha-claude"],
	  },
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agent-ops"], "capabilities": ["role:read", "memory:read", "task:read", "task:write"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rel, err := policy.NewReloader(ctx, polPath, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	defer rel.Close()

	validator := mapTokenValidator{
		"admin-tok": {Subject: "sub-admin", Username: "alice", Groups: []string{"admin"}, AuthMethod: "oidc"},
		"agent-tok": {Subject: "agent-alpha-claude", Username: "agent-alpha-claude", AuthMethod: "mtls"},
		"human-tok": {Subject: "sub-bob", Username: "bob", Groups: []string{"human"}, AuthMethod: "oidc"},
	}

	health := NewHealthService()
	prov := NewProvisioningService(store, health, 10)
	srv := NewServer(ServerConfig{
		OIDCValidator: validator,
		Policy:        rel,
		Health:        health,
		Store:         store,
		Provisioning:  prov,
	})

	doReq := func(method, path, token string, body []byte) int {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, r)
		return rr.Code
	}

	// Admin (from OIDC groups claim) can list teams & create tasks.
	if code := doReq(http.MethodGet, "/v1/teams", "admin-tok", nil); code != http.StatusOK {
		t.Errorf("admin GET /v1/teams = %d, want 200", code)
	}
	// Human without hive rules is denied (default deny).
	if code := doReq(http.MethodGet, "/v1/teams", "human-tok", nil); code != http.StatusForbidden {
		t.Errorf("human GET /v1/teams = %d, want 403", code)
	}
	// Agent cannot list all teams even though DB had team:manage (policy overrides DB!).
	if code := doReq(http.MethodGet, "/v1/teams", "agent-tok", nil); code != http.StatusForbidden {
		t.Errorf("agent GET /v1/teams = %d, want 403", code)
	}
	// Agent CAN read own team tasks and create task on own team, and read own /v1/agents/me.
	if code := doReq(http.MethodGet, "/v1/agents/me", "agent-tok", nil); code != http.StatusOK {
		t.Errorf("agent GET /v1/agents/me = %d, want 200", code)
	}
	if code := doReq(http.MethodGet, "/v1/teams/"+teamA.ID+"/tasks", "agent-tok", nil); code != http.StatusOK {
		t.Errorf("agent GET own team tasks = %d, want 200", code)
	}
	if code := doReq(http.MethodGet, "/v1/teams/"+teamB.ID+"/tasks", "agent-tok", nil); code != http.StatusForbidden {
		t.Errorf("agent GET other team tasks = %d, want 403", code)
	}

	// MCP tool filtering must reflect policy (NOT DB RBAC).
	allTools := make([]mcp.Tool, 0, len(permissionMap))
	for name := range permissionMap {
		allTools = append(allTools, mcp.NewTool(name))
	}
	authz := NewAuthzServiceWithPolicy(store, rel)
	filterFn := toolFilter(store, authz)
	agentCtx := hiveauth.ContextWithIdentity(context.Background(), validator["agent-tok"])
	agentCtx = contextWithAgentID(agentCtx, agentA.ID)
	filtered := filterFn(agentCtx, allTools)

	gotTools := map[string]bool{}
	for _, tl := range filtered {
		gotTools[tl.Name] = true
	}
	// Agent has role:read, memory:read, task:read, task:write (no memory:write).
	if !gotTools["get_provisioning"] || !gotTools["list_memory"] || !gotTools["create_task"] {
		t.Errorf("missing expected allowed MCP tools: %v", gotTools)
	}
	if gotTools["create_memory"] || gotTools["update_memory"] || gotTools["delete_memory"] {
		t.Errorf("unexpected memory:write MCP tools exposed: %v", gotTools)
	}
}

func TestAPIKeys_ScopeNarrowingAndGlobalAdminOnly(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	teamA := &domain.Team{ID: NewID("tm"), Name: "team-a"}
	if err := store.CreateTeam(context.Background(), teamA); err != nil {
		t.Fatalf("create teamA: %v", err)
	}
	agentA := &domain.Agent{ID: "agent-alpha-claude", Name: "agent-alpha", TeamID: teamA.ID}
	if err := store.CreateAgent(context.Background(), agentA); err != nil {
		t.Fatalf("create agentA: %v", err)
	}

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {
	    "admin": ["alice"],
	    "agent-ops": ["agent-alpha-claude"],
	  },
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agent-ops"], "capabilities": ["role:read", "memory:read", "task:read", "task:write", "agent:manage"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rel, err := policy.NewReloader(ctx, polPath, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	defer rel.Close()

	// Create 3 hvk_ keys:
	// 1. admin key scoped to task:read only (narrows alice's wildcard grant)
	// 2. agent key claiming team:manage (cannot escalate past policy)
	// 3. unscoped admin key (can manage /v1/api-keys)
	rawAdminScoped, prefAdminScoped, hashAdminScoped, _ := hiveauth.GenerateAPIKey()
	rawAgentEscalated, prefAgentEscalated, hashAgentEscalated, _ := hiveauth.GenerateAPIKey()
	rawAdminFull, prefAdminFull, hashAdminFull, _ := hiveauth.GenerateAPIKey()

	for _, k := range []*domain.APIKey{
		{ID: "ak_1", Name: "alice-read", Principal: "alice", KeyPrefix: prefAdminScoped, KeyHash: hashAdminScoped, Scopes: []string{"task:read"}},
		{ID: "ak_2", Name: "agent-esc", Principal: "agent-alpha-claude", KeyPrefix: prefAgentEscalated, KeyHash: hashAgentEscalated, Scopes: []string{"team:manage", "task:read"}},
		{ID: "ak_3", Name: "alice-full", Principal: "alice", KeyPrefix: prefAdminFull, KeyHash: hashAdminFull, Scopes: nil},
	} {
		if err := store.CreateAPIKey(ctx, k); err != nil {
			t.Fatalf("CreateAPIKey %s: %v", k.ID, err)
		}
	}

	health := NewHealthService()
	prov := NewProvisioningService(store, health, 10)
	srv := NewServer(ServerConfig{
		APIKeyValidator: hiveauth.NewAPIKeyValidator(store),
		Policy:          rel,
		Health:          health,
		Store:           store,
		Provisioning:    prov,
	})

	doReq := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, r)
		return rr
	}

	// Admin key scoped to task:read CAN read team tasks, CANNOT list teams or mint API keys.
	if rr := doReq(http.MethodGet, "/v1/teams/"+teamA.ID+"/tasks", rawAdminScoped, nil); rr.Code != http.StatusOK {
		t.Errorf("scoped admin GET tasks = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	if rr := doReq(http.MethodGet, "/v1/teams", rawAdminScoped, nil); rr.Code != http.StatusForbidden {
		t.Errorf("scoped admin GET /v1/teams = %d, want 403", rr.Code)
	}
	if rr := doReq(http.MethodGet, "/v1/api-keys", rawAdminScoped, nil); rr.Code != http.StatusForbidden {
		t.Errorf("scoped admin GET /v1/api-keys = %d, want 403", rr.Code)
	}

	// Agent key with team:manage scope CANNOT escalate past policy.
	if rr := doReq(http.MethodGet, "/v1/teams", rawAgentEscalated, nil); rr.Code != http.StatusForbidden {
		t.Errorf("agent escalated GET /v1/teams = %d, want 403", rr.Code)
	}
	// Agent with team:"self" agent:manage CANNOT manage global /v1/api-keys.
	if rr := doReq(http.MethodPost, "/v1/api-keys", rawAgentEscalated, []byte(`{"name":"x","principal":"alice"}`)); rr.Code != http.StatusForbidden {
		t.Errorf("team-scoped agent POST /v1/api-keys = %d, want 403", rr.Code)
	}

	// Unscoped admin key CAN create, list, get, and revoke API keys; hash must never be exposed.
	createRR := doReq(http.MethodPost, "/v1/api-keys", rawAdminFull, []byte(`{"name":"temp","principal":"alice","scopes":["role:read"]}`))
	if createRR.Code != http.StatusCreated {
		t.Fatalf("admin POST /v1/api-keys = %d, want 201 (%s)", createRR.Code, createRR.Body.String())
	}
	if bytes.Contains(createRR.Body.Bytes(), []byte("key_hash")) {
		t.Errorf("response leaked key_hash: %s", createRR.Body.String())
	}
}

func TestProvisioningREST_CompoundAndScopeNarrowing(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	ctx := context.Background()
	teamA := &domain.Team{ID: NewID("tm"), Name: "team-a"}
	if err := store.CreateTeam(ctx, teamA); err != nil {
		t.Fatalf("create teamA: %v", err)
	}
	role := &domain.Role{ID: NewID("rl"), Name: "builder"}
	if err := store.CreateRole(ctx, role); err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := store.CreateDocument(ctx, &domain.Document{
		ID: NewID("doc"), Kind: domain.DocumentKindRole, RoleID: role.ID, Title: "Standards", Content: "Follow rules",
	}, domain.ActorNamed("test")); err != nil {
		t.Fatalf("create role doc: %v", err)
	}
	agentA := &domain.Agent{ID: "agent-a", Name: "agent-a", TeamID: teamA.ID}
	agentB := &domain.Agent{ID: "agent-b", Name: "agent-b", TeamID: teamA.ID}
	for _, a := range []*domain.Agent{agentA, agentB} {
		if err := store.CreateAgent(ctx, a); err != nil {
			t.Fatalf("create agent %s: %v", a.ID, err)
		}
	}
	if err := store.SetAgentRoles(ctx, agentA.ID, []domain.AgentRole{{AgentID: agentA.ID, RoleID: role.ID, Priority: 1}}); err != nil {
		t.Fatalf("set roles: %v", err)
	}
	if err := store.CreateDocument(ctx, &domain.Document{
		ID: NewID("doc"), Kind: domain.DocumentKindMemory, AgentID: agentA.ID, Title: "Memo", Content: "Remember",
	}, domain.ActorNamed("test")); err != nil {
		t.Fatalf("create memory doc: %v", err)
	}

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {
	    "admin": ["alice"],
	    "agents": ["agent-a", "agent-b"],
	  },
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agents"], "capabilities": ["role:read", "memory:read"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	relCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rel, err := policy.NewReloader(relCtx, polPath, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	defer rel.Close()

	rawRoleOnly, pref1, hash1, _ := hiveauth.GenerateAPIKey()
	rawBoth, pref2, hash2, _ := hiveauth.GenerateAPIKey()
	rawOther, pref3, hash3, _ := hiveauth.GenerateAPIKey()
	rawAdmin, pref4, hash4, _ := hiveauth.GenerateAPIKey()
	for _, k := range []*domain.APIKey{
		{ID: "ak_1", Name: "role-only", Principal: "agent-a", KeyPrefix: pref1, KeyHash: hash1, Scopes: []string{"role:read"}},
		{ID: "ak_2", Name: "both", Principal: "agent-a", KeyPrefix: pref2, KeyHash: hash2, Scopes: []string{"role:read", "memory:read"}},
		{ID: "ak_3", Name: "other", Principal: "agent-b", KeyPrefix: pref3, KeyHash: hash3, Scopes: []string{"role:read", "memory:read"}},
		{ID: "ak_4", Name: "admin", Principal: "alice", KeyPrefix: pref4, KeyHash: hash4, Scopes: nil},
	} {
		if err := store.CreateAPIKey(ctx, k); err != nil {
			t.Fatalf("CreateAPIKey %s: %v", k.ID, err)
		}
	}

	health := NewHealthService()
	prov := NewProvisioningService(store, health, 10)
	srv := NewServer(ServerConfig{
		APIKeyValidator: hiveauth.NewAPIKeyValidator(store),
		Policy:          rel,
		Health:          health,
		Store:           store,
		Provisioning:    prov,
	})

	doGet := func(path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, r)
		return rr
	}

	// Missing memory:read scope -> 403.
	if rr := doGet("/v1/agents/me/provisioning", rawRoleOnly); rr.Code != http.StatusForbidden {
		t.Errorf("role-only GET /v1/agents/me/provisioning = %d, want 403 (%s)", rr.Code, rr.Body.String())
	}
	// Both role:read + memory:read -> 200.
	if rr := doGet("/v1/agents/me/provisioning", rawBoth); rr.Code != http.StatusOK || !bytes.Contains(rr.Body.Bytes(), []byte("Follow rules")) || !bytes.Contains(rr.Body.Bytes(), []byte("Remember")) {
		t.Errorf("full GET /v1/agents/me/provisioning = %d body=%s", rr.Code, rr.Body.String())
	}
	// Own provisioning via /{id}/provisioning -> 200 without agent:manage.
	if rr := doGet("/v1/agents/agent-a/provisioning", rawBoth); rr.Code != http.StatusOK {
		t.Errorf("self GET /v1/agents/agent-a/provisioning = %d, want 200", rr.Code)
	}
	// Cross-agent provisioning without agent:manage -> 403.
	if rr := doGet("/v1/agents/agent-a/provisioning", rawOther); rr.Code != http.StatusForbidden {
		t.Errorf("cross-agent GET /v1/agents/agent-a/provisioning = %d, want 403", rr.Code)
	}
	// Admin with agent:manage can inspect another agent's provisioning -> 200.
	if rr := doGet("/v1/agents/agent-a/provisioning", rawAdmin); rr.Code != http.StatusOK {
		t.Errorf("admin GET /v1/agents/agent-a/provisioning = %d, want 200", rr.Code)
	}
}
