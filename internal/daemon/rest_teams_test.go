// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

func (e *dbPolicyEnv) grant(principal, team string, caps ...string) {
	e.t.Helper()
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": team, "principals": []string{principal}, "capabilities": caps})
}

func (e *dbPolicyEnv) directory(token, ifNoneMatch string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/v1/directory/teams", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	if ifNoneMatch != "" {
		r.Header.Set("If-None-Match", ifNoneMatch)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	return rr
}

func TestREST_TeamDirectoryETag(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	if rr := e.directory("reader-tok", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("directory without team:read = %d", rr.Code)
	}
	e.grant("rita", "*", "team:read")

	rr := e.directory("reader-tok", "")
	var dir teamDirectoryResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &dir); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("directory = %d %s (%v)", rr.Code, rr.Body, err)
	}
	etag := rr.Header().Get("ETag")
	if etag != `"`+dir.ETag+`"` || len(strings.Split(dir.ETag, "-")) != 3 {
		t.Fatalf("ETag header %q, body %q", etag, dir.ETag)
	}
	if len(dir.Teams) != 1 || dir.Teams[0].Slug != "team-a" || len(dir.Teams[0].Members) != 2 ||
		!reflect.DeepEqual(dir.Teams[0].Members[0], directoryMember{Kind: "agent", Principal: "agent-alpha-claude", Username: "agent-alpha-claude"}) {
		t.Fatalf("directory = %+v", dir)
	}
	if !strings.Contains(rr.Body.String(), `"sharkfin_handle":null`) {
		t.Errorf("missing handle should be null: %s", rr.Body)
	}

	for _, match := range []string{etag, `"x", W/` + etag, "*"} {
		rr := e.directory("reader-tok", match)
		if rr.Code != http.StatusNotModified || rr.Body.Len() != 0 || rr.Header().Get("ETag") != etag {
			t.Errorf("If-None-Match %s = %d %q etag %q", match, rr.Code, rr.Body, rr.Header().Get("ETag"))
		}
	}
	if rr := e.directory("reader-tok", `"other"`); rr.Code != http.StatusOK {
		t.Errorf("stale ETag = %d", rr.Code)
	}

	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "root-tok", map[string]any{"sharkfin_handle": "team-a"})
	if rr := e.directory("reader-tok", etag); rr.Code != http.StatusOK || rr.Header().Get("ETag") == etag {
		t.Errorf("after change = %d etag %q", rr.Code, rr.Header().Get("ETag"))
	}
}

// Same epoch and revision with other content (possible after a restore) must
// not share an ETag.
func TestDirectoryETagCoversContent(t *testing.T) {
	a, err := directoryToResponse(&domain.TeamDirectory{Epoch: "e", Revision: 7})
	if err != nil {
		t.Fatal(err)
	}
	b, err := directoryToResponse(&domain.TeamDirectory{Epoch: "e", Revision: 7, Teams: []domain.DirectoryTeam{{Team: domain.Team{ID: "x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if a.ETag == b.ETag || !strings.HasPrefix(a.ETag, "e-7-") {
		t.Fatalf("etags %q %q", a.ETag, b.ETag)
	}
}

func TestREST_TeamManagement(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.grant("rita", "*", "team:read")
	root, reader := "root-tok", "reader-tok"

	var team teamResponse
	out := e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", root,
		map[string]any{"name": "Platform", "slug": "plat", "display_name": "Platform Team", "sharkfin_handle": "platform"})
	if err := json.Unmarshal(out, &team); err != nil || team.Slug != "plat" || team.DisplayName != "Platform Team" || team.SharkfinHandle != "platform" {
		t.Fatalf("created = %s (%v)", out, err)
	}
	path := "/v1/teams/" + team.ID
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/teams", root, map[string]any{"name": "x", "slug": "Not OK"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, path, root, map[string]any{"slug": "other"})
	e.expect(http.StatusOK, http.MethodPut, path, root, map[string]any{"name": "platform"})
	out = e.expect(http.StatusOK, http.MethodPatch, path, root, map[string]any{"sharkfin_handle": ""})
	if err := json.Unmarshal(out, &team); err != nil || team.Name != "platform" || team.DisplayName != "Platform Team" || team.SharkfinHandle != "" {
		t.Fatalf("patched = %s (%v)", out, err)
	}

	user := map[string]any{"kind": "user", "principal": "iss|1/2", "username": "alice", "can_hold_handle": true}
	out = e.expect(http.StatusOK, http.MethodPut, path+"/members", root, user)
	if !strings.Contains(string(out), `"principal":"iss|1/2"`) || !strings.Contains(string(out), `"explicit":true`) {
		t.Errorf("upserted member = %s", out)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path+"/members", root, map[string]any{"kind": "robot", "principal": "x"})
	e.expect(http.StatusNotFound, http.MethodPut, path+"/members", root, map[string]any{"kind": "agent", "principal": "ghost"})
	e.expect(http.StatusNotFound, http.MethodPut, path+"/members", root, map[string]any{"kind": "agent", "principal": e.agentA.Name})
	out = e.expect(http.StatusOK, http.MethodPut, path+"/members", root, map[string]any{"kind": "agent", "principal": e.agentA.ID})
	if m := decode[teamMemberResponse](t, out); m.Principal != e.agentA.ID || m.Username != e.agentA.ID || !m.Explicit {
		t.Errorf("upserted agent = %+v", m)
	}
	e.expect(http.StatusNotFound, http.MethodDelete, path+"/members/agent/"+e.agentA.Name, root, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, path+"/members/agent/"+e.agentA.ID, root, nil)

	// team:read may read, and nothing else.
	var members []teamMemberResponse
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, path+"/members", reader, nil), &members); err != nil ||
		len(members) != 1 || members[0].Username != "alice" {
		t.Fatalf("members = %+v (%v)", members, err)
	}
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams", reader, nil)
	e.expect(http.StatusOK, http.MethodGet, path, reader, nil)
	memberPath := path + "/members/user/" + url.PathEscape("iss|1/2")
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/teams", reader, map[string]any{"name": "y"})
	e.expect(http.StatusForbidden, http.MethodPatch, path, reader, map[string]any{"name": "y"})
	e.expect(http.StatusForbidden, http.MethodPut, path+"/members", reader, user)
	e.expect(http.StatusForbidden, http.MethodDelete, memberPath, reader, nil)
	e.expect(http.StatusForbidden, http.MethodDelete, path, reader, nil)
	e.expect(http.StatusForbidden, http.MethodGet, path+"/members", "agent-tok", nil)

	e.expect(http.StatusNoContent, http.MethodDelete, memberPath, root, nil)
	e.expect(http.StatusNotFound, http.MethodDelete, memberPath, root, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, path, root, nil)
	e.expect(http.StatusNotFound, http.MethodGet, path, root, nil)
	e.expect(http.StatusConflict, http.MethodPost, "/v1/teams", root, map[string]any{"name": "new", "slug": "plat"})
}

// agent:manage alone must not change team membership through agents.team_id.
func TestREST_AgentTeamSideDoor(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(context.Background(), teamB); err != nil {
		t.Fatal(err)
	}
	e.grant(e.opsName, "*", "agent:manage")
	ops := "ops-tok"
	agentPath := "/v1/agents/" + e.agentA.ID
	put := func(want int, name, team string) {
		t.Helper()
		e.expect(want, http.MethodPut, agentPath, ops, map[string]any{"name": name, "team_id": team, "model": "m"})
	}

	put(http.StatusOK, "agent-alpha", e.teamA.ID) // metadata only
	put(http.StatusForbidden, "agent-alpha", teamB.ID)
	put(http.StatusForbidden, "someone-else", e.teamA.ID)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", ops, map[string]any{"id": "n", "name": "n", "team_id": teamB.ID})

	// team:manage is needed on the old and the new team.
	e.grant(e.opsName, "team-b", "team:manage")
	put(http.StatusForbidden, "agent-alpha", teamB.ID)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", ops, map[string]any{"id": "n", "name": "n", "team_id": teamB.ID})
	e.grant(e.opsName, "team-a", "team:manage")
	put(http.StatusOK, "agent-alpha", teamB.ID)
	put(http.StatusOK, "agent-alpha-2", teamB.ID)
}

func TestREST_TeamAuditLog(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(context.Background(), teamB); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	log.SetFormatter(log.JSONFormatter)
	t.Cleanup(func() { log.SetOutput(os.Stderr); log.SetFormatter(log.TextFormatter) })

	root, b := "root-tok", "/v1/teams/"+teamB.ID
	member := map[string]any{"kind": "agent", "principal": "n"}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", root, map[string]any{"name": "c"})
	e.expect(http.StatusOK, http.MethodPatch, b, root, map[string]any{"display_name": "B"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", root, map[string]any{"id": "n", "name": "N one", "team_id": e.teamA.ID})
	e.expect(http.StatusOK, http.MethodPut, b+"/members", root, member)
	e.expect(http.StatusNoContent, http.MethodDelete, b+"/members/agent/n", root, nil)
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/n", root, map[string]any{"name": "N one", "team_id": teamB.ID})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/n", root, map[string]any{"name": "N two", "team_id": teamB.ID})
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/n", root, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, b, root, nil)
	// Denied and failed changes are not logged as changes.
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/teams/"+e.teamA.ID, "ops-tok", nil)
	e.expect(http.StatusConflict, http.MethodDelete, "/v1/teams/"+e.teamA.ID, root, nil)

	var got []string
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil || entry["msg"] != "audit" {
			continue
		}
		if entry["actor"] != "root-admin" || entry["actor_sub"] != "sub-root" || entry["team_id"] == "" || entry["timestamp"] == "" {
			t.Errorf("audit entry = %v", entry)
		}
		got = append(got, entry["action"].(string)+"="+entry["principal"].(string))
	}
	want := "team.create= team.update= agent.create=n team.member.upsert=n team.member.remove=n agent.reassign=n agent.rename=n agent.delete=n team.delete="
	if strings.Join(got, " ") != want {
		t.Errorf("audit log = %v\nwant %v", got, want)
	}
}

// team_count is always sent (also 0), matches len(teams), and empty lists stay [].
func TestREST_TeamDirectoryTeamCount(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.grant("rita", "*", "team:read")

	read := func() (teamDirectoryResponse, string) {
		t.Helper()
		rr := e.directory("reader-tok", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("directory = %d %s", rr.Code, rr.Body)
		}
		var dir teamDirectoryResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &dir); err != nil {
			t.Fatal(err)
		}
		if dir.TeamCount != len(dir.Teams) {
			t.Fatalf("team_count %d, %d teams: %s", dir.TeamCount, len(dir.Teams), rr.Body)
		}
		return dir, rr.Body.String()
	}

	// Several teams, one of them without members.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", "root-tok", map[string]any{"name": "Empty", "slug": "empty"})
	dir, raw := read()
	if dir.TeamCount != 2 || !strings.Contains(raw, `"team_count":2`) {
		t.Fatalf("two teams: %s", raw)
	}
	if dir.Teams[0].Slug != "empty" || !strings.Contains(raw, `"members":[]`) {
		t.Fatalf("team without members should list members []: %s", raw)
	}

	// No teams: team_count 0 is present and teams is [].
	for _, id := range []string{e.agentA.ID, e.opsName} {
		if err := e.store.DeleteAgent(context.Background(), id, domain.SystemActor); err != nil {
			t.Fatalf("delete agent %s: %v", id, err)
		}
	}
	for _, team := range dir.Teams {
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/teams/"+team.ID, "root-tok", nil)
	}
	_, raw = read()
	if !strings.Contains(raw, `"team_count":0`) || !strings.Contains(raw, `"teams":[]`) {
		t.Fatalf("no teams: %s", raw)
	}
}

// The ETag is computed from the teams only: team_count does not change it.
func TestDirectoryETagIgnoresTeamCount(t *testing.T) {
	dir := &domain.TeamDirectory{Epoch: "e", Revision: 3, Teams: []domain.DirectoryTeam{
		{Team: domain.Team{ID: "a", Slug: "a"}}, {Team: domain.Team{ID: "b", Slug: "b", SharkfinHandle: "bee"}},
	}}
	resp, err := directoryToResponse(dir)
	if err != nil {
		t.Fatal(err)
	}
	if resp.TeamCount != 2 {
		t.Fatalf("team_count = %d", resp.TeamCount)
	}
	content, err := json.Marshal(resp.Teams)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	if want := fmt.Sprintf("e-3-%x", sum[:8]); resp.ETag != want {
		t.Fatalf("etag %q, want %q", resp.ETag, want)
	}
}

// Each team lists the projects it owns, and every project change (add, rename,
// move, delete) changes the ETag; anything else leaves it alone.
func TestREST_TeamDirectoryProjects(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.grant("rita", "*", "team:read")

	read := func() (teamDirectoryResponse, string, string) {
		t.Helper()
		rr := e.directory("reader-tok", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("directory = %d %s", rr.Code, rr.Body)
		}
		var dir teamDirectoryResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &dir); err != nil {
			t.Fatal(err)
		}
		return dir, rr.Body.String(), rr.Header().Get("ETag")
	}
	projectsOf := func(dir teamDirectoryResponse, slug string) string {
		t.Helper()
		for _, team := range dir.Teams {
			if team.Slug == slug {
				var out []string
				for _, p := range team.Projects {
					out = append(out, p.GetId()+"="+p.GetName())
				}
				return strings.Join(out, " ")
			}
		}
		t.Fatalf("team %s missing: %+v", slug, dir)
		return ""
	}
	changed := func(step, old string) string {
		t.Helper()
		if rr := e.directory("reader-tok", old); rr.Code != http.StatusOK || rr.Header().Get("ETag") == old {
			t.Fatalf("%s: If-None-Match old ETag = %d, ETag %q", step, rr.Code, rr.Header().Get("ETag"))
		}
		_, _, etag := read()
		return etag
	}
	unchanged := func(step, etag string) {
		t.Helper()
		if rr := e.directory("reader-tok", etag); rr.Code != http.StatusNotModified {
			t.Fatalf("%s: If-None-Match = %d, want 304", step, rr.Code)
		}
	}

	var teamB struct{ ID string }
	if err := json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", "root-tok",
		map[string]any{"name": "Team B", "slug": "team-b"}), &teamB); err != nil {
		t.Fatal(err)
	}

	// No projects yet: every team sends projects [].
	dir, raw, etag := read()
	if strings.Count(raw, `"projects":[]`) != 2 {
		t.Fatalf("teams without projects should send projects []: %s", raw)
	}
	unchanged("no change", etag)

	// Add.
	var pr struct{ ID, Name string }
	if err := json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/projects", "root-tok",
		map[string]any{"name": "arcade", "team_id": e.teamA.ID}), &pr); err != nil {
		t.Fatal(err)
	}
	etag = changed("add", etag)
	dir, raw, _ = read()
	if got := projectsOf(dir, "team-a"); got != pr.ID+"=arcade" {
		t.Fatalf("team-a projects = %q: %s", got, raw)
	}
	if got := projectsOf(dir, "team-b"); got != "" {
		t.Fatalf("team-b projects = %q", got)
	}
	if !strings.Contains(raw, `"projects":[{"id":"`+pr.ID+`","name":"arcade"}]`) {
		t.Fatalf("project JSON: %s", raw)
	}
	unchanged("after add", etag)

	// Unrelated reads and failed writes leave the ETag alone.
	e.expect(http.StatusOK, http.MethodGet, "/v1/projects/"+pr.ID, "root-tok", nil)
	e.expect(http.StatusConflict, http.MethodPost, "/v1/projects", "root-tok",
		map[string]any{"name": "arcade", "team_id": e.teamA.ID})
	unchanged("failed add", etag)

	// Rename.
	e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/"+pr.ID, "root-tok", map[string]any{"name": "arcade-ga"})
	etag = changed("rename", etag)
	dir, _, _ = read()
	if got := projectsOf(dir, "team-a"); got != pr.ID+"=arcade-ga" {
		t.Fatalf("after rename team-a projects = %q", got)
	}
	unchanged("after rename", etag)

	// Move.
	e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/"+pr.ID, "root-tok", map[string]any{"team_id": teamB.ID})
	etag = changed("move", etag)
	dir, _, _ = read()
	if got := projectsOf(dir, "team-a"); got != "" {
		t.Fatalf("after move team-a projects = %q", got)
	}
	if got := projectsOf(dir, "team-b"); got != pr.ID+"=arcade-ga" {
		t.Fatalf("after move team-b projects = %q", got)
	}
	unchanged("after move", etag)

	// Moving to a missing team fails and changes nothing.
	e.expect(http.StatusNotFound, http.MethodPatch, "/v1/projects/"+pr.ID, "root-tok", map[string]any{"team_id": "tm_missing"})
	unchanged("failed move", etag)

	// Delete.
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/projects/"+pr.ID, "root-tok", nil)
	etag = changed("delete", etag)
	_, raw, _ = read()
	if strings.Count(raw, `"projects":[]`) != 2 {
		t.Fatalf("after delete: %s", raw)
	}
	unchanged("after delete", etag)
}

// A project's agents refer to it by name, so it cannot be renamed while they
// belong to it; moving it is fine.
func TestREST_UpdateProjectWithAgents(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	p := &domain.Project{ID: NewID("prj"), Name: "busy", TeamID: e.teamA.ID}
	if err := e.store.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "agent-busy", Name: "agent-busy", TeamID: e.teamA.ID, Project: "busy"}); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusConflict, http.MethodPatch, "/v1/projects/busy", "root-tok", map[string]any{"name": "renamed"})
	e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/busy", "root-tok", map[string]any{"name": "busy"})
}

// Moving a project needs agent:manage on both the old and the new team.
func TestREST_MoveProjectNeedsBothTeams(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	var teamB struct{ ID string }
	if err := json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", "root-tok",
		map[string]any{"name": "Team B", "slug": "team-b"}), &teamB); err != nil {
		t.Fatal(err)
	}
	p := &domain.Project{ID: NewID("prj"), Name: "mover", TeamID: e.teamA.ID}
	if err := e.store.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	e.grant("carol", "team-a", "agent:manage")
	e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/mover", "carol-tok", map[string]any{"name": "mover-two"})
	e.expect(http.StatusForbidden, http.MethodPatch, "/v1/projects/mover-two", "carol-tok", map[string]any{"team_id": teamB.ID})
	e.grant("carol", "Team B", "agent:manage")
	e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/mover-two", "carol-tok", map[string]any{"team_id": teamB.ID})
}
