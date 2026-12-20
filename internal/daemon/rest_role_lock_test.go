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
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

type roleLockEnv struct {
	t            *testing.T
	srv          *http.Server
	teamA, teamB string
}

func (e *roleLockEnv) do(method, path, token string, body any) (int, map[string]any, string) {
	e.t.Helper()
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out, rr.Body.String()
}

func (e *roleLockEnv) want(code int, method, path, token string, body any, contains ...string) map[string]any {
	e.t.Helper()
	got, out, raw := e.do(method, path, token, body)
	if got != code {
		e.t.Fatalf("%s %s as %s = %d, want %d: %s", method, path, token, got, code, raw)
	}
	for _, c := range contains {
		if !strings.Contains(raw, c) {
			e.t.Fatalf("%s %s as %s: %q does not mention %q", method, path, token, raw, c)
		}
	}
	return out
}

func newRoleLockEnv(t *testing.T, store domain.Store) *roleLockEnv {
	t.Helper()
	ctx := context.Background()
	e := &roleLockEnv{t: t}
	for _, n := range []string{"team-a", "team-b"} {
		tm := &domain.Team{ID: NewID("tm"), Name: n}
		if err := store.CreateTeam(ctx, tm); err != nil {
			t.Fatal(err)
		}
		if n == "team-a" {
			e.teamA = tm.ID
		} else {
			e.teamB = tm.ID
		}
	}
	pol := filepath.Join(t.TempDir(), "permissions.hujson")
	if err := os.WriteFile(pol, []byte(`{
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["lead-a", "lead-b", "locker-a", "mgr-a"], "capabilities": ["role:read"]},
	    {"team": "team-a", "principals": ["lead-a"], "capabilities": ["role:write"]},
	    {"team": "team-b", "principals": ["lead-b"], "capabilities": ["role:write"]},
	    {"team": "team-a", "principals": ["locker-a"], "capabilities": ["role:write", "role:lock"]},
	    {"team": "team-a", "principals": ["mgr-a"], "capabilities": ["team:manage", "role:write"]},
	    {"team": "*", "principals": ["scoped"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["lead-ab"], "capabilities": ["role:read", "role:write"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, err := policy.NewReloader(ctx, pol, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rel.Close() })
	id := func(name string, scopes ...string) hiveauth.Identity {
		return hiveauth.Identity{Subject: name, Username: name, AuthMethod: "oidc", Scopes: scopes}
	}
	validator := mapTokenValidator{
		"admin":        {Subject: "adm", Username: "adm", Groups: []string{"admin"}, AuthMethod: "oidc"},
		"lead-a":       id("lead-a"),
		"lead-b":       id("lead-b"),
		"lead-ab":      id("lead-ab"),
		"mgr-a":        id("mgr-a"),
		"locker-a":     id("locker-a"),
		"scoped-write": id("scoped", "role:read", "role:write"),
		"scoped-lock":  id("scoped", "role:read", "role:write", "role:lock"),
	}
	health := NewHealthService()
	e.srv = NewServer(ServerConfig{
		OIDCValidator: validator, Policy: rel, Health: health, Store: store,
		Provisioning: NewProvisioningService(store, health, 10),
	})
	return e
}

func TestRoleOwnerAndLock(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newRoleLockEnv(t, store)
		role := func(name, owner string) string {
			out := e.want(http.StatusCreated, "POST", "/v1/roles", "admin", map[string]string{"name": name, "owner_team_id": owner})
			return out["ID"].(string)
		}
		ra, rb, free := role("r-a", e.teamA), role("r-b", e.teamB), role("r-free", "")
		put := func(id, token string) (int, string) {
			code, _, raw := e.do("PUT", "/v1/roles/"+id, token, map[string]string{"name": "x-" + id, "parent_id": ""})
			return code, raw
		}

		t.Run("lead edits own team's role and documents only", func(t *testing.T) {
			e.want(200, "PUT", "/v1/roles/"+ra, "lead-a", map[string]string{"name": "r-a2", "parent_id": ""})
			doc := e.want(201, "POST", "/v1/roles/"+ra+"/documents", "lead-a", map[string]string{"title": "t", "content": "c"})
			e.want(200, "PUT", "/v1/documents/"+doc["ID"].(string), "lead-a", map[string]string{"title": "t2", "content": "c2"})
			e.want(204, "DELETE", "/v1/documents/"+doc["ID"].(string), "lead-a", nil)
			e.want(403, "PUT", "/v1/roles/"+rb, "lead-a", map[string]string{"name": "z", "parent_id": ""}, "role:write", "team-b")
			e.want(403, "PUT", "/v1/roles/"+free, "lead-a", map[string]string{"name": "z", "parent_id": ""}, "role:write", "all teams")
			e.want(403, "DELETE", "/v1/roles/"+free, "lead-a", nil)
			e.want(403, "POST", "/v1/roles/"+free+"/documents", "lead-a", map[string]string{"title": "t", "content": "c"})
			e.want(403, "POST", "/v1/roles/"+rb+"/documents", "lead-a", map[string]string{"title": "t", "content": "c"})
			bdoc := e.want(201, "POST", "/v1/roles/"+rb+"/documents", "admin", map[string]string{"title": "t", "content": "c"})
			e.want(403, "PUT", "/v1/documents/"+bdoc["ID"].(string), "lead-a", map[string]string{"title": "t2", "content": "c2"})
			e.want(403, "DELETE", "/v1/documents/"+bdoc["ID"].(string), "lead-a", nil)
		})

		t.Run("creating", func(t *testing.T) {
			e.want(201, "POST", "/v1/roles", "lead-a", map[string]string{"name": "new-a", "owner_team_id": e.teamA})
			e.want(403, "POST", "/v1/roles", "lead-a", map[string]string{"name": "new-b", "owner_team_id": e.teamB})
			e.want(403, "POST", "/v1/roles", "lead-a", map[string]string{"name": "new-none"})
			e.want(403, "POST", "/v1/roles", "lead-a", map[string]string{"name": "new-locked", "owner_team_id": e.teamA, "lock": "locked"}, "role:lock")
			// An unlocked role is exempt from its team's lock, so it takes role:lock, also while the team isn't locked.
			e.want(403, "POST", "/v1/roles", "lead-a", map[string]string{"name": "new-open", "owner_team_id": e.teamA, "lock": "unlocked"}, "role:lock")
			e.want(201, "POST", "/v1/roles", "locker-a", map[string]string{"name": "new-open", "owner_team_id": e.teamA, "lock": "unlocked"})
			e.want(404, "POST", "/v1/roles", "admin", map[string]string{"name": "new-typo", "owner_team_id": "tm_nope"})
			e.want(403, "POST", "/v1/base-prompts", "lead-a", map[string]any{"name": "bp", "content": "x", "provider_pattern": "*", "runtime_pattern": "*", "model_pattern": "*"})
		})

		t.Run("locked by role, unlocked in a locked team, by team", func(t *testing.T) {
			e.want(403, "PUT", "/v1/roles/"+ra+"/lock", "lead-a", map[string]string{"lock": "locked"}, "role:lock")
			out := e.want(200, "PUT", "/v1/roles/"+ra+"/lock", "locker-a", map[string]string{"lock": "locked"})
			if out["locked"] != true || out["lock"] != "locked" || out["owner_team_id"] != e.teamA {
				t.Fatalf("role answer: %v", out)
			}
			code, raw := put(ra, "lead-a")
			if code != 403 || !strings.Contains(raw, "role:lock") || !strings.Contains(raw, "locked") {
				t.Fatalf("locked role edit by lead: %d %s", code, raw)
			}
			doc := e.want(403, "POST", "/v1/roles/"+ra+"/documents", "lead-a", map[string]string{"title": "t", "content": "c"}, "role:lock")
			_ = doc
			e.want(201, "POST", "/v1/roles/"+ra+"/documents", "locker-a", map[string]string{"title": "t", "content": "c"})
			e.want(403, "PUT", "/v1/roles/"+ra+"/owner", "lead-a", map[string]string{"owner_team_id": ""})
			e.want(403, "DELETE", "/v1/roles/"+ra, "lead-a", nil, "role:lock")
			e.want(200, "PUT", "/v1/roles/"+ra+"/lock", "locker-a", map[string]string{"lock": "inherit"})
			e.want(200, "PUT", "/v1/roles/"+ra, "lead-a", map[string]string{"name": "r-a3", "parent_id": ""})

			// team lock: only role:lock holders for the team change it.
			e.want(403, "PATCH", "/v1/teams/"+e.teamA, "mgr-a", map[string]any{"roles_locked": true}, "role:lock")
			team := e.want(200, "PATCH", "/v1/teams/"+e.teamA, "admin", map[string]any{"roles_locked": true})
			if team["roles_locked"] != true {
				t.Fatalf("team answer: %v", team)
			}
			got := e.want(200, "GET", "/v1/roles/"+ra, "lead-a", nil)
			if got["locked"] != true || !strings.Contains(got["locked_reason"].(string), "team-a") {
				t.Fatalf("role in locked team: %v", got)
			}
			if code, _ := put(ra, "lead-a"); code != 403 {
				t.Fatalf("lead edit in locked team = %d", code)
			}
			e.want(200, "PUT", "/v1/roles/"+ra, "locker-a", map[string]string{"name": "r-a4", "parent_id": ""})
			// a role unlocked in a locked team is open again
			e.want(403, "PUT", "/v1/roles/"+ra+"/lock", "lead-a", map[string]string{"lock": "unlocked"}, "role:lock")
			e.want(200, "PUT", "/v1/roles/"+ra+"/lock", "locker-a", map[string]string{"lock": "unlocked"})
			e.want(200, "PUT", "/v1/roles/"+ra, "lead-a", map[string]string{"name": "r-a5", "parent_id": ""})
			// the team lock itself needs role:lock
			e.want(200, "PATCH", "/v1/teams/"+e.teamA, "admin", map[string]any{"roles_locked": false})
			e.want(200, "PUT", "/v1/roles/"+ra+"/lock", "locker-a", map[string]string{"lock": "inherit"})
		})

		t.Run("a role without an owner can be locked", func(t *testing.T) {
			e.want(200, "PUT", "/v1/roles/"+free+"/lock", "admin", map[string]string{"lock": "locked"})
			e.want(200, "GET", "/v1/roles/"+free, "lead-a", nil)
			e.want(403, "PUT", "/v1/roles/"+free, "scoped-write", map[string]string{"name": "f2", "parent_id": ""}, "role:lock")
			e.want(200, "PUT", "/v1/roles/"+free, "scoped-lock", map[string]string{"name": "f2", "parent_id": ""})
			e.want(200, "PUT", "/v1/roles/"+free+"/lock", "scoped-lock", map[string]string{"lock": "inherit"})
			e.want(200, "PUT", "/v1/roles/"+free, "scoped-write", map[string]string{"name": "f3", "parent_id": ""})
		})

		t.Run("team lock needs role:lock", func(t *testing.T) {
			// a team manager without role:lock can still rename the team.
			e.want(200, "PATCH", "/v1/teams/"+e.teamA, "mgr-a", map[string]any{"display_name": "A"})
			e.want(403, "PATCH", "/v1/teams/"+e.teamA, "locker-a", map[string]any{"roles_locked": true})
		})

		t.Run("owner change", func(t *testing.T) {
			e.want(403, "PUT", "/v1/roles/"+ra+"/owner", "lead-a", map[string]string{"owner_team_id": e.teamB}, "role:write")
			e.want(403, "PUT", "/v1/roles/"+ra+"/owner", "lead-a", map[string]string{"owner_team_id": ""}, "role:write")
			e.want(403, "PUT", "/v1/roles/"+free+"/owner", "lead-a", map[string]string{"owner_team_id": e.teamA}, "role:write")
			out := e.want(200, "PUT", "/v1/roles/"+ra+"/owner", "admin", map[string]string{"owner_team_id": e.teamB})
			if out["owner_team_id"] != e.teamB {
				t.Fatalf("owner: %v", out)
			}
			e.want(200, "PUT", "/v1/roles/"+ra+"/owner", "admin", map[string]string{"owner_team_id": e.teamA})
			e.want(404, "PUT", "/v1/roles/"+ra+"/owner", "admin", map[string]string{"owner_team_id": "tm_nope"})
		})

		t.Run("a move into a team respects its lock", func(t *testing.T) {
			mv := role("r-move", e.teamB)
			move := func(code int, token, to string, contains ...string) {
				t.Helper()
				e.want(code, "PUT", "/v1/roles/"+mv+"/owner", token, map[string]string{"owner_team_id": to}, contains...)
			}
			e.want(200, "PUT", "/v1/roles/"+mv+"/lock", "admin", map[string]string{"lock": "unlocked"})
			move(403, "lead-ab", e.teamA, "role:lock")
			e.want(200, "PUT", "/v1/roles/"+mv+"/lock", "admin", map[string]string{"lock": "inherit"})
			e.want(200, "PATCH", "/v1/teams/"+e.teamA, "admin", map[string]any{"roles_locked": true})
			move(403, "lead-ab", e.teamA, "role:lock")
			e.want(403, "POST", "/v1/roles", "lead-ab", map[string]string{"name": "in-locked", "owner_team_id": e.teamA}, "role:lock")
			e.want(403, "POST", "/v1/roles", "lead-ab", map[string]string{"name": "in-locked", "owner_team_id": e.teamA, "lock": "unlocked"}, "role:lock")
			e.want(200, "PATCH", "/v1/teams/"+e.teamA, "admin", map[string]any{"roles_locked": false})
			move(200, "lead-ab", e.teamA)
			e.want(204, "DELETE", "/v1/roles/"+mv, "lead-a", nil)
		})

		t.Run("restoring a role document respects owner and lock", func(t *testing.T) {
			rr := role("r-restore", e.teamA)
			id := e.want(201, "POST", "/v1/roles/"+rr+"/documents", "lead-a", map[string]string{"title": "t", "content": "v1"})["ID"].(string)
			e.want(200, "PUT", "/v1/documents/"+id, "lead-a", map[string]string{"title": "t", "content": "v2"})
			restore := func(code int, token string, contains ...string) {
				t.Helper()
				e.want(code, "POST", "/v1/documents/"+id+"/revisions/1/restore", token, nil, contains...)
			}
			restore(200, "lead-a")
			restore(403, "lead-b", "role:write")
			e.want(200, "PUT", "/v1/roles/"+rr+"/lock", "locker-a", map[string]string{"lock": "locked"})
			restore(403, "lead-a", "role:lock")
			restore(200, "locker-a")
			// A deleted document doesn't come back around the lock either.
			e.want(204, "DELETE", "/v1/documents/"+id, "locker-a", nil)
			restore(403, "lead-a", "role:lock")
			e.want(404, "GET", "/v1/documents/"+id, "admin", nil)
			restore(200, "locker-a")
			// Owning a role doesn't allow purging its history.
			e.want(403, "POST", "/v1/document-revisions/purge", "lead-a", map[string]any{"target": map[string]any{"role": rr}, "keep_last": 1})
			e.want(204, "DELETE", "/v1/roles/"+rr, "admin", nil)
		})

		t.Run("parents", func(t *testing.T) {
			// a role of team A cannot be the parent of a role of team B or of none
			e.want(422, "PUT", "/v1/roles/"+rb, "admin", map[string]string{"name": "r-b", "parent_id": ra})
			e.want(422, "PUT", "/v1/roles/"+free, "admin", map[string]string{"name": "f3", "parent_id": ra})
			e.want(422, "POST", "/v1/roles", "admin", map[string]string{"name": "kid", "parent_id": ra, "owner_team_id": e.teamB})
			// but an unowned parent is always fine
			e.want(200, "PUT", "/v1/roles/"+ra, "lead-a", map[string]string{"name": "r-a5", "parent_id": free})
			e.want(201, "POST", "/v1/roles", "lead-a", map[string]string{"name": "kid-a", "parent_id": ra, "owner_team_id": e.teamA})
			// owning a parent with another team's child is refused
			e.want(422, "PUT", "/v1/roles/"+ra+"/owner", "admin", map[string]string{"owner_team_id": e.teamB})
		})

		t.Run("deleting a team that owns roles", func(t *testing.T) {
			e.want(409, "DELETE", "/v1/teams/"+e.teamB, "admin", nil, "owns")
			e.want(204, "DELETE", "/v1/roles/"+rb, "admin", nil)
		})
	})
}
