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
