// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// TestREST_UngrantedTeamMemberDenied checks that a signed-in user whose only
// tie to Hive is a team_members row reaches no settings, no policy and
// nothing of another team.
func TestREST_UngrantedTeamMemberDenied(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		ctx := context.Background()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}

		// Everything seeded outside the members' own teams carries marker.
		const marker = "teamb-private"
		testerTeam := &domain.Team{ID: NewID("tm"), Name: "tester-ana"}
		teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
		must(store.CreateTeam(ctx, testerTeam))
		must(store.CreateTeam(ctx, teamB))
		agentB := &domain.Agent{ID: "agent-beta", Name: marker + " agent", TeamID: teamB.ID}
		must(store.CreateAgent(ctx, agentB))
		projectB := &domain.Project{ID: NewID("prj"), Name: marker + "-project", TeamID: teamB.ID}
		must(store.CreateProject(ctx, projectB))
		must(store.CreateTask(ctx, &domain.Task{ID: NewID("tk"), TeamID: teamB.ID, Title: marker + " task", Status: domain.TaskStatusPending}))
		for _, d := range []*domain.Document{
			{Kind: domain.DocumentKindProjectMemory, ProjectID: projectB.ID},
			{Kind: domain.DocumentKindTeamMemory, TeamID: teamB.ID},
			{Kind: domain.DocumentKindOrgMemory},
			{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID, Content: "own team"},
			{Kind: domain.DocumentKindTeamMemory, TeamID: testerTeam.ID, Content: "own team"},
		} {
			d.ID, d.Title = NewID("doc"), "Notes"
			if d.Content == "" {
				d.Content = marker + " " + string(d.Kind)
			}
			must(store.CreateDocument(ctx, d, domain.Actor{}))
		}

		members := []struct{ name, token, sub, username, teamID string }{
			{"oidc sub", "member-tok", "sub-mia", "mia", e.teamA.ID},
			{"tester sub", "tester-tok", "tester:abc-123", "t-ana", testerTeam.ID},
		}
		for _, m := range members {
			e.tokens[m.token] = hiveauth.Identity{Subject: m.sub, Username: m.username, AuthMethod: hiveauth.AuthMethodOIDC}
			must(store.UpsertTeamMember(ctx, &domain.TeamMember{
				TeamID: m.teamID, Kind: domain.MemberKindUser, Principal: m.sub, Username: m.username,
			}))
		}

		teamBPath, projectBPath := "/v1/teams/"+teamB.ID, "/v1/projects/"+projectB.ID
		doc := map[string]any{"title": "New", "content": "new"}
		reads := []string{
			"/v1/policy", "/v1/policy/bundles", "/v1/runtime-images", "/v1/runtime-env", "/v1/settings/keepers", "/v1/api-keys",
			"/v1/teams", "/v1/teams/" + e.teamA.ID, "/v1/teams/" + testerTeam.ID, teamBPath, "/v1/directory/teams",
			teamBPath + "/tasks", teamBPath + "/memory", projectBPath, projectBPath + "/memory",
			"/v1/org/memory", "/v1/agents/" + agentB.ID,
		}
		writes := []struct {
			method, path string
			body         map[string]any
			want         int // for the admin
		}{
			{http.MethodPost, "/v1/policy/rules", map[string]any{
				"team": "*", "principals": []string{"sub-mia", "tester:abc-123"}, "capabilities": []string{"team:read"}}, http.StatusCreated},
			{http.MethodPut, "/v1/runtime-images/adjutant-acp/member-test", map[string]any{"image": "registry.example/member-test:1"}, http.StatusOK},
			{http.MethodPut, "/v1/runtime-env/adjutant-acp", map[string]any{"env": map[string]string{"MEMBER": "test"}}, http.StatusOK},
			{http.MethodPut, "/v1/settings/keepers", map[string]any{"default_keeper": "member-test"}, http.StatusOK},
			{http.MethodPost, "/v1/api-keys", map[string]any{
				"name": "k", "principal": agentB.ID, "scopes": []string{"task:read"}}, http.StatusCreated},
			{http.MethodPost, "/v1/tasks", map[string]any{"team_id": teamB.ID, "title": "New"}, http.StatusCreated},
			{http.MethodPost, teamBPath + "/memory", doc, http.StatusCreated},
			{http.MethodPost, "/v1/projects", map[string]any{"name": "new-b", "team_id": teamB.ID}, http.StatusCreated},
			{http.MethodPost, "/v1/projects", map[string]any{"name": "new-a", "team_id": e.teamA.ID}, http.StatusCreated},
			{http.MethodPost, "/v1/projects", map[string]any{"name": "new-tester", "team_id": testerTeam.ID}, http.StatusCreated},
			{http.MethodPost, projectBPath + "/memory", doc, http.StatusCreated},
			{http.MethodPost, "/v1/org/memory", doc, http.StatusCreated},
		}

		// The admin reads every route. The bodies also show later that the
		// refused writes changed nothing.
		listed := append([]string{"/v1/projects"}, reads...)
		before := map[string][]byte{}
		for _, path := range listed {
			before[path] = e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil)
		}
		for _, path := range []string{"/v1/projects", teamBPath + "/tasks", teamBPath + "/memory", projectBPath,
			projectBPath + "/memory", "/v1/org/memory", "/v1/agents/" + agentB.ID} {
			if !strings.Contains(string(before[path]), marker) {
				t.Errorf("GET %s as admin lacks the seeded data: %s", path, before[path])
			}
		}

		for _, m := range members {
			t.Run(m.name, func(t *testing.T) {
				// The membership is in effect: it alone opens the team's memory.
				e.expect(http.StatusOK, http.MethodGet, "/v1/teams/"+m.teamID+"/memory", m.token, nil)

				denied := func(method, path string, body any) {
					t.Helper()
					code, out := e.do(method, path, m.token, body)
					if code != http.StatusForbidden || strings.Contains(string(out), marker) {
						t.Errorf("%s %s = %d, want 403 without team-b data (%s)", method, path, code, out)
					}
				}
				for _, path := range reads {
					denied(http.MethodGet, path, nil)
				}
				for _, w := range writes {
					denied(w.method, w.path, w.body)
				}
				for _, path := range []string{"/v1/projects", "/v1/projects?team_id=" + teamB.ID} {
					if code, out := e.do(http.MethodGet, path, m.token, nil); code != http.StatusOK || strings.TrimSpace(string(out)) != "[]" {
						t.Errorf("GET %s = %d %s, want 200 []", path, code, out)
					}
				}
				// Of the principal directory they read only their own team.
				out := e.expect(http.StatusOK, http.MethodGet, "/v1/directory/principals", m.token, nil)
				if s := string(out); strings.Contains(s, marker) || strings.Contains(s, agentB.ID) || strings.Contains(s, "team-b") ||
					strings.Contains(s, teamB.ID) || !strings.Contains(s, m.sub) {
					t.Errorf("principal directory = %s, want the own team only", s)
				}
			})
		}

		for _, path := range listed {
			if after := e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil); !bytes.Equal(after, before[path]) {
				t.Errorf("GET %s changed after the refused writes:\n%s\nwas\n%s", path, after, before[path])
			}
		}
		// The same writes succeed for the admin, so only the grants were missing.
		for _, w := range writes {
			e.expect(w.want, w.method, w.path, "root-tok", w.body)
		}
	})
}
