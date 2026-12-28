// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/log"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const aliceSub = "idp|alice/1"

type roleGrantEnv struct {
	*dbPolicyEnv
	teamB string
}

// forEachRoleGrantEnv has teams team-a (with an agent) and team-b.
func forEachRoleGrantEnv(t *testing.T, fn func(t *testing.T, e *roleGrantEnv)) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := &roleGrantEnv{dbPolicyEnv: newDBPolicyEnvOn(t, store, []string{"root-admin"})}
		e.teamB = e.id("/v1/teams", map[string]any{"name": "team-b"})
		fn(t, e)
	})
}

// id creates something as root and returns its ID.
func (e *roleGrantEnv) id(path string, body map[string]any) string {
	e.t.Helper()
	return decode[struct{ ID string }](e.t, e.expect(http.StatusCreated, http.MethodPost, path, "root-tok", body)).ID
}

// caller gives a new person capabilities on teams and returns their token.
func (e *roleGrantEnv) caller(name string, caps map[string][]string) string {
	e.t.Helper()
	e.tokens[name+"-tok"] = hiveauth.Identity{Subject: "sub-" + name, Username: name, AuthMethod: "oidc"}
	for team, c := range caps {
		e.grant(name, team, c...)
	}
	return name + "-tok"
}

func (e *roleGrantEnv) member(team, principal string) {
	e.t.Helper()
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+team+"/members", "root-tok",
		map[string]any{"kind": "user", "principal": principal, "username": "u"})
}

func userRole(sub, role string) string  { return "/v1/users/" + url.PathEscape(sub) + "/roles/" + role }
func teamRole(team, role string) string { return "/v1/teams/" + team + "/roles/" + role }

func (e *roleGrantEnv) root(want int, method, path string) {
	e.t.Helper()
	e.expect(want, method, path, "root-tok", nil)
}

// read returns the directory, read as Proto's type like other services do.
func (e *roleGrantEnv) read() (*hivev1.TeamDirectory, string) {
	e.t.Helper()
	rr := e.directory("root-tok", "")
	dir := &hivev1.TeamDirectory{}
	if err := wire.Unmarshal(rr.Body.Bytes(), dir); err != nil || rr.Code != http.StatusOK {
		e.t.Fatalf("directory = %d %s (%v)", rr.Code, rr.Body, err)
	}
	return dir, rr.Header().Get("ETag")
}

// holds checks the roles of a person, or an agent, on each of their entries.
func (e *roleGrantEnv) holds(principal string, entries int, want ...string) {
	e.t.Helper()
	slices.Sort(want)
	dir, _ := e.read()
	n := 0
	for _, team := range dir.GetTeams() {
		for _, m := range team.GetMembers() {
			if m.GetPrincipal() != principal {
				continue
			}
			n++
			if !slices.Equal(m.GetRoleIds(), want) {
				e.t.Errorf("%s on %s holds %v, want %v", principal, team.GetSlug(), m.GetRoleIds(), want)
			}
		}
	}
	if n != entries {
		e.t.Errorf("%s has %d entries, want %d", principal, n, entries)
	}
}

func TestRoleGrants_Authorization(t *testing.T) {
	forEachRoleGrantEnv(t, func(t *testing.T, e *roleGrantEnv) {
		a := e.teamA.ID
		owned := e.id("/v1/roles", map[string]any{"name": "owned", "owner_team_id": a})
		locked := e.id("/v1/roles", map[string]any{"name": "locked", "owner_team_id": a, "lock": "locked"})
		unowned := e.id("/v1/roles", map[string]any{"name": "unowned"})
		both := func(caps ...string) map[string][]string {
			return map[string][]string{"team-a": caps, "*": {"role:read"}}
		}
		writer := e.caller("writer", both("role:write"))
		locker := e.caller("locker", both("role:write", "role:lock"))
		lockOnly := e.caller("lockonly", both("role:lock"))
		global := e.caller("global", map[string][]string{"*": {"role:write"}})
		reader := e.caller("reader", map[string][]string{"*": {"role:read"}})
		manager := e.caller("manager", map[string][]string{"*": {"team:manage", "role:read"}})
		// Writes the roles of team-a and manages team-b, or only team-a.
		mixed := e.caller("mixed", map[string][]string{"team-a": {"role:write"}, "team-b": {"team:manage"}})
		lead := e.caller("lead", both("role:write", "team:manage"))

		for _, c := range []struct {
			token, path string
			ok          bool
			mention     string
		}{
			{writer, userRole(aliceSub, owned), true, ""},
			{global, userRole(aliceSub, owned), true, ""},
			{reader, userRole(aliceSub, owned), false, "role:write"},
			{manager, userRole(aliceSub, owned), false, "role:write"},
			{lockOnly, userRole(aliceSub, owned), false, "role:write"},
			{"agent-tok", userRole(aliceSub, owned), false, "role:write"},
			{writer, userRole(aliceSub, locked), false, "role:lock"},
			{global, userRole(aliceSub, locked), false, "role:lock"},
			{lockOnly, userRole(aliceSub, locked), false, "role:write"},
			{locker, userRole(aliceSub, locked), true, ""},
			{locker, userRole(aliceSub, unowned), false, "role:write"},
			{global, userRole(aliceSub, unowned), true, ""},

			{writer, teamRole(a, owned), false, "team:manage"},
			{global, teamRole(a, owned), false, "team:manage"},
			{manager, teamRole(a, owned), false, "role:write"},
			{reader, teamRole(a, owned), false, "role:write"},
			{lead, teamRole(a, owned), true, ""},
			{lead, teamRole(e.teamB, owned), false, "team:manage"},
			{lead, teamRole(a, locked), false, "role:lock"},
			{lead, teamRole(a, unowned), false, "role:write"},
			{mixed, teamRole(e.teamB, owned), true, ""},
			{mixed, teamRole(a, owned), false, "team:manage"},
		} {
			for _, method := range []string{http.MethodPut, http.MethodDelete} {
				want := http.StatusForbidden
				if c.ok {
					want = http.StatusNoContent
				} else if method == http.MethodDelete {
					e.root(http.StatusNoContent, http.MethodPut, c.path) // there is something to revoke
				}
				if out := e.expect(want, method, c.path, c.token, nil); !strings.Contains(string(out), c.mention) {
					t.Errorf("%s %s as %s: %s does not mention %s", method, c.path, c.token, out, c.mention)
				}
			}
			if !c.ok {
				e.root(http.StatusNoContent, http.MethodDelete, c.path)
			}
		}

		// Reading takes role:read and team:read (or team:manage).
		for _, path := range []string{"/v1/users/" + url.PathEscape(aliceSub) + "/roles", "/v1/teams/" + a + "/roles"} {
			e.expect(http.StatusOK, http.MethodGet, path, manager, nil)
			e.expect(http.StatusForbidden, http.MethodGet, path, reader, nil)
			e.expect(http.StatusForbidden, http.MethodGet, path, "agent-tok", nil)
		}
		// Only those who may write roles learn that one is missing.
		e.expect(http.StatusForbidden, http.MethodPut, userRole(aliceSub, "rl_nope"), reader, nil)
	})
}

func TestRoleGrants_Directory(t *testing.T) {
	forEachRoleGrantEnv(t, func(t *testing.T, e *roleGrantEnv) {
		a, b := e.teamA.ID, e.teamB
		e.member(a, aliceSub)
		e.member(b, aliceSub)
		e.member(a, "bob")
		parent := e.id("/v1/roles", map[string]any{"name": "parent"})
		child := e.id("/v1/roles", map[string]any{"name": "child", "parent_id": parent})
		viaB := e.id("/v1/roles", map[string]any{"name": "via-b"})
		if rr := e.directory("root-tok", ""); strings.Contains(rr.Body.String(), "role_ids") {
			t.Errorf("role_ids without grants: %s", rr.Body)
		}

		// Exact roles, the same on every entry of the person, users only.
		e.root(http.StatusNoContent, http.MethodPut, userRole(aliceSub, child))
		e.holds(aliceSub, 2, child)
		e.root(http.StatusNoContent, http.MethodPut, teamRole(b, viaB))
		e.root(http.StatusNoContent, http.MethodPut, teamRole(b, child)) // twice: also direct
		e.holds(aliceSub, 2, child, viaB)
		e.holds("bob", 1)
		e.root(http.StatusNoContent, http.MethodPut, teamRole(a, viaB))
		e.holds("bob", 1, viaB)
		e.holds(e.agentA.ID, 1)
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, userRole(e.agentA.ID, child), "root-tok", nil)

		// The lists have only what was granted there.
		names := func(path string) (out []string) {
			var recs []json.RawMessage
			if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil), &recs); err != nil {
				t.Fatal(err)
			}
			for _, raw := range recs {
				rec := &hivev1.RoleRecord{}
				if err := wire.Unmarshal(raw, rec); err != nil || rec.GetId() == "" || rec.GetLock() != "inherit" || rec.GetCreatedAt().AsTime().Year() < 2000 {
					t.Errorf("role %s read as %v (%v)", raw, rec, err)
				}
				if rec.GetName() == "child" && (rec.GetParentId() != parent || !strings.Contains(string(raw), `"ParentID":"`+parent+`"`)) {
					t.Errorf("child without its parent under the key of /v1/roles: %s", raw)
				}
				out = append(out, rec.GetName())
			}
			return out
		}
		if got := names("/v1/users/" + url.PathEscape(aliceSub) + "/roles"); !slices.Equal(got, []string{"child"}) {
			t.Errorf("roles of alice = %v", got)
		}
		if got := names("/v1/teams/" + b + "/roles"); !slices.Equal(got, []string{"child", "via-b"}) {
			t.Errorf("roles of team-b = %v", got)
		}
		if got := names("/v1/users/nobody/roles"); len(got) != 0 {
			t.Errorf("roles of nobody = %v", got)
		}
		for _, c := range []struct{ method, path string }{
			{http.MethodPut, userRole(aliceSub, "rl_nope")}, {http.MethodPut, teamRole("tm_nope", child)},
			{http.MethodDelete, userRole("bob", child)}, {http.MethodDelete, teamRole(a, child)}, {http.MethodGet, "/v1/teams/tm_nope/roles"},
		} {
			e.root(http.StatusNotFound, c.method, c.path)
		}
	})
}

// Whatever takes a role away changes the ETag, so nobody gets a 304 for a
// directory that still has it.
func TestRoleGrants_ETag(t *testing.T) {
	forEachRoleGrantEnv(t, func(t *testing.T, e *roleGrantEnv) {
		a, b := e.teamA.ID, e.teamB
		e.member(a, aliceSub)
		e.member(b, aliceSub)
		direct := e.id("/v1/roles", map[string]any{"name": "direct"})
		team := e.id("/v1/roles", map[string]any{"name": "team"})
		doomed := e.id("/v1/roles", map[string]any{"name": "doomed"})
		_, etag := e.read()
		change := func(what string, changes bool, method, path string) {
			t.Helper()
			e.root(http.StatusNoContent, method, path)
			want := http.StatusNotModified
			if changes {
				want = http.StatusOK
			}
			if rr := e.directory("root-tok", etag); rr.Code != want {
				t.Errorf("%s: If-None-Match = %d, want %d", what, rr.Code, want)
			}
			_, etag = e.read()
		}
		change("direct grant", true, http.MethodPut, userRole(aliceSub, direct))
		change("same grant", false, http.MethodPut, userRole(aliceSub, direct))
		change("team grant", true, http.MethodPut, teamRole(b, team))
		change("same team grant", false, http.MethodPut, teamRole(b, team))
		e.holds(aliceSub, 2, direct, team)
		change("direct revoke", true, http.MethodDelete, userRole(aliceSub, direct))
		e.holds(aliceSub, 2, team)
		change("team revoke", true, http.MethodDelete, teamRole(b, team))
		e.holds(aliceSub, 2)

		change("grant", true, http.MethodPut, userRole(aliceSub, doomed))
		change("grant", true, http.MethodPut, teamRole(b, doomed))
		change("role deleted", true, http.MethodDelete, "/v1/roles/"+doomed)
		e.holds(aliceSub, 2)

		change("team grant", true, http.MethodPut, teamRole(b, team))
		change("person leaves the team", true, http.MethodDelete, "/v1/teams/"+b+"/members/user/"+url.PathEscape(aliceSub))
		e.holds(aliceSub, 1)
		e.member(b, aliceSub)
		_, etag = e.read()
		e.holds(aliceSub, 2, team)
		change("team deleted", true, http.MethodDelete, "/v1/teams/"+b)
		e.holds(aliceSub, 1)
	})
}

// A role of a person carries no policy bundle that is assigned to the role.
func TestRoleGrants_GiveNoHiveRights(t *testing.T) {
	e := &roleGrantEnv{dbPolicyEnv: newDBPolicyEnv(t, []string{"root-admin"})}
	ctx := t.Context()
	role := e.id("/v1/roles", map[string]any{"name": "powerful"})
	if _, err := e.store.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "kit", Grants: []domain.BundleGrant{
		{Permission: "hive:team:read", Scope: map[string]string{"team": "*"}},
	}}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba", Bundle: "kit", Target: "role:powerful"}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	e.member(e.teamA.ID, "sub-rita")
	e.root(http.StatusNoContent, http.MethodPut, userRole("sub-rita", role))
	e.root(http.StatusNoContent, http.MethodPut, teamRole(e.teamA.ID, role))
	e.holds("sub-rita", 1, role)
	if err := e.prov.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/directory/teams", "reader-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/directory/teams", "agent-tok", nil)
	// The bundle works for an agent with the role.
	if err := e.store.SetAgentRoles(ctx, e.agentA.ID, []domain.AgentRole{{AgentID: e.agentA.ID, RoleID: role}}); err != nil {
		t.Fatal(err)
	}
	if err := e.prov.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, http.MethodGet, "/v1/directory/teams", "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/directory/teams", "reader-tok", nil)
}

func TestRoleGrants_Audit(t *testing.T) {
	e := &roleGrantEnv{dbPolicyEnv: newDBPolicyEnv(t, []string{"root-admin"})}
	role := e.id("/v1/roles", map[string]any{"name": "r"})
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for _, c := range []struct{ method, path, action, holder string }{
		{http.MethodPut, userRole("bob", role), "role.user.grant", "principal=bob"},
		{http.MethodDelete, userRole("bob", role), "role.user.revoke", "principal=bob"},
		{http.MethodPut, teamRole(e.teamA.ID, role), "role.team.grant", "team_id=" + e.teamA.ID},
		{http.MethodDelete, teamRole(e.teamA.ID, role), "role.team.revoke", "team_id=" + e.teamA.ID},
		{http.MethodDelete, "/v1/roles/" + role, "role.delete", ""},
	} {
		buf.Reset()
		e.root(http.StatusNoContent, c.method, c.path)
		for _, want := range []string{"action=" + c.action, "actor=root-admin", "role_id=" + role, c.holder} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("%s %s: audit log %q lacks %q", c.method, c.path, buf.String(), want)
			}
		}
	}
}
