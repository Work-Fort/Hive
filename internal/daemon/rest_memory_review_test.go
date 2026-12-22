// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

type reviewBody struct {
	Level     string `json:"level"`
	OwnerID   string `json:"owner_id"`
	OwnerName string `json:"owner_name"`
	Documents []struct {
		ID           string             `json:"id"`
		Title        string             `json:"title"`
		Level        string             `json:"level"`
		OwnerID      string             `json:"owner_id"`
		OwnerName    string             `json:"owner_name"`
		GivenBy      string             `json:"given_by"`
		PromotedFrom []memorySourceBody `json:"promoted_from"`
		Content      string             `json:"content"`
	} `json:"documents"`
	Unreadable int `json:"unreadable"`
}

func (b reviewBody) ids() []string {
	out := make([]string, len(b.Documents))
	for i, d := range b.Documents {
		out[i] = d.ID
	}
	return out
}

func TestREST_MemoryReview(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	must := func(errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must(e.store.CreateTeam(ctx, teamB))
	agentB := &domain.Agent{ID: "agent-bravo", Name: "agent-bravo", TeamID: teamB.ID, Project: "hive"}
	project := &domain.Project{ID: NewID("pj"), Name: "hive", TeamID: e.teamA.ID}
	must(e.store.CreateProject(ctx, project), e.store.CreateAgent(ctx, agentB))
	role := &domain.Role{ID: NewID("rl"), Name: "developer"}
	must(e.store.CreateRole(ctx, role))

	mk := func(id string, kind domain.DocumentKind, title, owner string) *domain.Document {
		d := &domain.Document{ID: id, Kind: kind, Title: title, Content: "body of " + title}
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
	org := mk("doc_org", domain.DocumentKindOrgMemory, "Org rule", "")
	teamA := mk("doc_team_a", domain.DocumentKindTeamMemory, "Team A rule", e.teamA.ID)
	teamBDoc := mk("doc_team_b", domain.DocumentKindTeamMemory, "Team B rule", teamB.ID)
	proj := mk("doc_proj", domain.DocumentKindProjectMemory, "Project rule", project.ID)
	alpha := mk("doc_alpha", domain.DocumentKindMemory, "Alpha note", e.agentA.ID)
	ops := mk("doc_ops", domain.DocumentKindMemory, "Ops note", e.opsName)
	bravo := mk("doc_bravo", domain.DocumentKindMemory, "Bravo note", agentB.ID)
	roleDoc := mk("doc_role", domain.DocumentKindRole, "Standards", role.ID)

	review := func(token, query string) reviewBody {
		t.Helper()
		raw := e.expect(http.StatusOK, http.MethodGet, "/v1/memory/review"+query, token, nil)
		var b reviewBody
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return b
	}

	t.Run("org lists org, project and team memory", func(t *testing.T) {
		b := review("root-tok", "?level=org")
		want := []string{org.ID, proj.ID, teamA.ID, teamBDoc.ID}
		if !slices.Equal(b.ids(), want) {
			t.Fatalf("ids = %v, want %v", b.ids(), want)
		}
		if b.Documents[2].OwnerName != "team-a" || b.Documents[1].OwnerName != "hive" {
			t.Errorf("owner names = %+v", b.Documents)
		}
		for _, d := range b.Documents {
			if d.Content != "" {
				t.Errorf("content without content=true: %+v", d)
			}
		}
	})

	t.Run("team lists its memory then its agents'", func(t *testing.T) {
		b := review("root-tok", "?level=team&owner=team-a&content=true")
		want := []string{teamA.ID, alpha.ID, ops.ID}
		if !slices.Equal(b.ids(), want) {
			t.Fatalf("ids = %v, want %v", b.ids(), want)
		}
		if b.OwnerID != e.teamA.ID || b.OwnerName != "team-a" || b.Level != "team" {
			t.Errorf("header = %+v", b)
		}
		if b.Documents[1].Content != "body of Alpha note" || b.Documents[1].Level != "agent" {
			t.Errorf("agent doc = %+v", b.Documents[1])
		}
	})

	t.Run("project lists its memory then its agents'", func(t *testing.T) {
		b := review("root-tok", "?level=project&owner=hive")
		want := []string{proj.ID, bravo.ID}
		if !slices.Equal(b.ids(), want) {
			t.Fatalf("ids = %v, want %v", b.ids(), want)
		}
	})

	t.Run("agent lists its own memory", func(t *testing.T) {
		b := review("root-tok", "?level=agent&owner=agent-alpha")
		if !slices.Equal(b.ids(), []string{alpha.ID}) {
			t.Fatalf("ids = %v", b.ids())
		}
	})

	t.Run("bad requests", func(t *testing.T) {
		e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/memory/review?level=org&owner=team-a", "root-tok", nil)
		e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/memory/review?level=team", "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, "/v1/memory/review?level=team&owner=nope", "root-tok", nil)
	})

	t.Run("caller without read access to the level is refused", func(t *testing.T) {
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/memory/review?level=team&owner=team-b", "agent-tok", nil)
	})

	t.Run("marks are set, listed, versioned and restored", func(t *testing.T) {
		raw := e.expect(http.StatusOK, http.MethodPatch, "/v1/memory/"+teamA.ID+"/marks", "root-tok", map[string]any{
			"given_by": "kaz",
			"promoted_from": []map[string]string{
				{"document_id": "doc_gone1", "level": "agent", "owner_id": e.agentA.ID},
				{"document_id": "doc_gone2", "level": "agent", "owner_id": e.opsName},
			},
		})
		var d documentResponse
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		if d.GivenBy != "kaz" || len(d.PromotedFrom) != 2 || d.PromotedFrom[1].DocumentID != "doc_gone2" {
			t.Fatalf("marks = %+v", d)
		}

		// Omitted marks are kept; an unchanged save records no version.
		e.expect(http.StatusOK, http.MethodPatch, "/v1/memory/"+teamA.ID+"/marks", "root-tok", map[string]any{"given_by": "kaz"})
		revs, err := e.store.ListDocumentRevisions(ctx, teamA.ID, 0, 10)
		must(err)
		if len(revs) != 2 {
			t.Fatalf("revisions = %d, want 2", len(revs))
		}

		b := review("root-tok", "?level=team&owner="+e.teamA.ID)
		if b.Documents[0].GivenBy != "kaz" || len(b.Documents[0].PromotedFrom) != 2 {
			t.Errorf("review marks = %+v", b.Documents[0])
		}
		if got := string(e.expect(http.StatusOK, http.MethodGet, "/v1/memory/"+teamA.ID, "root-tok", nil)); !strings.Contains(got, `"GivenBy":"kaz"`) {
			t.Errorf("get memory = %s", got)
		}

		// A content edit keeps the marks.
		e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/memory/"+teamA.ID, "root-tok",
			map[string]string{"title": "Team A rule", "content": "edited"})
		got, err := e.store.GetDocument(ctx, teamA.ID)
		must(err)
		if got.GivenBy != "kaz" || len(got.PromotedFrom) != 2 {
			t.Fatalf("marks after edit = %+v", got)
		}

		// Delete and restore bring the marks back.
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/documents/"+teamA.ID, "root-tok", nil)
		e.expect(http.StatusOK, http.MethodPost, "/v1/documents/"+teamA.ID+"/revisions/4/restore", "root-tok", nil)
		got, err = e.store.GetDocument(ctx, teamA.ID)
		must(err)
		if got.GivenBy != "kaz" || len(got.PromotedFrom) != 2 || got.Content != "edited" {
			t.Fatalf("restored = %+v", got)
		}

		// Clearing.
		raw = e.expect(http.StatusOK, http.MethodPatch, "/v1/memory/"+teamA.ID+"/marks", "root-tok",
			map[string]any{"given_by": "", "promoted_from": []any{}})
		if strings.Contains(string(raw), "GivenBy") || strings.Contains(string(raw), "PromotedFrom") {
			t.Errorf("cleared marks still shown: %s", raw)
		}
	})

	t.Run("marks are checked", func(t *testing.T) {
		e.expect(http.StatusNotFound, http.MethodPatch, "/v1/memory/"+roleDoc.ID+"/marks", "root-tok", map[string]any{"given_by": "kaz"})
		e.expect(http.StatusNotFound, http.MethodPatch, "/v1/memory/doc_missing/marks", "root-tok", map[string]any{"given_by": "kaz"})
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v1/memory/"+proj.ID+"/marks", "root-tok", map[string]any{
			"promoted_from": []map[string]string{{"document_id": "doc_x", "level": "org", "owner_id": "x"}},
		})
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v1/memory/"+proj.ID+"/marks", "root-tok", map[string]any{
			"promoted_from": []map[string]string{
				{"document_id": "doc_x", "level": "agent", "owner_id": "a"},
				{"document_id": "doc_x", "level": "agent", "owner_id": "b"},
			},
		})
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v1/memory/"+proj.ID+"/marks", "root-tok", map[string]any{"given_by": " kaz"})
	})

	t.Run("marks need write access", func(t *testing.T) {
		e.expect(http.StatusForbidden, http.MethodPatch, "/v1/memory/"+teamBDoc.ID+"/marks", "agent-tok", map[string]any{"given_by": "kaz"})
		e.expect(http.StatusOK, http.MethodPatch, "/v1/memory/"+alpha.ID+"/marks", "root-tok", map[string]any{"given_by": "kaz"})
	})
}

func TestMCP_MemoryReview(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	e.grant(e.agentA.ID, "self", "memory:read", "memory:write")
	own := &domain.Document{ID: "doc_own", Kind: domain.DocumentKindMemory, AgentID: e.agentA.ID, Title: "Own", Content: "mine"}
	team := &domain.Document{ID: "doc_team", Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID, Title: "Team", Content: "shared"}
	for _, d := range []*domain.Document{own, team} {
		if err := e.store.CreateDocument(ctx, d, domain.ActorNamed("test")); err != nil {
			t.Fatal(err)
		}
	}
	deps := MCPDeps{Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz}
	c := contextWithAgentID(hiveauth.ContextWithIdentity(ctx,
		hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: "mtls"}), e.agentA.ID)

	okText := func(res *mcp.CallToolResult) string {
		t.Helper()
		if res.IsError {
			t.Fatalf("tool error: %s", resultText(t, res))
		}
		return resultText(t, res)
	}
	res := callTool(t, makeReviewMemory(deps), c, map[string]any{"level": "agent", "content": true})
	if text := okText(res); !strings.Contains(text, `"doc_own"`) || !strings.Contains(text, `"mine"`) {
		t.Fatalf("review agent = %s", text)
	}
	res = callTool(t, makeReviewMemory(deps), c, map[string]any{"level": "team"})
	if text := okText(res); !strings.Contains(text, `"doc_team"`) || !strings.Contains(text, `"doc_own"`) {
		t.Fatalf("review team = %s", text)
	}
	if res := callTool(t, makeReviewMemory(deps), c, map[string]any{"level": "bogus"}); !res.IsError {
		t.Error("bogus level accepted")
	}

	res = callTool(t, makeMarkMemory(deps), c, map[string]any{
		"id": own.ID, "given_by": "kaz",
		"promoted_from": []any{map[string]any{"document_id": "doc_x", "level": "agent", "owner_id": "a1"}},
	})
	okText(res)
	got, err := e.store.GetDocument(ctx, own.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GivenBy != "kaz" || len(got.PromotedFrom) != 1 || got.PromotedFrom[0].OwnerID != "a1" {
		t.Fatalf("marks = %+v", got)
	}
	if res := callTool(t, makeMarkMemory(deps), c, map[string]any{"id": own.ID}); !res.IsError {
		t.Error("mark without marks accepted")
	}
}
