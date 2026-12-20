// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestREST_Refs(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	role := &domain.Role{ID: NewID("rl"), Name: "developer"}
	project := &domain.Project{ID: NewID("pj"), Name: "hive", TeamID: e.teamA.ID}
	mustNoErr := func(errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	mustNoErr(e.store.CreateRole(ctx, role), e.store.CreateProject(ctx, project))

	orgDoc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindOrgMemory, Title: "Org rules", Content: "secret-body"}
	teamDoc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindTeamMemory, Title: "Team rules", Content: "secret-body", TeamID: e.teamA.ID}
	projDoc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindProjectMemory, Title: "Project rules", Content: "secret-body", ProjectID: project.ID}
	memDoc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindMemory, Title: "Notes", Content: "secret-body", AgentID: e.agentA.ID}
	roleDoc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindRole, Title: "Standards", Content: "secret-body", RoleID: role.ID}
	for _, d := range []*domain.Document{orgDoc, teamDoc, projDoc, memDoc, roleDoc} {
		mustNoErr(e.store.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}

	type refsBody struct {
		Refs map[string]map[string]any `json:"refs"`
	}
	ids := []string{orgDoc.ID, teamDoc.ID, projDoc.ID, memDoc.ID, roleDoc.ID,
		teamDoc.ID,                           // duplicate
		"doc_0000000000000000",               // unknown
		"doc_XYZ", "tm_0123456789abcdef", "", // malformed / other prefixes
	}

	raw := e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "root-tok", map[string]any{"ids": ids})
	if strings.Contains(string(raw), "secret-body") || strings.Contains(string(raw), `"content"`) {
		t.Fatalf("content leaked: %s", raw)
	}
	got := decode[refsBody](t, raw).Refs
	want := map[string][4]string{ // kind, status, subtitle, title
		orgDoc.ID:  {"memory_doc", "org", "Organization memory", "Org rules"},
		teamDoc.ID: {"memory_doc", "team", "Team: team-a", "Team rules"},
		projDoc.ID: {"memory_doc", "project", "Project: hive", "Project rules"},
		memDoc.ID:  {"memory_doc", "agent", "Agent: agent-alpha", "Notes"},
		roleDoc.ID: {"role_doc", "role", "Role: developer", "Standards"},
	}
	if len(got) != len(want) {
		t.Fatalf("refs = %s", raw)
	}
	for id, w := range want {
		r := got[id]
		if r["id"] != id || r["kind"] != w[0] || r["status"] != w[1] || r["subtitle"] != w[2] || r["title"] != w[3] ||
			r["tone"] != "neutral" || r["url"] != "/hive/documents/"+id {
			t.Errorf("ref %s = %v, want %v", id, r, w)
		}
	}

	// Unauthorized callers get 200 with the documents silently omitted.
	raw = e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "reader-tok", map[string]any{"ids": ids})
	if r := decode[refsBody](t, raw).Refs; r == nil || len(r) != 0 {
		t.Errorf("reader refs = %s", raw)
	}
	// A team member sees its team memory, but not others' unless allowed.
	raw = e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "agent-tok", map[string]any{"ids": ids})
	if r := decode[refsBody](t, raw).Refs; r[teamDoc.ID] == nil {
		t.Errorf("agent refs = %s", raw)
	}

	// Empty ids return an empty object, never null.
	raw = e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "root-tok", map[string]any{"ids": []string{}})
	if !strings.Contains(string(raw), `"refs":{}`) {
		t.Errorf("empty = %s", raw)
	}
	raw = e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "root-tok", map[string]any{"ids": []string{"bogus"}})
	if !strings.Contains(string(raw), `"refs":{}`) {
		t.Errorf("malformed only = %s", raw)
	}

	// More than 100 ids are rejected.
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("doc_%016x", i)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/refs", "root-tok", map[string]any{"ids": many})
	e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "root-tok", map[string]any{"ids": many[:100]})

	// Unauthenticated callers are refused by the middleware.
	e.expect(http.StatusUnauthorized, http.MethodPost, "/v1/refs", "", map[string]any{"ids": ids})
}

func TestREST_RefsOwnerFallback(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	names := ownerNames{store: store, cache: map[string]string{}}
	ref, ok := docRef(context.Background(), &names, &domain.Document{ID: "doc_1", Kind: domain.DocumentKindTeamMemory, TeamID: "tm_gone"})
	if !ok || ref.Subtitle != "Team: tm_gone" {
		t.Errorf("ref = %+v", ref)
	}
	if _, ok := docRef(context.Background(), &names, &domain.Document{ID: "doc_2", Kind: "weird"}); ok {
		t.Error("unknown kind mapped")
	}
}

// countingStore counts ListModelPresets calls, which only the model issue
// computation makes.
type countingStore struct {
	domain.Store
	presetReads int
}

func (c *countingStore) ListModelPresets(ctx context.Context) ([]*domain.ModelPreset, error) {
	c.presetReads++
	return c.Store.ListModelPresets(ctx)
}

func TestREST_RefsModelIssues(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, base domain.Store) {
		store := &countingStore{Store: base}
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		const root = "root-tok"
		ctx := context.Background()
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
			map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
		teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
		if err := store.CreateTeam(ctx, teamB); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateAgent(ctx, &domain.Agent{ID: "a-own", Name: "a-own", TeamID: e.teamA.ID}); err != nil {
			t.Fatal(err)
		}
		put := func(url, model string) {
			e.expect(http.StatusOK, http.MethodPut, url, root, map[string]any{"account": "claude-work", "model": model})
		}
		report := func(complete bool, ids ...string) {
			ms := []map[string]any{}
			for _, id := range ids {
				ms = append(ms, map[string]any{"id": id, "display_name": "Name " + id})
			}
			e.expect(http.StatusOK, http.MethodPut, "/v1/catalog/accounts/claude-work/models", root,
				map[string]any{"models": ms, "complete": complete})
		}
		report(false, "m-old", "m-hid", "m-ok")
		put("/v1/teams/"+e.teamA.ID+"/profile", "m-old")
		put("/v1/teams/"+teamB.ID+"/profile", "m-hid")
		put("/v1/agents/a-own/profile", "m-old")
		report(true, "m-hid", "m-ok") // m-old is gone
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
			map[string]any{"name": "hide", "provider_pattern": "*", "model_pattern": "m-hid", "hidden": true})

		list := decodeJSON[issuesBody](t, e.expect(http.StatusOK, http.MethodGet, "/v1/model-issues", root, nil)).Issues
		ids := map[string]string{}
		for _, is := range list {
			ids[is.Model] = is.ID
		}
		if len(ids) != 2 {
			t.Fatalf("issues = %+v", list)
		}
		type refsBody struct {
			Refs map[string]map[string]any `json:"refs"`
		}
		refs := func(token string, in ...string) map[string]map[string]any {
			t.Helper()
			return decode[refsBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/refs", token, map[string]any{"ids": in})).Refs
		}
		doc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindOrgMemory, Title: "Org rules"}
		if err := store.CreateDocument(ctx, doc, domain.ActorNamed("test")); err != nil {
			t.Fatal(err)
		}

		// Mixed ids, unknown and malformed ones; all teams.
		got := refs(root, ids["m-old"], ids["m-hid"], doc.ID, "mi_0000000000000000", "mi_XYZ", ids["m-old"])
		if len(got) != 3 {
			t.Fatalf("refs = %v", got)
		}
		// m-old: team A default (a-own overrides; the 2 other agents inherit) plus a-own.
		old := got[ids["m-old"]]
		if old["kind"] != "model_issue" || old["title"] != "Name m-old" || old["status"] != "no longer offered" ||
			old["subtitle"] != "claude-work · 3 agents, 1 team" || old["tone"] != "warning" ||
			old["url"] != "/hive/model-issues/"+ids["m-old"] {
			t.Errorf("m-old = %v", old)
		}
		hid := got[ids["m-hid"]]
		if hid["status"] != "hidden" || hid["subtitle"] != "claude-work · 1 team" || hid["title"] != "Name m-hid" {
			t.Errorf("m-hid = %v", hid)
		}
		if got[doc.ID]["kind"] != "memory_doc" {
			t.Errorf("doc = %v", got[doc.ID])
		}

		// A caller with one team sees only its part and issues of its teams.
		e.grant("rita", e.teamA.Name, "agent:read")
		one := refs("reader-tok", ids["m-old"], ids["m-hid"])
		if len(one) != 1 || one[ids["m-old"]]["subtitle"] != "claude-work · 3 agents, 1 team" {
			t.Errorf("one team = %v", one)
		}
		e.grant("rita", teamB.Name, "agent:read")
		if two := refs("reader-tok", ids["m-old"], ids["m-hid"]); len(two) != 2 {
			t.Errorf("two teams = %v", two)
		}
		// A caller with no team gets no entry, not an error.
		if none := refs("agent-tok", ids["m-old"], ids["m-hid"]); len(none) != 0 {
			t.Errorf("none = %v", none)
		}

		// A fixed issue no longer resolves.
		report(false, "m-old")
		if fixed := refs(root, ids["m-old"]); len(fixed) != 0 {
			t.Errorf("fixed = %v", fixed)
		}

		// Requests without mi_ ids don't read the issues.
		store.presetReads = 0
		refs(root, doc.ID, "mi_XYZ")
		if store.presetReads != 0 {
			t.Errorf("issues computed for a doc-only request: %d reads", store.presetReads)
		}
		refs(root, ids["m-hid"], ids["m-hid"], "mi_0000000000000000")
		if store.presetReads != 1 {
			t.Errorf("issues computed %d times, want once", store.presetReads)
		}
	})
}
