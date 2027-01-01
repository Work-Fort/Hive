// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// revisionLines lists the revisions of a document as "number action actor",
// newest first.
func revisionLines(t *testing.T, store domain.Store, id string) []string {
	t.Helper()
	revs, err := store.ListDocumentRevisions(context.Background(), id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range revs {
		out = append(out, fmt.Sprintf("%d %s %s", r.Number, r.Action, r.Actor))
	}
	return out
}

func TestREST_DocumentRevisions(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		ctx := context.Background()
		for _, err := range []error{
			store.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
			store.CreateProject(ctx, &domain.Project{ID: "p1", Name: "sharkfin", TeamID: e.teamA.ID}),
			store.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "team-b"}),
			store.CreateAgent(ctx, &domain.Agent{ID: "temp", Name: "temp", TeamID: e.teamA.ID}),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		e.grant("carol", "team-a", "memory:read", "team:read")
		e.grant("carol", "*", "role:read")
		e.tokens["scoped-tok"] = hiveauth.Identity{Subject: "sub-root", Username: "root-admin", AuthMethod: "api_key", Scopes: []string{"task:read"}}

		// hidden checks that the caller cannot tell id from an unknown document.
		hidden := func(id, tok string) {
			t.Helper()
			for _, suffix := range []string{"", "/1", "/99"} {
				got := string(e.expect(http.StatusNotFound, http.MethodGet, "/v1/documents/"+id+"/revisions"+suffix, tok, nil))
				unknown := string(e.expect(http.StatusNotFound, http.MethodGet, "/v1/documents/doc_none/revisions"+suffix, tok, nil))
				if strings.ReplaceAll(got, id, "ID") != strings.ReplaceAll(unknown, "doc_none", "ID") {
					t.Errorf("%s: forbidden %s differs from unknown %s", tok, got, unknown)
				}
			}
		}
		visible := func(id, tok string) {
			t.Helper()
			e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+id+"/revisions", tok, nil)
			e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+id+"/revisions/1", tok, nil)
		}

		type level struct {
			path, kind, owner string
			itemPaths         bool // the list path also has update and delete
			load              bool
			carol             bool // carol may read it
		}
		create := func(l level) string {
			t.Helper()
			d := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, l.path, "root-tok", map[string]any{"title": "T", "content": "v1"}))
			return d.ID
		}
		levels := []level{
			{path: "/v1/roles/r1/documents", kind: "role", owner: "r1", carol: true},
			{path: "/v1/agents/temp/memory", kind: "memory", owner: "temp", load: true, carol: true},
			{path: "/v1/teams/" + e.teamA.ID + "/memory", kind: "team_memory", owner: e.teamA.ID, itemPaths: true, load: true, carol: true},
			{path: "/v1/projects/sharkfin/memory", kind: "project_memory", owner: "p1", itemPaths: true, load: true, carol: true},
			{path: "/v1/org/memory", kind: "org_memory", itemPaths: true, load: true},
		}
		for _, l := range levels {
			paths := []string{"/v1/documents/"}
			if l.itemPaths {
				paths = append(paths, l.path+"/")
			}
			for _, item := range paths {
				id := create(l)
				// Text and load change in one save, so in one version.
				edit := map[string]any{"title": "T", "content": "v2"}
				load := "always"
				if l.load {
					edit["load"], load = "reference", "reference"
				}
				e.expect(http.StatusOK, http.MethodPut, item+id, "root-tok", edit)
				e.expect(http.StatusOK, http.MethodPut, item+id, "root-tok", edit)
				e.expect(http.StatusForbidden, http.MethodPut, item+id, "reader-tok", map[string]any{"title": "T", "content": "no"})

				check := func() {
					t.Helper()
					visible(id, "root-tok")
					hidden(id, "reader-tok")
					hidden(id, "scoped-tok")
					if l.carol {
						visible(id, "carol-tok")
					} else {
						hidden(id, "carol-tok")
					}
				}
				check()
				e.expect(http.StatusNoContent, http.MethodDelete, item+id, "root-tok", nil)
				check()

				if got := revisionLines(t, store, id); !slices.Equal(got, []string{"3 delete root-admin", "2 update root-admin", "1 create root-admin"}) {
					t.Errorf("%s: revisions = %v", item, got)
				}
				r := decode[revisionResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+id+"/revisions/3", "root-tok", nil))
				if r.DocumentID != id || r.Number != 3 || r.Kind != l.kind || r.OwnerID != l.owner || r.Title != "T" || r.Content != "v2" ||
					r.Load != load || r.Action != "delete" || r.Actor != "root-admin" || r.CreatedAt.IsZero() {
					t.Errorf("%s: last revision = %+v", item, r)
				}
				e.expect(http.StatusNotFound, http.MethodGet, "/v1/documents/"+id+"/revisions/4", "root-tok", nil)
			}
		}

		// Organization memory is open to every agent, its history too.
		org := create(levels[4])
		visible(org, "agent-tok")

		// Once the owner is gone as well, only admins read the history.
		gone := map[string]string{"/v1/roles/r1": create(levels[0]), "/v1/agents/temp": create(levels[1]), "/v1/projects/sharkfin": create(levels[3]),
			"/v1/teams/t2": create(level{path: "/v1/teams/t2/memory"})}
		e.grant("carol", "team-b", "team:read")
		for path, id := range gone {
			visible(id, "carol-tok")
			e.expect(http.StatusNoContent, http.MethodDelete, path, "root-tok", nil)
			hidden(id, "carol-tok")
			hidden(id, "agent-tok")
			visible(id, "root-tok")
			if got := revisionLines(t, store, id); !slices.Equal(got, []string{"2 delete root-admin", "1 create root-admin"}) {
				t.Errorf("%s: revisions = %v", path, got)
			}
		}
		hidden(org, "reader-tok")
		e.grant("rita", "*", "policy:manage")
		for _, id := range gone {
			visible(id, "reader-tok")
		}
		visible(org, "reader-tok")
	})
}

func TestREST_DocumentRevisionsPaging(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	id := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok", map[string]any{"title": "T", "content": "1"})).ID
	for i := 2; i <= 6; i++ {
		e.expect(http.StatusOK, http.MethodPut, "/v1/org/memory/"+id, "root-tok", map[string]any{"title": "T", "content": fmt.Sprint(i)})
	}
	path := "/v1/documents/" + id + "/revisions"
	var pages []string
	for query := "?limit=3"; query != ""; {
		body := e.expect(http.StatusOK, http.MethodGet, path+query, "root-tok", nil)
		if strings.Contains(string(body), `"Content"`) {
			t.Errorf("list has content: %s", body)
		}
		page := decode[revisionListResponse](t, body)
		nums := ""
		for _, r := range page.Revisions {
			nums += fmt.Sprint(r.Number)
		}
		pages = append(pages, nums)
		query = ""
		if page.NextBefore > 0 {
			query = fmt.Sprintf("?limit=3&before=%d", page.NextBefore)
		}
	}
	if !slices.Equal(pages, []string{"654", "321"}) {
		t.Errorf("pages = %v", pages)
	}
	if p := decode[revisionListResponse](t, e.expect(http.StatusOK, http.MethodGet, path+"?before=1", "root-tok", nil)); p.Revisions == nil || len(p.Revisions) != 0 || p.NextBefore != 0 {
		t.Errorf("empty page = %+v", p)
	}
	for _, bad := range []string{"?limit=0", "?limit=201", "?before=0", "/0", "/x"} {
		e.expect(http.StatusUnprocessableEntity, http.MethodGet, path+bad, "root-tok", nil)
	}
}

func TestMCP_MemoryRevisions(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	if err := e.store.CreateProject(ctx, &domain.Project{ID: "p1", Name: "sharkfin", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	a, err := e.store.GetAgent(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.Project = "sharkfin"
	if err := e.store.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	e.grant(a.ID, "self", "memory:read", "memory:write", "team:memory:write")
	e.grant(a.ID, "*", "agent:manage")
	deps := MCPDeps{Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz}
	c := contextWithAgentID(hiveauth.ContextWithIdentity(ctx, hiveauth.Identity{Subject: a.ID, Username: a.ID, AuthMethod: "mtls"}), a.ID)
	for _, level := range []string{"agent", "team", "project", "org"} {
		var d memoryDocResponse
		unmarshalResult(t, callTool(t, makeCreateMemory(deps), c, map[string]any{"level": level, "title": "T", "content": "v1"}), &d)
		for range 2 { // the second save changes nothing
			if res := callTool(t, makeUpdateMemory(deps), c, map[string]any{"id": d.ID, "content": "v2", "load": "reference"}); res.IsError {
				t.Fatalf("%s: %s", level, resultText(t, res))
			}
		}
		if res := callTool(t, makeDeleteMemory(deps), c, map[string]any{"id": d.ID}); res.IsError {
			t.Fatalf("%s: %s", level, resultText(t, res))
		}
		if got := revisionLines(t, e.store, d.ID); !slices.Equal(got, []string{"3 delete " + a.ID, "2 update " + a.ID, "1 create " + a.ID}) {
			t.Errorf("%s: revisions = %v", level, got)
		}
	}
}
