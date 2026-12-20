// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

func TestREST_ProjectsAndMemoryLevels(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	outsider := &domain.Agent{ID: "outsider", Name: "sharkfin-dev", TeamID: teamB.ID}
	for _, err := range []error{e.store.CreateTeam(ctx, teamB), e.store.CreateAgent(ctx, outsider)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	e.tokens["out-tok"] = hiveauth.Identity{Subject: "outsider", Username: "outsider", AuthMethod: "mtls"}
	e.tokens["scoped-tok"] = hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: "api_key", Scopes: []string{"task:read"}}
	e.tokens["outread-tok"] = hiveauth.Identity{Subject: "outsider", Username: "outsider", AuthMethod: "api_key", Scopes: []string{"memory:read"}}
	e.grant("carol", "team-a", "agent:manage")

	// Projects: agent:manage on the project's team.
	create := func(want int, tok, name, team string) projectResponse {
		t.Helper()
		return decode[projectResponse](t, e.expect(want, http.MethodPost, "/v1/projects", tok, map[string]any{"name": name, "team_id": team}))
	}
	create(http.StatusForbidden, "agent-tok", "sharkfin", e.teamA.ID)
	create(http.StatusForbidden, "carol-tok", "sharkfin", teamB.ID)
	create(http.StatusUnprocessableEntity, "root-tok", "Shark Fin", e.teamA.ID)
	if b := string(e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/projects", "root-tok",
		map[string]any{"name": "me", "team_id": e.teamA.ID})); !strings.Contains(b, "reserved") {
		t.Errorf("project named me: %s", b)
	}
	create(http.StatusNotFound, "root-tok", "ghost", "nope")
	p := create(http.StatusCreated, "carol-tok", "sharkfin", e.teamA.ID)
	create(http.StatusConflict, "root-tok", "sharkfin", teamB.ID)
	if p.Name != "sharkfin" || p.TeamID != e.teamA.ID || !strings.HasPrefix(p.ID, "prj") {
		t.Fatalf("project = %+v", p)
	}
	for _, ref := range []string{p.ID, p.Name} {
		e.expect(http.StatusOK, http.MethodGet, "/v1/projects/"+ref, "agent-tok", nil)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/projects/"+p.Name, "out-tok", nil)
	if l := decode[[]projectResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/projects", "out-tok", nil)); len(l) != 0 {
		t.Errorf("outsider list = %+v", l)
	}

	// Assigning a project needs agent:manage on the project's team, and the
	// agent's own update rules.
	setProject := func(want int, tok, agentID, project string) {
		t.Helper()
		a, err := e.store.GetAgent(ctx, agentID)
		if err != nil {
			t.Fatal(err)
		}
		e.expect(want, http.MethodPut, "/v1/agents/"+agentID, tok, map[string]any{"name": a.Name, "team_id": a.TeamID, "project": project})
	}
	setProject(http.StatusForbidden, "carol-tok", "outsider", "sharkfin")
	setProject(http.StatusForbidden, "agent-tok", e.agentA.ID, "sharkfin")
	setProject(http.StatusNotFound, "root-tok", "outsider", "ghost")
	setProject(http.StatusOK, "root-tok", "outsider", "sharkfin")
	got := decode[agentDetailResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/outsider", "root-tok", nil))
	if got.Project != "sharkfin" {
		t.Errorf("outsider = %+v", got)
	}
	// Now the outsider sees its project.
	e.expect(http.StatusOK, http.MethodGet, "/v1/projects/"+p.Name, "out-tok", nil)

	// Organization memory: every agent reads it, global agent:manage writes it.
	body := map[string]any{"title": "Rules", "content": "be kind"}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/org/memory", "carol-tok", body)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/org/memory", "agent-tok", body)
	org := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok", body))
	if org.Kind != "org_memory" || org.AuthorID != "root-admin" || org.TeamID != "" || org.ProjectID != "" {
		t.Fatalf("org doc = %+v", org)
	}
	for _, path := range []string{"/v1/org/memory", "/v1/memory/" + org.ID, "/v1/documents/" + org.ID} {
		for _, tok := range []string{"agent-tok", "out-tok", "outread-tok", "root-tok"} {
			e.expect(http.StatusOK, http.MethodGet, path, tok, nil)
		}
		for _, tok := range []string{"reader-tok", "scoped-tok", "carol-tok"} {
			e.expect(http.StatusForbidden, http.MethodGet, path, tok, nil)
		}
	}
	edit := map[string]any{"title": "Rules", "content": "v2"}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/org/memory/"+org.ID, "agent-tok", edit)
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/documents/"+org.ID, "agent-tok", edit)
	if d := decode[documentResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/documents/"+org.ID, "root-tok", edit)); d.Content != "v2" || d.UpdatedBy != "root-admin" {
		t.Errorf("org update = %+v", d)
	}

	// Project memory: its agents and agent:manage on its team write; its team
	// and its agents read.
	path := "/v1/projects/" + p.Name + "/memory"
	e.expect(http.StatusForbidden, http.MethodPost, path, "agent-tok", body)
	e.expect(http.StatusForbidden, http.MethodPost, path, "outread-tok", body)
	pm := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, path, "out-tok", body))
	if pm.Kind != "project_memory" || pm.ProjectID != p.ID || pm.AuthorID != "outsider" {
		t.Fatalf("project doc = %+v", pm)
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/projects/"+p.ID+"/memory", "carol-tok", map[string]any{"title": "Second", "content": "x"})
	for _, rp := range []string{path, "/v1/memory/" + pm.ID, "/v1/documents/" + pm.ID} {
		for _, tok := range []string{"agent-tok", "out-tok", "outread-tok", "root-tok"} {
			e.expect(http.StatusOK, http.MethodGet, rp, tok, nil)
		}
		for _, tok := range []string{"reader-tok", "scoped-tok"} {
			e.expect(http.StatusForbidden, http.MethodGet, rp, tok, nil)
		}
	}
	e.expect(http.StatusForbidden, http.MethodPut, path+"/"+pm.ID, "agent-tok", edit)
	if d := decode[documentResponse](t, e.expect(http.StatusOK, http.MethodPut, path+"/"+pm.ID, "carol-tok", edit)); d.UpdatedBy != "carol" || d.AuthorID != "outsider" {
		t.Errorf("project update = %+v", d)
	}
	e.expect(http.StatusNotFound, http.MethodPut, path+"/"+org.ID, "root-tok", edit)
	e.expect(http.StatusNotFound, http.MethodDelete, "/v1/org/memory/"+pm.ID, "root-tok", nil)

	// Provisioning: org, team, project, agent memory, in that order.
	if err := e.store.CreateProject(ctx, &domain.Project{ID: "prj_hive", Name: "hive", TeamID: teamB.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateDocument(ctx, &domain.Document{ID: "hivedoc", Kind: domain.DocumentKindProjectMemory, Title: "H", ProjectID: "prj_hive"}, domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	ps := NewProvisioningService(e.store, NewHealthService(), 10)
	resp, err := ps.Resolve(ctx, "outsider")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Agent.Project != "sharkfin" || len(resp.OrgMemory) != 1 || resp.OrgMemory[0].Content != "v2" ||
		len(resp.ProjectMemory) != 2 || resp.ProjectMemory[0].ID != pm.ID {
		t.Errorf("outsider provisioning = %+v", resp)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, key := range []string{`"org_memory"`, `"project_memory"`, `"memory"`} {
		at := strings.Index(string(raw), key)
		if at <= last {
			t.Errorf("%s at %d, after %d: %s", key, at, last, raw)
		}
		last = at
	}

	// A claim for a known project adds its memory; unknown ones add nothing.
	claim := func(project string) *domain.ProvisioningResponse {
		t.Helper()
		a, err := e.store.GetAgent(ctx, e.agentA.ID)
		if err != nil {
			t.Fatal(err)
		}
		a.AssignedRole, a.CurrentProject, a.CurrentWorkflowID, a.LeaseExpiresAt = "dev", project, "wf", time.Now().Add(time.Hour)
		if err := e.store.UpdateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
		resp, err := ps.Resolve(ctx, e.agentA.ID)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if r := claim("hive"); len(r.ProjectMemory) != 1 || r.ProjectMemory[0].ID != "hivedoc" || r.Agent.Project != "" {
		t.Errorf("claimed for hive = %+v", r.ProjectMemory)
	}
	if r := claim("free-form text"); len(r.ProjectMemory) != 0 {
		t.Errorf("claimed for unknown project = %+v", r.ProjectMemory)
	}

	// Projects with agents cannot be deleted; their memory goes with them.
	e.expect(http.StatusConflict, http.MethodDelete, "/v1/projects/"+p.Name, "carol-tok", nil)
	setProject(http.StatusOK, "root-tok", "outsider", "")
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/projects/"+p.Name, "agent-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/projects/"+p.Name, "carol-tok", nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/memory/"+pm.ID, "root-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/org/memory/"+org.ID, "root-tok", nil)
}
