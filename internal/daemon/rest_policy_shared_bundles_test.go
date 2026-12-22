// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Proto/wire"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

type sharedBundlesEnv struct {
	t     *testing.T
	store domain.Store
	srv   *http.Server
}

// newSharedBundlesEnv: "svc" is a service (mTLS) with team:read, "rita"
// holds policy:read, "nora" holds nothing. Agents "rev1" and "rev2" exist;
// "rev1" holds role reviewer.
func newSharedBundlesEnv(t *testing.T, maxAge time.Duration) *sharedBundlesEnv {
	t.Helper()
	store, err := openTestStore(t)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()

	if err := store.CreateTeam(ctx, &domain.Team{ID: "team_flow", Name: "flow", Slug: "flow"}); err != nil {
		t.Fatalf("create team: %v", err)
	}
	for _, a := range []string{"rev1", "rev2"} {
		if err := store.CreateAgent(ctx, &domain.Agent{ID: a, Name: a, TeamID: "team_flow"}); err != nil {
			t.Fatalf("create agent: %v", err)
		}
	}
	if err := store.CreateRole(ctx, &domain.Role{ID: "role-reviewer", Name: "reviewer"}); err != nil {
		t.Fatalf("create role: %v", err)
	}

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "hive": [
	    {"team": "*", "principals": ["svc"], "capabilities": ["team:read"]},
	    {"team": "*", "principals": ["rita"], "capabilities": ["policy:read"]},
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

	validator := mapTokenValidator{
		"svc":  {Subject: "svc", Username: "svc", AuthMethod: "mtls"},
		"rita": {Subject: "rita", Username: "rita", AuthMethod: "oidc"},
		"nora": {Subject: "nora", Username: "nora", AuthMethod: "oidc"},
	}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator: validator, Policy: rel, Health: health, Store: store,
		Provisioning: NewProvisioningService(store, health, 10), BundlesMaxAge: maxAge,
	})
	e := &sharedBundlesEnv{t: t, store: store, srv: srv}
	e.setRoles("rev1", "role-reviewer")
	return e
}

func (e *sharedBundlesEnv) setRoles(agent string, roles ...string) {
	e.t.Helper()
	ars := make([]domain.AgentRole, len(roles))
	for i, r := range roles {
		ars[i] = domain.AgentRole{AgentID: agent, RoleID: r, Priority: i}
	}
	if err := e.store.SetAgentRoles(context.Background(), agent, ars); err != nil {
		e.t.Fatalf("set roles of %s: %v", agent, err)
	}
}

func (e *sharedBundlesEnv) get(user string) (int, *policyv1.ListBundlesResponse) {
	e.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/v1/policy/shared/bundles", nil)
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+user)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	if rr.Code != http.StatusOK {
		return rr.Code, nil
	}
	resp := &policyv1.ListBundlesResponse{}
	if err := wire.Unmarshal(rr.Body.Bytes(), resp); err != nil {
		e.t.Fatalf("decode ListBundlesResponse: %v: %s", err, rr.Body.String())
	}
	return rr.Code, resp
}

func (e *sharedBundlesEnv) mustGet(user string) *policyv1.ListBundlesResponse {
	e.t.Helper()
	code, resp := e.get(user)
	if code != http.StatusOK {
		e.t.Fatalf("GET shared bundles as %s = %d", user, code)
	}
	return resp
}

func findAssignment(resp *policyv1.ListBundlesResponse, id string) *policyv1.BundleAssignment {
	for _, a := range resp.Assignments {
		if a.Id == id {
			return a
		}
	}
	return nil
}

func TestSharedBundles_ServesExpandedRoles(t *testing.T) {
	e := newSharedBundlesEnv(t, 0)
	ctx := context.Background()
	if _, err := e.store.CreatePolicyBundle(ctx, &domain.PolicyBundle{
		Name: "reader", Label: "Read", Grants: []domain.BundleGrant{{Permission: "*:*:read"}},
	}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*domain.BundleAssignment{
		{ID: "flow-read", Bundle: "reader", Target: "team:flow", Scope: map[string]string{"repo": "flow*"}},
		{ID: "rev-read", Bundle: "reader", Target: "role:reviewer", Description: "reviewers read"},
		{ID: "agent-read", Bundle: "reader", Target: "rev2"},
	} {
		if _, err := e.store.CreateBundleAssignment(ctx, a, domain.BundleGuard{}); err != nil {
			t.Fatal(err)
		}
	}

	resp := e.mustGet("svc")
	if resp.Version == "" {
		t.Fatal("version is empty")
	}
	if got := resp.MaxAge.AsDuration(); got != DefaultBundlesMaxAge {
		t.Fatalf("max_age = %v, want %v", got, DefaultBundlesMaxAge)
	}
	if len(resp.Bundles) != 1 || resp.Bundles[0].Name != "reader" || resp.Bundles[0].Grants[0].Permission != "*:*:read" {
		t.Fatalf("bundles = %v", resp.Bundles)
	}
	if len(resp.Assignments) != 3 {
		t.Fatalf("assignments = %v", resp.Assignments)
	}
	for _, a := range resp.Assignments {
		for _, p := range a.Principals {
			if strings.HasPrefix(p, "role:") {
				t.Fatalf("assignment %s sends role principal %q", a.Id, p)
			}
		}
	}
	rev := findAssignment(resp, "rev-read")
	if !slices.Equal(rev.Principals, []string{"rev1"}) {
		t.Fatalf("role principals = %v, want [rev1]", rev.Principals)
	}
	if rev.Description != "Role reviewer: reviewers read" {
		t.Fatalf("role description = %q", rev.Description)
	}
	team := findAssignment(resp, "flow-read")
	if !slices.Equal(team.Principals, []string{"team:flow"}) || team.Scope["repo"] != "flow*" {
		t.Fatalf("team assignment = %v", team)
	}
	if a := findAssignment(resp, "agent-read"); !slices.Equal(a.Principals, []string{"rev2"}) {
		t.Fatalf("agent assignment = %v", a)
	}

	// policy:read holders may read it too, and see the same version.
	if again := e.mustGet("rita"); again.Version != resp.Version {
		t.Fatalf("version changed without a change: %s != %s", again.Version, resp.Version)
	}

	// A new holder changes the version; removing it restores the old one.
	e.setRoles("rev2", "role-reviewer")
	added := e.mustGet("svc")
	if added.Version == resp.Version {
		t.Fatal("version unchanged after a role holder was added")
	}
	if p := findAssignment(added, "rev-read").Principals; !slices.Equal(p, []string{"rev1", "rev2"}) {
		t.Fatalf("role principals = %v, want [rev1 rev2]", p)
	}
	e.setRoles("rev2")
	removed := e.mustGet("svc")
	if removed.Version == added.Version {
		t.Fatal("version unchanged after a role holder was removed")
	}
	if removed.Version != resp.Version {
		t.Fatalf("version %s differs from the equal earlier state %s", removed.Version, resp.Version)
	}
}

func TestSharedBundles_MaxAgeAndEmpty(t *testing.T) {
	e := newSharedBundlesEnv(t, 5*time.Minute)
	resp := e.mustGet("svc")
	if got := resp.MaxAge.AsDuration(); got != 5*time.Minute {
		t.Fatalf("max_age = %v", got)
	}
	if len(resp.Bundles) != 0 || len(resp.Assignments) != 0 || resp.Version == "" {
		t.Fatalf("resp = %v", resp)
	}
}

func TestSharedBundles_Auth(t *testing.T) {
	e := newSharedBundlesEnv(t, 0)
	if code, _ := e.get(""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d, want 401", code)
	}
	if code, _ := e.get("nora"); code != http.StatusForbidden {
		t.Fatalf("nora = %d, want 403", code)
	}
}
