// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// bundleAuthzEnv has teams alpha and beta, agents "member" (team alpha),
// "reviewer" (team beta, role reviewer) and "loner" (team beta), and a
// policy whose own rules grant them nothing.
type bundleAuthzEnv struct {
	t      *testing.T
	store  domain.Store
	rel    *policy.Reloader
	authz  *AuthzService
	alpha  *domain.Team
	beta   *domain.Team
	server *http.Server
}

func newBundleAuthzEnv(t *testing.T) *bundleAuthzEnv {
	t.Helper()
	store, err := openTestStore(t)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()

	alpha := &domain.Team{ID: "team_alpha", Name: "alpha"}
	beta := &domain.Team{ID: "team_beta", Name: "beta"}
	for _, tm := range []*domain.Team{alpha, beta} {
		if err := store.CreateTeam(ctx, tm); err != nil {
			t.Fatalf("create team: %v", err)
		}
	}
	for _, a := range []*domain.Agent{
		{ID: "member", Name: "member", TeamID: alpha.ID},
		{ID: "reviewer", Name: "reviewer", TeamID: beta.ID},
		{ID: "loner", Name: "loner", TeamID: beta.ID},
	} {
		if err := store.CreateAgent(ctx, a); err != nil {
			t.Fatalf("create agent: %v", err)
		}
	}
	if err := store.CreateRole(ctx, &domain.Role{ID: "role-reviewer", Name: "reviewer"}); err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := store.SetAgentRoles(ctx, "reviewer", []domain.AgentRole{{AgentID: "reviewer", RoleID: "role-reviewer"}}); err != nil {
		t.Fatalf("set agent roles: %v", err)
	}

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {"admins": ["alice"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admins"], "capabilities": ["policy:admin"]},
	    {"team": "*", "principals": ["nobody"], "capabilities": ["memory:read"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rel, err := policy.NewReloader(cctx, polPath, time.Hour)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	t.Cleanup(func() { rel.Close() })

	validator := mapTokenValidator{"alice": {Subject: "alice", Username: "alice", AuthMethod: "oidc"}}
	for _, a := range []string{"member", "reviewer", "loner"} {
		validator[a] = hiveauth.Identity{Subject: a, Username: a, AuthMethod: "mtls"}
	}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator: validator, Policy: rel, Health: health, Store: store,
		Provisioning: NewProvisioningService(store, health, 10),
	})
	return &bundleAuthzEnv{
		t: t, store: store, rel: rel, authz: NewAuthzServiceWithPolicy(store, rel),
		alpha: alpha, beta: beta, server: srv,
	}
}

func (e *bundleAuthzEnv) bundle(name string, grants ...domain.BundleGrant) {
	e.t.Helper()
	if _, err := e.store.CreatePolicyBundle(context.Background(), &domain.PolicyBundle{Name: name, Grants: grants}, domain.BundleGuard{}); err != nil {
		e.t.Fatalf("create bundle %s: %v", name, err)
	}
	e.authz.InvalidateBundles()
}

func (e *bundleAuthzEnv) assign(id, bundle, target string, scope map[string]string) {
	e.t.Helper()
	if _, err := e.store.CreateBundleAssignment(context.Background(), &domain.BundleAssignment{
		ID: id, Bundle: bundle, Target: target, Scope: scope,
	}, domain.BundleGuard{}); err != nil {
		e.t.Fatalf("create assignment %s: %v", id, err)
	}
	e.authz.InvalidateBundles()
}

func agentCtx(name string, scopes ...string) context.Context {
	method := "mtls"
	if len(scopes) > 0 {
		method = "api_key"
	}
	return hiveauth.ContextWithIdentity(context.Background(), hiveauth.Identity{
		Subject: name, Username: name, AuthMethod: method, Scopes: scopes,
	})
}

func (e *bundleAuthzEnv) allowed(ctx context.Context, capability, teamID string) bool {
	e.t.Helper()
	err := e.authz.AuthorizeREST(ctx, capability, teamID)
	if err != nil && !errors.Is(err, domain.ErrPermissionDenied) {
		e.t.Fatalf("AuthorizeREST(%s, %s): %v", capability, teamID, err)
	}
	return err == nil
}

func TestBundleTeamAssignmentGrantsCapability(t *testing.T) {
	e := newBundleAuthzEnv(t)
	if e.allowed(agentCtx("member"), "team:memory:write", e.alpha.ID) {
		t.Fatal("member must not hold team:memory:write before the assignment")
	}
	e.bundle("memory-writer", domain.BundleGrant{Permission: "hive:team:memory:write"})
	e.assign("alpha-writers", "memory-writer", "team:"+e.alpha.Slug, nil)

	if !e.allowed(agentCtx("member"), "team:memory:write", e.alpha.ID) {
		t.Fatal("team member should hold team:memory:write via the team assignment")
	}
	if err := e.authz.AuthorizeTeamMemoryWrite(agentCtx("member"), e.alpha.ID); err != nil {
		t.Fatalf("AuthorizeTeamMemoryWrite: %v", err)
	}
	if err := e.authz.CheckPermission(agentCtx("member"), "member", "team:memory:write", ""); err != nil {
		t.Fatalf("CheckPermission (own team): %v", err)
	}
	if e.allowed(agentCtx("loner"), "team:memory:write", e.alpha.ID) {
		t.Fatal("non-member must not get the team assignment")
	}
	if e.allowed(agentCtx("member"), "team:manage", e.alpha.ID) {
		t.Fatal("the bundle grants only team:memory:write")
	}
	if e.allowed(agentCtx("member"), "memory:read", "") {
		t.Fatal("the bundle grants only team:memory:write")
	}
}

func TestBundleRoleAssignmentGrantsCapability(t *testing.T) {
	e := newBundleAuthzEnv(t)
	e.bundle("readers", domain.BundleGrant{Permission: "hive:role:read"})
	e.assign("reviewers-read", "readers", "role:reviewer", nil)

	if err := e.authz.AuthorizeRESTReadRole(agentCtx("reviewer")); err != nil {
		t.Fatalf("role holder should hold role:read: %v", err)
	}
	if err := e.authz.AuthorizeRESTReadRole(agentCtx("loner")); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("agent without the role must be denied, got %v", err)
	}
	dec, err := e.authz.CheckAuthz(agentCtx("reviewer"), AuthzCheckRequest{Capability: "role:read"})
	if err != nil || !dec.Allowed {
		t.Fatalf("authz check for role holder: %+v, %v", dec, err)
	}
}

func TestBundleScopedAssignmentNarrows(t *testing.T) {
	e := newBundleAuthzEnv(t)
	e.bundle("task-writer", domain.BundleGrant{Permission: "hive:task:write"})
	e.assign("loner-beta", "task-writer", "loner", map[string]string{"team": "team:" + e.alpha.Slug})

	if !e.allowed(agentCtx("loner"), "task:write", e.alpha.ID) {
		t.Fatal("scoped assignment should apply on its team")
	}
	if e.allowed(agentCtx("loner"), "task:write", e.beta.ID) {
		t.Fatal("scoped assignment must not apply on another team")
	}
	if e.allowed(agentCtx("loner"), "task:write", "") {
		t.Fatal("scoped assignment must not apply globally")
	}
	if err := e.authz.CheckPermission(agentCtx("loner"), "loner", "task:write", ""); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("own team (beta) is outside the scope, got %v", err)
	}
}

func TestBundleWildcardsAndPrivileged(t *testing.T) {
	e := newBundleAuthzEnv(t)
	e.bundle("all-admin", domain.BundleGrant{Permission: "*:*:admin"}, domain.BundleGrant{Permission: "*:*:read"})
	e.assign("wild", "all-admin", "member", nil)
	if e.allowed(agentCtx("member"), "policy:admin", "") {
		t.Fatal("*:*:admin must never grant policy:admin")
	}
	if !e.allowed(agentCtx("member"), "policy:read", "") {
		t.Fatal("*:*:read should grant ordinary reads")
	}

	e.bundle("policy-admin", domain.BundleGrant{Permission: "*:policy:admin"})
	e.assign("boss", "policy-admin", "loner", nil)
	if !e.allowed(agentCtx("loner"), "policy:admin", "") {
		t.Fatal("*:policy:admin should grant policy:admin")
	}
	if !e.authz.HasCapability(agentCtx("loner"), "policy:admin") {
		t.Fatal("HasCapability should see the bundle grant")
	}
}

func TestBundleAPIKeyScopeNarrows(t *testing.T) {
	e := newBundleAuthzEnv(t)
	e.bundle("rw", domain.BundleGrant{Permission: "hive:memory:read"}, domain.BundleGrant{Permission: "hive:memory:write"})
	e.assign("rw-member", "rw", "member", nil)

	ctx := agentCtx("member", "memory:read")
	if !e.allowed(ctx, "memory:read", "") {
		t.Fatal("key scope memory:read should allow the bundle's memory:read")
	}
	if e.allowed(ctx, "memory:write", "") {
		t.Fatal("key scope must narrow the bundle grant")
	}
	if err := e.authz.CheckPermission(ctx, "member", "memory:write", ""); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("CheckPermission must honour key scopes, got %v", err)
	}
	if !e.allowed(agentCtx("member", "hive:memory:write"), "memory:write", "") {
		t.Fatal("the hive: alias in a key scope should allow memory:write")
	}
}

func TestBundleAliasFormsEqual(t *testing.T) {
	e := newBundleAuthzEnv(t)
	e.bundle("tmw-short", domain.BundleGrant{Permission: "team:memory:write"})
	e.assign("short", "tmw-short", "member", nil)
	for _, c := range []string{"team:memory:write", "hive:team:memory:write"} {
		if !e.allowed(agentCtx("member"), c, e.alpha.ID) {
			t.Fatalf("%s should be allowed via the alias grant", c)
		}
		if !e.allowed(agentCtx("member", "hive:team:memory:write"), c, e.alpha.ID) ||
			!e.allowed(agentCtx("member", "team:memory:write"), c, e.alpha.ID) {
			t.Fatalf("%s: both key scope forms should allow it", c)
		}
	}
}

func TestBundlePolicyEvaluateNamesSource(t *testing.T) {
	e := newBundleAuthzEnv(t)
	e.bundle("memory-writer", domain.BundleGrant{Permission: "hive:team:memory:write"})
	e.assign("alpha-writers", "memory-writer", "team:"+e.alpha.Slug, nil)

	eval := func(body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/v1/policy/evaluate", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer alice")
		rr := httptest.NewRecorder()
		e.server.Handler.ServeHTTP(rr, r)
		if rr.Code != http.StatusOK {
			t.Fatalf("evaluate: %d %s", rr.Code, rr.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := eval(map[string]any{"username": "member", "auth_method": "mtls", "capability": "hive:team:memory:write", "team": "alpha"})
	if out["allowed"] != true || out["source"] != "hive:alpha-writers" || out["bundle"] != "memory-writer" {
		t.Fatalf("evaluate = %v", out)
	}
	out = eval(map[string]any{"username": "loner", "auth_method": "mtls", "capability": "team:memory:write", "team": "alpha"})
	if out["allowed"] != false {
		t.Fatalf("non-member evaluate = %v", out)
	}
	out = eval(map[string]any{"username": "alice", "auth_method": "oidc", "capability": "policy:admin"})
	if out["allowed"] != true || out["source"] == "" {
		t.Fatalf("rule evaluate = %v", out)
	}
}

func TestBundleRESTWriteAppliesImmediately(t *testing.T) {
	e := newBundleAuthzEnv(t)
	do := func(method, path, user string, body any) int {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+user)
		rr := httptest.NewRecorder()
		e.server.Handler.ServeHTTP(rr, r)
		return rr.Code
	}
	if code := do(http.MethodGet, "/v1/policy", "member", nil); code != http.StatusForbidden {
		t.Fatalf("before: GET /v1/policy = %d", code)
	}
	if code := do(http.MethodPost, "/v1/policy/bundles", "alice", map[string]any{
		"name": "policy-reader", "grants": []map[string]any{{"permission": "policy:read"}},
	}); code != http.StatusCreated {
		t.Fatalf("create bundle = %d", code)
	}
	if code := do(http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"id": "alpha-readers", "bundle": "policy-reader", "principals": []string{"team:alpha"},
	}); code != http.StatusCreated {
		t.Fatalf("create assignment = %d", code)
	}
	if code := do(http.MethodGet, "/v1/policy", "member", nil); code != http.StatusOK {
		t.Fatalf("after: GET /v1/policy = %d", code)
	}
	if code := do(http.MethodDelete, "/v1/policy/assignments/alpha-readers", "alice", nil); code != http.StatusNoContent && code != http.StatusOK {
		t.Fatalf("delete assignment = %d", code)
	}
	if code := do(http.MethodGet, "/v1/policy", "member", nil); code != http.StatusForbidden {
		t.Fatalf("after delete: GET /v1/policy = %d", code)
	}
}
