// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

type documentSearchBody struct {
	Items []struct {
		ID        string    `json:"id"`
		Kind      string    `json:"kind"`
		Title     string    `json:"title"`
		Subtitle  string    `json:"subtitle"`
		Status    string    `json:"status"`
		Tone      string    `json:"tone"`
		URL       string    `json:"url"`
		UpdatedAt time.Time `json:"updated_at"`
	} `json:"items"`
}

func (b documentSearchBody) ids() []string {
	out := make([]string, len(b.Items))
	for i, it := range b.Items {
		out[i] = it.ID
	}
	return out
}

func TestREST_DocumentSearch(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	role := &domain.Role{ID: NewID("rl"), Name: "developer"}
	project := &domain.Project{ID: NewID("pj"), Name: "hive", TeamID: e.teamA.ID}
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must := func(errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	must(e.store.CreateRole(ctx, role), e.store.CreateProject(ctx, project), e.store.CreateTeam(ctx, teamB))

	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	mk := func(id string, kind domain.DocumentKind, title string, mins int, owner string) *domain.Document {
		d := &domain.Document{ID: id, Kind: kind, Title: title, Content: "secret-body", UpdatedAt: base.Add(time.Duration(mins) * time.Minute)}
		switch kind {
		case domain.DocumentKindTeamMemory:
			d.TeamID = owner
		case domain.DocumentKindProjectMemory:
			d.ProjectID = owner
		case domain.DocumentKindMemory:
			d.AgentID = owner
		case domain.DocumentKindRole:
			d.RoleID = owner
		}
		must(e.store.CreateDocument(ctx, d, domain.ActorNamed("test")))
		return d
	}
	orgDoc := mk("doc_00000000000000a1", domain.DocumentKindOrgMemory, "Org rules", 1, "")
	teamDoc := mk("doc_00000000000000a2", domain.DocumentKindTeamMemory, "Team rules", 5, e.teamA.ID)
	projDoc := mk("doc_00000000000000a3", domain.DocumentKindProjectMemory, "Project rules", 3, project.ID)
	memDoc := mk("doc_00000000000000a4", domain.DocumentKindMemory, "Notes on a1", 4, e.agentA.ID)
	roleDoc := mk("doc_00000000000000b5", domain.DocumentKindRole, "Standards", 2, role.ID)
	otherTeamDoc := mk("doc_00000000000000c6", domain.DocumentKindTeamMemory, "Team B rules", 9, teamB.ID)

	search := func(token, query string) documentSearchBody {
		t.Helper()
		raw := e.expect(http.StatusOK, http.MethodGet, "/v1/documents"+query, token, nil)
		if strings.Contains(string(raw), "secret-body") || strings.Contains(string(raw), `"content"`) {
			t.Fatalf("content leaked: %s", raw)
		}
		return decode[documentSearchBody](t, raw)
	}

	// Empty q: every readable doc across all kinds, newest first.
	got := search("root-tok", "")
	if want := []string{otherTeamDoc.ID, teamDoc.ID, memDoc.ID, projDoc.ID, roleDoc.ID, orgDoc.ID}; !slices.Equal(got.ids(), want) {
		t.Fatalf("empty q = %v, want %v", got.ids(), want)
	}
	want := map[string][4]string{ // kind, status, subtitle, title
		orgDoc.ID:  {"memory_doc", "org", "Organization memory", "Org rules"},
		teamDoc.ID: {"memory_doc", "team", "Team: team-a", "Team rules"},
		projDoc.ID: {"memory_doc", "project", "Project: hive", "Project rules"},
		memDoc.ID:  {"memory_doc", "agent", "Agent: agent-alpha", "Notes on a1"},
		roleDoc.ID: {"role_doc", "role", "Role: developer", "Standards"},
	}
	for _, it := range got.Items {
		w, ok := want[it.ID]
		if !ok {
			continue
		}
		if it.Kind != w[0] || it.Status != w[1] || it.Subtitle != w[2] || it.Title != w[3] ||
			it.Tone != "neutral" || it.URL != "/hive/documents/"+it.ID {
			t.Errorf("item %s = %+v, want %v", it.ID, it, w)
		}
	}
	if got.Items[0].UpdatedAt.IsZero() || !got.Items[0].UpdatedAt.Equal(otherTeamDoc.UpdatedAt) {
		t.Errorf("updated_at = %v", got.Items[0].UpdatedAt)
	}
	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/documents?limit=1", "root-tok", nil)
	if !strings.Contains(string(raw), `"updated_at":"2026-12-18T12:09:00Z"`) {
		t.Errorf("updated_at not RFC 3339: %s", raw)
	}

	// Ranking: exact id > id prefix > title substring (case-insensitive),
	// each by updated_at DESC. "DOC_00000000000000A1" matches orgDoc exactly
	// and no other doc. "doc_00000000000000a" prefixes a1..a4; "a1" is in
	// memDoc's title only.
	if got := search("root-tok", "?q=++DOC_00000000000000A1+"); !slices.Equal(got.ids(), []string{orgDoc.ID}) {
		t.Errorf("exact = %v", got.ids())
	}
	if got := search("root-tok", "?q=doc_00000000000000a"); !slices.Equal(got.ids(), []string{teamDoc.ID, memDoc.ID, projDoc.ID, orgDoc.ID}) {
		t.Errorf("prefix = %v", got.ids())
	}
	if got := search("root-tok", "?q=RULES"); !slices.Equal(got.ids(), []string{otherTeamDoc.ID, teamDoc.ID, projDoc.ID, orgDoc.ID}) {
		t.Errorf("title = %v", got.ids())
	}
	// A title containing another doc's id ranks below the id matches.
	titled := mk("doc_00000000000000d7", domain.DocumentKindOrgMemory, "See doc_00000000000000a3", 20, "")
	if got := search("root-tok", "?q=doc_00000000000000a3"); !slices.Equal(got.ids(), []string{projDoc.ID, titled.ID}) {
		t.Errorf("exact before title = %v", got.ids())
	}
	if got := search("root-tok", "?q=doc_00000000000000"); len(got.Items) != 7 || got.Items[0].ID != titled.ID {
		t.Errorf("prefix tie-break = %v", got.ids())
	}
	must(e.store.DeleteDocument(ctx, titled.ID, nil, domain.ActorNamed("test")))
	if got := search("root-tok", "?q=nomatch"); len(got.Items) != 0 {
		t.Errorf("nomatch = %v", got.ids())
	}

	// kind filter.
	if got := search("root-tok", "?kind=team_memory"); !slices.Equal(got.ids(), []string{otherTeamDoc.ID, teamDoc.ID}) {
		t.Errorf("kind = %v", got.ids())
	}
	if got := search("root-tok", "?kind=role&q=stand"); !slices.Equal(got.ids(), []string{roleDoc.ID}) {
		t.Errorf("kind+q = %v", got.ids())
	}
	if got := search("root-tok", "?kind="); len(got.Items) != 6 {
		t.Errorf("empty kind = %v", got.ids())
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/documents?kind=bogus", "root-tok", nil)

	// limit bounds.
	e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/documents?limit=0", "root-tok", nil)
	e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/documents?limit=51", "root-tok", nil)
	if got := search("root-tok", "?limit=2"); !slices.Equal(got.ids(), []string{otherTeamDoc.ID, teamDoc.ID}) {
		t.Errorf("limit=2 = %v", got.ids())
	}
	for i := range 20 {
		mk(fmt.Sprintf("doc_%016x", 0x100+i), domain.DocumentKindOrgMemory, "bulk", -10-i, "")
	}
	if got := search("root-tok", ""); len(got.Items) != 15 {
		t.Errorf("default limit = %d", len(got.Items))
	}
	if got := search("root-tok", "?limit=50"); len(got.Items) != 26 {
		t.Errorf("limit=50 = %d", len(got.Items))
	}

	// Viewer scoping: the team-a agent reads its team memory but not team-b's,
	// and the newer unreadable doc does not take its limit slot.
	got = search("agent-tok", "?kind=team_memory&limit=1")
	if !slices.Equal(got.ids(), []string{teamDoc.ID}) {
		t.Errorf("agent team = %v", got.ids())
	}
	if got := search("agent-tok", "?q=rules"); slices.Contains(got.ids(), otherTeamDoc.ID) || !slices.Contains(got.ids(), teamDoc.ID) {
		t.Errorf("agent rules = %v", got.ids())
	}

	// A caller who can read nothing gets an empty list, never null or 403.
	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/documents", "reader-tok", nil)
	if !strings.Contains(string(raw), `"items":[]`) {
		t.Errorf("reader = %s", raw)
	}
	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/documents?q=nothing-matches", "root-tok", nil)
	if !strings.Contains(string(raw), `"items":[]`) {
		t.Errorf("empty = %s", raw)
	}

	// GET /v1/documents/{id} still routes to the single document.
	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+orgDoc.ID, "root-tok", nil)
	if !strings.Contains(string(raw), "secret-body") {
		t.Errorf("get by id = %s", raw)
	}

	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/documents", "", nil)
}
