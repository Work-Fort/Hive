// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Work-Fort/Proto/wire"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// newBundleRightsServer: "alice" holds policy:admin and policy:manage,
// "mia" policy:manage and "rita" policy:read on every team (alice and mia
// too); "alice-read" and "alice-manage" are alice through API keys scoped
// to policy:read and to policy:read plus policy:manage; "svc" holds team:read. Agents of
// team flow: "tess" holds policy:manage on its own team ("self"), "fay" on
// team flow ("flow"), "sam" gets policy:manage from a bundle assigned with
// scope {team: "*"}, "otto" from a bundle assigned with no scope.
func newBundleRightsServer(t *testing.T) *bundleTestServer {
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
	for _, a := range []string{"tess", "fay", "sam", "otto"} {
		if err := store.CreateAgent(ctx, &domain.Agent{ID: a, Name: a, TeamID: "team_flow"}); err != nil {
			t.Fatalf("create agent: %v", err)
		}
	}

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "hive": [
	    {"team": "*", "principals": ["alice"], "capabilities": ["policy:admin"]},
	    {"team": "*", "principals": ["mia", "alice"], "capabilities": ["policy:manage"]},
	    {"team": "*", "principals": ["alice", "mia", "rita", "tess", "fay", "sam", "otto"], "capabilities": ["policy:read"]},
	    {"team": "*", "principals": ["svc"], "capabilities": ["team:read"]},
	    {"team": "self", "principals": ["tess"], "capabilities": ["policy:manage"]},
	    {"team": "flow", "principals": ["fay"], "capabilities": ["policy:manage"]},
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

	validator := mapTokenValidator{}
	for _, u := range []string{"alice", "mia", "rita"} {
		validator[u] = hiveauth.Identity{Subject: u, Username: u, AuthMethod: "oidc"}
	}
	validator["alice-read"] = hiveauth.Identity{Subject: "alice", Username: "alice", AuthMethod: "oidc", Scopes: []string{"policy:read"}}
	validator["alice-manage"] = hiveauth.Identity{Subject: "alice", Username: "alice", AuthMethod: "oidc", Scopes: []string{"policy:read", "policy:manage"}}
	for _, a := range []string{"svc", "tess", "fay", "sam", "otto"} {
		validator[a] = hiveauth.Identity{Subject: a, Username: a, AuthMethod: "mtls"}
	}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator: validator, Policy: rel, Health: health, Store: store,
		Provisioning: NewProvisioningService(store, health, 10),
	})
	s := &bundleTestServer{t: t, srv: srv}

	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", grantsBody("reader", "*:*:read"))
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", grantsBody("admins", "policy:admin"))
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", grantsBody("managers", "policy:manage"))
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"id": "sam-manages", "bundle": "managers", "principals": []string{"sam"}, "scope": map[string]string{"team": "*"},
	})
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"id": "otto-manages", "bundle": "managers", "principals": []string{"otto"},
	})
	return s
}

// bundleCanReplace maps bundle names to their can_replace in a listing.
func bundleCanReplace(t *testing.T, list map[string]any) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, raw := range list["bundles"].([]any) {
		b := raw.(map[string]any)
		v, present := b["can_replace"]
		if present && v != true {
			t.Errorf("bundle %v: can_replace = %v; a false value must be left out", b["name"], v)
		}
		out[b["name"].(string)] = v == true
	}
	return out
}

func (s *bundleTestServer) getShared(user string) (*policyv1.ListBundlesResponse, map[string]any) {
	s.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/v1/policy/shared/bundles", nil)
	r.Header.Set("Authorization", "Bearer "+user)
	rr := httptest.NewRecorder()
	s.srv.Handler.ServeHTTP(rr, r)
	if rr.Code != http.StatusOK {
		s.t.Fatalf("GET shared bundles as %s = %d: %s", user, rr.Code, rr.Body.String())
	}
	resp := &policyv1.ListBundlesResponse{}
	if err := wire.Unmarshal(rr.Body.Bytes(), resp); err != nil {
		s.t.Fatalf("decode ListBundlesResponse: %v: %s", err, rr.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		s.t.Fatal(err)
	}
	return resp, raw
}

func TestBundleRights_ListGetAndShared(t *testing.T) {
	s := newBundleRightsServer(t)
	type want struct {
		create            bool
		reader, admins    bool // can_replace of each bundle
		writeOK, adminOK  bool // what the writes actually do
		listsManagement   bool
		readsSharedBundle bool
	}
	cases := map[string]want{
		// policy:read only: reads, never saves.
		"rita": {listsManagement: true, readsSharedBundle: true},
		// team:read only (Scope's case): sees shared bundles, never saves.
		"svc": {readsSharedBundle: true},
		// policy:manage on every team: ordinary bundles, not privileged ones.
		"mia": {create: true, reader: true, writeOK: true, listsManagement: true, readsSharedBundle: true},
		// policy:manage on its own team only: Hive's bundles belong to no
		// team, so the writes refuse it and it gets false everywhere.
		"tess": {listsManagement: true, readsSharedBundle: true},
		"fay":  {listsManagement: true, readsSharedBundle: true},
		// policy:manage from a bundle assigned with team "*": unscoped.
		"sam":  {create: true, reader: true, writeOK: true, listsManagement: true, readsSharedBundle: true},
		"otto": {create: true, reader: true, writeOK: true, listsManagement: true, readsSharedBundle: true},
		// policy:admin: everything.
		"alice": {create: true, reader: true, admins: true, writeOK: true, adminOK: true, listsManagement: true, readsSharedBundle: true},
	}
	var version string
	for user, w := range cases {
		t.Run(user, func(t *testing.T) {
			if w.listsManagement {
				list := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", user, nil)
				if got := list["can_create"] == true; got != w.create {
					t.Errorf("list can_create = %v, want %v", list["can_create"], w.create)
				}
				if _, present := list["can_create"]; present && !w.create {
					t.Errorf("a false can_create must be left out: %v", list)
				}
				got := bundleCanReplace(t, list)
				if got["reader"] != w.reader || got["admins"] != w.admins {
					t.Errorf("list can_replace = %v, want reader=%v admins=%v", got, w.reader, w.admins)
				}
				for name, wantReplace := range map[string]bool{"reader": w.reader, "admins": w.admins} {
					one := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/"+name, user, nil)
					if (one["can_replace"] == true) != wantReplace {
						t.Errorf("get %s can_replace = %v, want %v", name, one["can_replace"], wantReplace)
					}
				}
			}
			if w.readsSharedBundle {
				resp, raw := s.getShared(user)
				if version == "" {
					version = resp.Version
				} else if resp.Version != version {
					t.Errorf("version = %q, want %q for every caller", resp.Version, version)
				}
				if got := raw["can_create"] == true; got != w.create {
					t.Errorf("shared can_create = %v, want %v", raw["can_create"], w.create)
				}
				if _, present := raw["can_create"]; present && !w.create {
					t.Errorf("a false can_create must be left out: %v", raw["can_create"])
				}
				got := bundleCanReplace(t, raw)
				if got["reader"] != w.reader || got["admins"] != w.admins {
					t.Errorf("shared can_replace = %v, want reader=%v admins=%v", got, w.reader, w.admins)
				}
				if len(resp.Bundles) != 3 {
					t.Errorf("shared bundles = %d, want 3", len(resp.Bundles))
				}
			}

			// The fields agree with what a save actually does.
			wantCode := func(ok bool, okCode int) int {
				if ok {
					return okCode
				}
				return http.StatusForbidden
			}
			s.expect(wantCode(w.writeOK, http.StatusOK), http.MethodPut, "/v1/policy/bundles/reader", user, grantsBody("reader", "*:*:read"))
			s.expect(wantCode(w.adminOK, http.StatusOK), http.MethodPut, "/v1/policy/bundles/admins", user, grantsBody("admins", "policy:admin"))
		})
	}
}

func TestBundleRights_WriteResponses(t *testing.T) {
	s := newBundleRightsServer(t)
	out := s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("writer", "*:*:write"))
	if out["can_replace"] != true {
		t.Errorf("create as policy:manage: can_replace = %v", out["can_replace"])
	}
	out = s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/writer", "mia", grantsBody("writer", "*:*:write", "*:*:read"))
	if out["can_replace"] != true {
		t.Errorf("update as policy:manage: can_replace = %v", out["can_replace"])
	}
	out = s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/admins", "alice", grantsBody("admins", "policy:admin"))
	if out["can_replace"] != true {
		t.Errorf("update privileged as policy:admin: can_replace = %v", out["can_replace"])
	}
}

func TestBundleRights_APIKeyScopeNarrows(t *testing.T) {
	s := newBundleRightsServer(t)
	// alice through keys narrowed to policy:read and to policy:manage: the
	// fields follow what the key lets the writes do.
	cases := map[string]struct{ create, reader, admins bool }{
		"alice-read":   {},
		"alice-manage": {create: true, reader: true},
	}
	for user, w := range cases {
		list := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", user, nil)
		if (list["can_create"] == true) != w.create {
			t.Errorf("%s: can_create = %v, want %v", user, list["can_create"], w.create)
		}
		got := bundleCanReplace(t, list)
		if got["reader"] != w.reader || got["admins"] != w.admins {
			t.Errorf("%s: can_replace = %v, want reader=%v admins=%v", user, got, w.reader, w.admins)
		}
		wantCode := http.StatusForbidden
		if w.reader {
			wantCode = http.StatusOK
		}
		s.expect(wantCode, http.MethodPut, "/v1/policy/bundles/reader", user, grantsBody("reader", "*:*:read"))
		s.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/admins", user, grantsBody("admins", "policy:admin"))
	}
}

// A bundle read with GET by a caller who may save it can be saved back
// unchanged: POST and PUT read workfort.policy.v1 Create/UpdateBundleRequest,
// which ignore can_replace, privileged, revision and other unknown fields.
func TestBundleRights_ReadEditSaveRoundTrip(t *testing.T) {
	s := newBundleRightsServer(t)
	for user, name := range map[string]string{"mia": "reader", "alice": "admins"} {
		got := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/"+name, user, nil)
		if got["can_replace"] != true {
			t.Fatalf("%s GET %s: can_replace = %v, want true", user, name, got["can_replace"])
		}
		s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/"+name, user, got)
	}
	got := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/reader", "mia", nil)
	got["name"] = "reader-copy"
	created := s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", got)
	if created["name"] != "reader-copy" || created["can_replace"] != true {
		t.Errorf("POST copy: got %v", created)
	}
	// can_replace sent by a caller who may not save grants nothing.
	got["name"] = "reader"
	got["can_replace"] = true
	s.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/reader", "rita", got)
	got["bogus"] = true
	s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/reader", "mia", got)
}

// can_create matches what a create does for the same caller.
func TestBundleRights_CanCreateMatchesCreate(t *testing.T) {
	s := newBundleRightsServer(t)
	for user, want := range map[string]bool{"alice": true, "mia": true, "rita": false, "alice-read": false} {
		list := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", user, nil)
		if (list["can_create"] == true) != want {
			t.Errorf("%s: can_create = %v, want %v", user, list["can_create"], want)
		}
		code := http.StatusForbidden
		if want {
			code = http.StatusCreated
		}
		s.expect(code, http.MethodPost, "/v1/policy/bundles", user, grantsBody("new-"+user, "*:*:read"))
	}
}
