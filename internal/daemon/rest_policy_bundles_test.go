// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

type bundleTestServer struct {
	t   *testing.T
	srv *http.Server
}

func newBundleTestServer(t *testing.T) *bundleTestServer {
	t.Helper()
	store, err := openTestStore(t)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return newBundleTestServerWith(t, store, nil)
}

// newBundleTestServerWith serves store with the given bundle rules (nil =
// Hive's defaults).
func newBundleTestServerWith(t *testing.T, store domain.Store, rules *policy.BundleRules) *bundleTestServer {
	t.Helper()

	polPath := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {"admins": ["alice"], "managers": ["mia"], "readers": ["rita"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admins"], "capabilities": ["policy:admin"]},
	    {"team": "*", "principals": ["group:managers"], "capabilities": ["policy:manage"]},
	    {"team": "*", "principals": ["group:readers"], "capabilities": ["policy:read"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rel, err := policy.NewReloader(ctx, polPath, time.Hour)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	t.Cleanup(func() { rel.Close() })

	validator := mapTokenValidator{}
	for _, u := range []string{"alice", "mia", "rita", "nora"} {
		validator[u] = hiveauth.Identity{Subject: u, Username: u, AuthMethod: "oidc"}
	}
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator: validator, Policy: rel, Health: health, Store: store, BundleRules: rules,
		Provisioning: NewProvisioningService(store, health, 10),
	})
	return &bundleTestServer{t: t, srv: srv}
}

func (s *bundleTestServer) do(method, path, user string, body any) (int, map[string]any, http.Header) {
	s.t.Helper()
	var r *http.Request
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		r = httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.Header.Set("Authorization", "Bearer "+user)
	rr := httptest.NewRecorder()
	s.srv.Handler.ServeHTTP(rr, r)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out, rr.Header()
}

func (s *bundleTestServer) expect(want int, method, path, user string, body any) map[string]any {
	s.t.Helper()
	code, out, _ := s.do(method, path, user, body)
	if code != want {
		s.t.Fatalf("%s %s as %s = %d, want %d: %v", method, path, user, code, want, out)
	}
	return out
}

func grantsBody(name string, perms ...string) map[string]any {
	grants := []map[string]any{}
	for _, p := range perms {
		grants = append(grants, map[string]any{"permission": p})
	}
	return map[string]any{"name": name, "label": strings.ToUpper(name), "grants": grants}
}

func TestPolicyBundles_CRUDAndRevision(t *testing.T) {
	s := newBundleTestServer(t)

	list := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", "rita", nil)
	rev0 := list["revision"].(float64)
	if b := list["bundles"].([]any); len(b) != 0 {
		t.Fatalf("bundles = %v", b)
	}

	revHeader := func(h http.Header) float64 {
		v, err := strconv.ParseFloat(h.Get("X-Bundles-Revision"), 64)
		if err != nil {
			t.Fatalf("X-Bundles-Revision %q: %v", h.Get("X-Bundles-Revision"), err)
		}
		return v
	}

	code, out, h := s.do(http.MethodPost, "/v1/policy/bundles", "mia", map[string]any{
		"name": "reader", "label": "Reader",
		"grants": []map[string]any{
			{"permission": "*:*:read"},
			{"permission": "role:read"}, // alias of hive:role:read
			{"permission": "combine:repo:write", "scope": map[string]string{"repo": "proto"}},
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, out)
	}
	if out["privileged"] == true {
		t.Errorf("reader marked privileged: %v", out)
	}
	if g := out["grants"].([]any)[1].(map[string]any)["permission"]; g != "hive:role:read" {
		t.Errorf("alias not canonicalized: %v", g)
	}
	rev1 := revHeader(h)
	if rev1 <= rev0 {
		t.Errorf("create: revision %v did not increase past %v", rev1, rev0)
	}

	s.expect(http.StatusConflict, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	got := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/reader", "rita", nil)
	if got["label"] != "Reader" || len(got["grants"].([]any)) != 3 {
		t.Errorf("get = %v", got)
	}
	s.expect(http.StatusNotFound, http.MethodGet, "/v1/policy/bundles/missing", "rita", nil)

	code, out, h = s.do(http.MethodPut, "/v1/policy/bundles/reader", "mia", grantsBody("reader", "*:*:read"))
	if code != http.StatusOK || len(out["grants"].([]any)) != 1 {
		t.Fatalf("update = %d %v", code, out)
	}
	rev2 := revHeader(h)
	if rev2 <= rev1 {
		t.Errorf("update: revision %v did not increase past %v", rev2, rev1)
	}
	s.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/policy/bundles/reader", "mia", grantsBody("other", "*:*:read"))
	s.expect(http.StatusNotFound, http.MethodPut, "/v1/policy/bundles/missing", "mia", grantsBody("missing", "*:*:read"))

	// Assignments.
	a := s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"bundle": "reader", "principals": []string{"team:core"}, "scope": map[string]string{"repo": "hive"}, "description": "core",
	})
	id, _ := a["id"].(string)
	if id == "" {
		t.Fatalf("assignment without id: %v", a)
	}
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"id": "leads-read", "bundle": "reader", "principals": []string{"role:lead"},
	})
	s.expect(http.StatusConflict, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"id": "leads-read", "bundle": "reader", "principals": []string{"role:lead"},
	})
	s.expect(http.StatusNotFound, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"bundle": "missing", "principals": []string{"agent-x"},
	})
	listA := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/assignments", "rita", nil)
	if n := len(listA["assignments"].([]any)); n != 2 {
		t.Errorf("assignments = %d", n)
	}
	upd := s.expect(http.StatusOK, http.MethodPut, "/v1/policy/assignments/leads-read", "mia", map[string]any{
		"bundle": "reader", "principals": []string{"agent-x"},
	})
	if p := upd["principals"].([]any); len(p) != 1 || p[0] != "agent-x" {
		t.Errorf("update assignment = %v", upd)
	}
	s.expect(http.StatusOK, http.MethodGet, "/v1/policy/assignments/leads-read", "rita", nil)

	// A bundle with assignments can't be deleted.
	s.expect(http.StatusConflict, http.MethodDelete, "/v1/policy/bundles/reader", "mia", nil)
	s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/"+id, "mia", nil)
	s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/leads-read", "mia", nil)
	s.expect(http.StatusNotFound, http.MethodDelete, "/v1/policy/assignments/leads-read", "mia", nil)
	code, _, h = s.do(http.MethodDelete, "/v1/policy/bundles/reader", "mia", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete bundle = %d", code)
	}
	if rev := revHeader(h); rev <= rev2 {
		t.Errorf("delete: revision %v did not increase past %v", rev, rev2)
	}
	final := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", "rita", nil)
	if final["revision"].(float64) != revHeader(h) {
		t.Errorf("list revision %v != last write %v", final["revision"], revHeader(h))
	}
}

func TestPolicyBundles_Validation(t *testing.T) {
	s := newBundleTestServer(t)
	bad := map[string]map[string]any{
		"no grants":           {"name": "x", "grants": []any{}},
		"bad name":            grantsBody("Bad Name", "*:*:read"),
		"bare star":           grantsBody("x", "*"),
		"action wildcard":     grantsBody("x", "combine:policy:*"),
		"partial wildcard":    grantsBody("x", "combine:re*:read"),
		"four parts":          grantsBody("x", "a:b:c:d"),
		"one part":            grantsBody("x", "read"),
		"empty part":          grantsBody("x", "combine::read"),
		"unknown hive cap":    grantsBody("x", "hive:nothing:read"),
		"unknown hive alias":  grantsBody("x", "nothing:read"),
		"hive star no action": grantsBody("x", "hive:*:fly"),
		"duplicate grant":     grantsBody("x", "*:*:read", "*:*:read"),
		"scoped privileged": {"name": "x", "grants": []map[string]any{
			{"permission": "combine:repo:forge_admin", "scope": map[string]string{"repo": "proto"}},
		}},
		"bad scope key": {"name": "x", "grants": []map[string]any{
			{"permission": "combine:repo:write", "scope": map[string]string{"Repo Name": "proto"}},
		}},
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/bundles", "alice", body)
		})
	}
	out := s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/bundles", "alice", bad["scoped privileged"])
	if !strings.Contains(out["detail"].(string), "privileged_scoped") {
		t.Errorf("scoped privileged detail = %v", out["detail"])
	}

	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", grantsBody("ok", "hive:*:read", "combine:*:write", "flow:item:read"))
	badA := map[string]map[string]any{
		"no target":    {"bundle": "ok", "principals": []string{}},
		"two targets":  {"bundle": "ok", "principals": []string{"a", "b"}},
		"group target": {"bundle": "ok", "principals": []string{"group:ops"}},
		"empty team":   {"bundle": "ok", "principals": []string{"team:"}},
		"no bundle":    {"principals": []string{"a"}},
		"bad id":       {"id": "bad id", "bundle": "ok", "principals": []string{"a"}},
		"bad scope":    {"bundle": "ok", "principals": []string{"a"}, "scope": map[string]string{"repo": " "}},
	}
	for name, body := range badA {
		t.Run("assignment "+name, func(t *testing.T) {
			s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/assignments", "alice", body)
		})
	}
}

func TestPolicyBundles_PrivilegedNeedsPolicyAdmin(t *testing.T) {
	s := newBundleTestServer(t)

	// Readers and strangers can't write; strangers can't read.
	s.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/bundles", "rita", grantsBody("x", "*:*:read"))
	s.expect(http.StatusForbidden, http.MethodGet, "/v1/policy/bundles", "nora", nil)
	s.expect(http.StatusForbidden, http.MethodGet, "/v1/policy/assignments", "nora", nil)

	privileged := []string{"hive:policy:admin", "*:policy:admin", "nexus:policy:admin", "sharkfin:policy:admin", "allot:policy:admin", "flow:policy:super_admin", "*:policy:super_admin"}
	for _, perm := range privileged {
		t.Run(perm, func(t *testing.T) {
			name := strings.NewReplacer(":", "-", "*", "all", "_", "-").Replace(perm)
			s.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody(name, perm))
			out := s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", grantsBody(name, perm))
			if out["privileged"] != true {
				t.Errorf("%s: privileged = %v", perm, out["privileged"])
			}
		})
	}
	// These only take effect without a scope, and policy:manage manages them.
	for _, perm := range []string{"policy:manage", "*:policy:manage", "combine:policy:manage", "combine:policy:admin", "flow:policy:admin", "combine:policy:read", "combine:repo:forge_admin", "combine:agent-key:manage"} {
		name := strings.NewReplacer(":", "-", "*", "every", "_", "-").Replace(perm)
		if out := s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody(name, perm)); out["privileged"] != nil {
			t.Errorf("%s: privileged = %v", perm, out["privileged"])
		}
		assignment := map[string]any{"id": name, "bundle": name, "principals": []string{"team:core"}}
		s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia", assignment)
		assignment["scope"] = map[string]string{"repo": "hive"}
		s.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/policy/assignments/"+name, "mia", assignment)
		s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/"+name, "mia", grantsBody(name, perm, "*:*:read"))
		s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/"+name, "mia", nil)
		s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/bundles/"+name, "mia", nil)
	}
	// Wildcard resources never match policy:admin.
	for _, perm := range []string{"*:*:admin", "combine:*:admin", "hive:*:admin", "*:*:read"} {
		name := strings.NewReplacer(":", "-", "*", "all").Replace(perm)
		out := s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody(name, perm))
		if out["privileged"] == true {
			t.Errorf("%s: privileged = true", perm)
		}
	}

	// policy:manage can't change, delete or assign a privileged bundle, or
	// make an ordinary bundle privileged.
	s.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/all-policy-admin", "mia", grantsBody("all-policy-admin", "*:*:read"))
	s.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/bundles/all-policy-admin", "mia", nil)
	s.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/bundles/all-all-read", "mia", grantsBody("all-all-read", "*:*:read", "*:policy:admin"))
	s.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"bundle": "all-policy-admin", "principals": []string{"team:core"},
	})

	// policy:admin may assign it, but never with a scope.
	out := s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"bundle": "all-policy-admin", "principals": []string{"team:core"}, "scope": map[string]string{"repo": "hive"},
	})
	if !strings.Contains(out["detail"].(string), "privileged_scoped") {
		t.Errorf("detail = %v", out["detail"])
	}
	// A scope whose every value is "*" counts as unscoped (policy v1);
	// "self" and "team:<pattern>" are scoped.
	for _, v := range []string{"self", "team:core", "team:*"} {
		s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
			"bundle": "all-policy-admin", "principals": []string{"team:core"}, "scope": map[string]string{"team": v},
		})
	}
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"id": "star-admins", "bundle": "all-policy-admin", "principals": []string{"team:core"}, "scope": map[string]string{"team": "*"},
	})
	s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/star-admins", "alice", nil)
	s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/bundles", "alice", map[string]any{"name": "self-admin", "grants": []map[string]any{
		{"permission": "hive:policy:admin", "scope": map[string]string{"team": "self"}},
	}})
	out = s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", map[string]any{"name": "star-admin", "grants": []map[string]any{
		{"permission": "hive:policy:admin", "scope": map[string]string{"team": "*"}},
	}})
	if out["privileged"] != true {
		t.Errorf("star-admin privileged = %v", out["privileged"])
	}
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"id": "admins", "bundle": "all-policy-admin", "principals": []string{"team:core"},
	})
	// policy:manage can't change, move or delete that assignment.
	s.expect(http.StatusForbidden, http.MethodPut, "/v1/policy/assignments/admins", "mia", map[string]any{
		"bundle": "all-all-read", "principals": []string{"team:core"},
	})
	s.expect(http.StatusForbidden, http.MethodDelete, "/v1/policy/assignments/admins", "mia", nil)

	// An ordinary bundle with a scoped assignment can't become privileged.
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"id": "scoped", "bundle": "all-all-read", "principals": []string{"agent-x"}, "scope": map[string]string{"repo": "hive"},
	})
	s.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/policy/bundles/all-all-read", "alice", grantsBody("all-all-read", "*:policy:admin"))

	s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/admins", "alice", nil)
	s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/bundles/all-policy-admin", "alice", nil)
}
