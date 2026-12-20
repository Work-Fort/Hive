// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// TestProvisioning_ReferenceMemory checks that reference documents are left
// out of provisioning and counted per level.
func TestProvisioning_ReferenceMemory(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	team := &domain.Team{ID: NewID("tm"), Name: "team"}
	agent := &domain.Agent{ID: "writer", Name: "writer", TeamID: team.ID, Project: "showrunner"}
	mustCreate := func(errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	mustCreate(store.CreateTeam(ctx, team),
		store.CreateProject(ctx, &domain.Project{ID: "prj_sr", Name: "showrunner", TeamID: team.ID}),
		store.CreateAgent(ctx, agent))
	ref := domain.DocumentLoadReference
	for _, d := range []*domain.Document{
		{ID: "org-a", Kind: domain.DocumentKindOrgMemory, Title: "Org"},
		{ID: "org-r", Kind: domain.DocumentKindOrgMemory, Title: "Org ref", Load: ref},
		{ID: "team-r1", Kind: domain.DocumentKindTeamMemory, TeamID: team.ID, Title: "T1", Load: ref},
		{ID: "team-r2", Kind: domain.DocumentKindTeamMemory, TeamID: team.ID, Title: "T2", Load: ref},
		{ID: "prj-a", Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_sr", Title: "Plan"},
		{ID: "prj-r1", Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_sr", Title: "Bible", Load: ref},
		{ID: "prj-r2", Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_sr", Title: "Script", Load: ref},
		{ID: "prj-r3", Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_sr", Title: "Research", Load: ref},
		{ID: "mem-a", Kind: domain.DocumentKindMemory, AgentID: agent.ID, Title: "Notes"},
		{ID: "mem-r", Kind: domain.DocumentKindMemory, AgentID: agent.ID, Title: "Archive", Load: ref},
	} {
		mustCreate(store.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}
	resp, err := NewProvisioningService(store, NewHealthService(), 10).Resolve(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(docs []domain.Document) string {
		var out []string
		for _, d := range docs {
			out = append(out, d.ID)
		}
		return strings.Join(out, ",")
	}
	if ids(resp.OrgMemory) != "org-a" || ids(resp.TeamMemory) != "" || ids(resp.ProjectMemory) != "prj-a" || ids(resp.Memory) != "mem-a" {
		t.Errorf("provisioned org=%s team=%s project=%s memory=%s", ids(resp.OrgMemory), ids(resp.TeamMemory), ids(resp.ProjectMemory), ids(resp.Memory))
	}
	want := domain.ProvisioningReferenceCounts{Org: 1, Team: 2, Project: 3, Memory: 1}
	if resp.ReferenceCounts != want {
		t.Errorf("reference counts = %+v, want %+v", resp.ReferenceCounts, want)
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"reference_counts":{"org":1,"team":2,"project":3,"memory":1}`) {
		t.Errorf("JSON lacks reference_counts: %s", b)
	}
	if strings.Contains(string(b), `"team_memory"`) {
		t.Errorf("empty team memory level is not omitted: %s", b)
	}
}

func TestREST_MemoryLoadAndSearch(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	other := &domain.Agent{ID: "other-agent", Name: "other-agent", TeamID: teamB.ID}
	for _, err := range []error{e.store.CreateTeam(ctx, teamB), e.store.CreateAgent(ctx, other),
		e.store.CreateRole(ctx, &domain.Role{ID: "role-dev", Name: "dev"})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	e.grant(e.agentA.ID, "self", "memory:read", "memory:write")

	// Load on create, kept by updates without it, changed by updates with it.
	doc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok",
		map[string]any{"title": "Series bible", "content": "The detective's character arc.", "load": "reference"}))
	if doc.Load != "reference" {
		t.Fatalf("created = %+v", doc)
	}
	plain := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok",
		map[string]any{"title": "Deploy checklist", "content": "Mention the detective too."}))
	if plain.Load != "always" {
		t.Errorf("default load = %q", plain.Load)
	}
	upd := decode[documentResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/org/memory/"+doc.ID, "root-tok",
		map[string]any{"title": "Series bible", "content": "The detective's character arc, v2."}))
	if upd.Load != "reference" {
		t.Errorf("update without load = %+v", upd)
	}
	upd = decode[documentResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/documents/"+plain.ID, "root-tok",
		map[string]any{"title": "Deploy checklist", "content": "Mention the detective too.", "load": "reference"}))
	if upd.Load != "reference" {
		t.Errorf("update with load = %+v", upd)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/org/memory", "root-tok",
		map[string]any{"title": "X", "content": "x", "load": "sometimes"})
	teamDoc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/teams/"+teamB.ID+"/memory", "root-tok",
		map[string]any{"title": "Team B detective notes", "content": "secret", "load": "reference"}))
	agentDoc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/agents/"+e.agentA.ID+"/memory", "agent-tok",
		map[string]any{"title": "My detective notes", "content": "mine", "load": "reference"}))
	if agentDoc.Load != "reference" || teamDoc.Load != "reference" {
		t.Errorf("agent doc = %+v, team doc = %+v", agentDoc, teamDoc)
	}
	roleDoc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/roles/role-dev/documents", "root-tok",
		map[string]any{"title": "Detective guide", "content": "role"}))
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/documents/"+roleDoc.ID, "root-tok",
		map[string]any{"title": "Detective guide", "content": "role", "load": "reference"})
	if d, _ := e.store.GetDocument(ctx, roleDoc.ID); d.Load != domain.DocumentLoadAlways {
		t.Errorf("role doc load = %q", d.Load)
	}
	lists := decode[[]documentResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/org/memory", "agent-tok", nil))
	if len(lists) != 2 || lists[0].Load != "reference" || lists[1].Load != "reference" {
		t.Errorf("org list = %+v", lists)
	}

	search := func(token string, params url.Values, want int) []memorySearchResult {
		t.Helper()
		out := e.expect(want, http.MethodGet, "/v1/memory/search?"+params.Encode(), token, nil)
		if want != http.StatusOK {
			return nil
		}
		return decode[[]memorySearchResult](t, out)
	}
	resultIDs := func(rs []memorySearchResult) []string {
		ids := []string{}
		for _, r := range rs {
			ids = append(ids, r.ID)
		}
		return ids
	}

	// Only readable memory: agent A sees org memory and its own, not team B's
	// memory nor role documents; title matches first.
	rs := search("agent-tok", url.Values{"q": {"detective"}}, http.StatusOK)
	if got := resultIDs(rs); len(got) != 3 || got[0] != agentDoc.ID || !slices.Contains(got, doc.ID) || !slices.Contains(got, plain.ID) {
		t.Errorf("agent search = %v", got)
	}
	for _, r := range rs {
		if r.ID == doc.ID && (r.Level != "org" || r.OwnerID != "" || r.Load != "reference" || r.Title != "Series bible" ||
			!strings.Contains(r.Snippet, "**detective") || r.UpdatedAt.IsZero()) {
			t.Errorf("org hit = %+v", r)
		}
		if r.ID == agentDoc.ID && (r.Level != "agent" || r.OwnerID != e.agentA.ID) {
			t.Errorf("agent hit = %+v", r)
		}
	}
	if got := resultIDs(search("root-tok", url.Values{"q": {"detective"}}, http.StatusOK)); len(got) != 4 || !slices.Contains(got, teamDoc.ID) {
		t.Errorf("root search = %v", got)
	}
	if got := resultIDs(search("root-tok", url.Values{"q": {"detective"}, "level": {"team"}, "owner": {"team-b"}}, http.StatusOK)); !slices.Equal(got, []string{teamDoc.ID}) {
		t.Errorf("team-b search = %v", got)
	}
	if got := resultIDs(search("root-tok", url.Values{"q": {"detective"}, "owner": {e.agentA.Name}}, http.StatusOK)); !slices.Equal(got, []string{agentDoc.ID}) {
		t.Errorf("owner by agent name = %v", got)
	}
	if got := resultIDs(search("root-tok", url.Values{"q": {"detective"}, "level": {"org"}, "limit": {"1"}}, http.StatusOK)); len(got) != 1 || (got[0] != doc.ID && got[0] != plain.ID) {
		t.Errorf("org limit 1 = %v", got)
	}
	if got := search("root-tok", url.Values{"q": {"detective"}, "owner": {"ghost"}}, http.StatusOK); len(got) != 0 {
		t.Errorf("unknown owner = %v", got)
	}
	search("root-tok", url.Values{"q": {"detective"}, "level": {"org"}, "owner": {"x"}}, http.StatusUnprocessableEntity)
	search("root-tok", url.Values{"q": {""}}, http.StatusUnprocessableEntity)
	search("root-tok", url.Values{"q": {"x"}, "level": {"role"}}, http.StatusUnprocessableEntity)
	if got := search("", url.Values{"q": {"detective"}}, http.StatusUnauthorized); got != nil {
		t.Errorf("anonymous = %v", got)
	}
}

func TestMCP_SearchMemoryAndLoad(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	other := &domain.Agent{ID: "other-agent", Name: "other-agent", TeamID: e.teamA.ID}
	if err := e.store.CreateAgent(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{e.agentA.ID, other.ID} {
		e.grant(a, "self", "memory:read", "memory:write")
	}
	e.grant(e.agentA.ID, "self", "team:memory:write")
	deps := MCPDeps{Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz}
	as := func(agentID string) context.Context {
		c := hiveauth.ContextWithIdentity(ctx, hiveauth.Identity{Subject: agentID, Username: agentID, AuthMethod: "mtls"})
		return contextWithAgentID(c, agentID)
	}

	res := callTool(t, makeCreateMemory(deps), as(e.agentA.ID), map[string]any{"title": "Bible", "content": "The heist plan.", "load": "reference"})
	var created memoryDocResponse
	unmarshalResult(t, res, &created)
	if created.Load != "reference" {
		t.Fatalf("created = %+v", created)
	}
	if res := callTool(t, makeCreateMemory(deps), as(e.agentA.ID), map[string]any{"title": "X", "content": "x", "load": "bogus"}); !res.IsError {
		t.Error("bogus load accepted")
	}
	res = callTool(t, makeCreateMemory(deps), as(e.agentA.ID), map[string]any{"title": "Team heist", "content": "Shared plan.", "level": "team"})
	var team memoryDocResponse
	unmarshalResult(t, res, &team)

	// The other agent finds the team document but not agent A's own memory.
	search := func(agentID string, args map[string]any) []memorySearchResult {
		t.Helper()
		res := callTool(t, makeSearchMemory(deps), as(agentID), args)
		if res.IsError {
			t.Fatalf("search_memory %v: %s", args, resultText(t, res))
		}
		var out []memorySearchResult
		unmarshalResult(t, res, &out)
		return out
	}
	if got := search(other.ID, map[string]any{"query": "heist"}); len(got) != 1 || got[0].ID != team.ID || got[0].Level != "team" {
		t.Errorf("other agent search = %+v", got)
	}
	got := search(e.agentA.ID, map[string]any{"query": "heist plan"})
	if len(got) != 2 {
		t.Errorf("own search = %+v", got)
	}
	if got := search(e.agentA.ID, map[string]any{"query": "heist", "level": "agent"}); len(got) != 1 || got[0].ID != created.ID || got[0].Load != "reference" {
		t.Errorf("agent level = %+v", got)
	}
	for _, args := range []map[string]any{{}, {"query": "x", "level": "role"}, {"query": "x", "limit": 0}, {"query": "x", "level": "org", "owner": "t"}} {
		if res := callTool(t, makeSearchMemory(deps), as(e.agentA.ID), args); !res.IsError {
			t.Errorf("search %v accepted", args)
		}
	}

	// update_memory keeps the load unless given, and lists show it.
	res = callTool(t, makeUpdateMemory(deps), as(e.agentA.ID), map[string]any{"id": created.ID, "content": "New heist plan."})
	var updated memoryDocResponse
	unmarshalResult(t, res, &updated)
	if updated.Load != "reference" {
		t.Errorf("update without load = %+v", updated)
	}
	res = callTool(t, makeUpdateMemory(deps), as(e.agentA.ID), map[string]any{"id": created.ID, "load": "always"})
	unmarshalResult(t, res, &updated)
	if updated.Load != "always" || updated.Content != "New heist plan." {
		t.Errorf("update with load = %+v", updated)
	}
	if res := callTool(t, makeListMemory(deps), as(e.agentA.ID), map[string]any{}); !strings.Contains(resultText(t, res), `"load": "always"`) {
		t.Errorf("list = %s", resultText(t, res))
	}
}
