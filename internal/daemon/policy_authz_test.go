// SPDX-License-Identifier: GPL-3.0-or-later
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
