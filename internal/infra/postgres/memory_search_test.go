// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func searchIDs(t *testing.T, s *Store, q domain.MemorySearch) []string {
	t.Helper()
	hits, err := s.SearchMemory(context.Background(), q)
	if err != nil {
		t.Fatalf("SearchMemory(%+v): %v", q, err)
	}
	ids := []string{}
	for _, h := range hits {
		ids = append(ids, h.Document.ID)
	}
	return ids
}

// setDocumentLoad changes only the load of document id.
func setDocumentLoad(ctx context.Context, s *Store, id string, load domain.DocumentLoad) error {
	d, err := s.GetDocument(ctx, id)
	if err != nil {
		return err
	}
	return errOf(s.UpdateDocument(ctx, id, domain.DocumentUpdate{Title: d.Title, Content: d.Content, Load: load}, domain.ActorNamed("test")))
}

func TestDocumentLoad(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		s.CreateDocument(ctx, &domain.Document{ID: "plain", Kind: domain.DocumentKindOrgMemory, Title: "Plain"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "ref", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "Ref",
			Load: domain.DocumentLoadReference}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "role", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "Guide"}, domain.ActorNamed("test")))

	for id, want := range map[string]domain.DocumentLoad{"plain": domain.DocumentLoadAlways, "ref": domain.DocumentLoadReference, "role": domain.DocumentLoadAlways} {
		if d, err := s.GetDocument(ctx, id); err != nil || d.Load != want {
			t.Errorf("%s load = %+v, %v; want %s", id, d, err, want)
		}
	}
	if docs, err := s.ListTeamMemory(ctx, "t1"); err != nil || len(docs) != 1 || docs[0].Load != domain.DocumentLoadReference {
		t.Errorf("team memory = %+v, %v", docs, err)
	}
	if docs, err := s.GetDocumentsMetaByIDs(ctx, []string{"ref"}); err != nil || len(docs) != 1 || docs[0].Load != domain.DocumentLoadReference {
		t.Errorf("meta = %+v, %v", docs, err)
	}

	// Role documents are always loaded; bad loads are refused.
	if err := s.CreateDocument(ctx, &domain.Document{ID: "role2", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "X",
		Load: domain.DocumentLoadReference}, domain.ActorNamed("test")); !errors.Is(err, domain.ErrInvalidDocumentLoad) {
		t.Errorf("reference role document = %v", err)
	}
	if err := s.CreateDocument(ctx, &domain.Document{ID: "bad", Kind: domain.DocumentKindOrgMemory, Title: "X", Load: "sometimes"}, domain.ActorNamed("test")); !errors.Is(err, domain.ErrInvalidDocumentLoad) {
		t.Errorf("bad load = %v", err)
	}
	if err := setDocumentLoad(ctx, s, "role", domain.DocumentLoadReference); err == nil {
		t.Error("role document set to reference")
	}

	mustDo(t, setDocumentLoad(ctx, s, "plain", domain.DocumentLoadReference), setDocumentLoad(ctx, s, "ref", domain.DocumentLoadAlways))
	if d, _ := s.GetDocument(ctx, "plain"); d.Load != domain.DocumentLoadReference {
		t.Errorf("plain after set = %s", d.Load)
	}
	if d, _ := s.GetDocument(ctx, "ref"); d.Load != domain.DocumentLoadAlways {
		t.Errorf("ref after set = %s", d.Load)
	}
	// Content updates keep the load.
	mustDo(t, errOf(s.UpdateSharedMemory(ctx, domain.DocumentKindOrgMemory, "plain", domain.DocumentUpdate{Title: "Plain 2", Content: "body"}, domain.ActorNamed("bob"))))
	if d, _ := s.GetDocument(ctx, "plain"); d.Load != domain.DocumentLoadReference {
		t.Errorf("plain after update = %s", d.Load)
	}
	if err := setDocumentLoad(ctx, s, "nope", domain.DocumentLoadAlways); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("set unknown = %v", err)
	}
}

func TestSearchMemory(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "two"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "showrunner", TeamID: "t1"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "writer", TeamID: "t1"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}))
	docs := []*domain.Document{
		{ID: "bible", Kind: domain.DocumentKindProjectMemory, ProjectID: "p1", Title: "Series bible",
			Content: "The detective's character arc spans three seasons.", Load: domain.DocumentLoadReference},
		{ID: "ideas", Kind: domain.DocumentKindProjectMemory, ProjectID: "p1", Title: "Ideas",
			Content: "A bible of loose ideas; nothing about arcs."},
		{ID: "deploy", Kind: domain.DocumentKindOrgMemory, Title: "Deploy checklist", Content: "Run the release workflow."},
		{ID: "team2", Kind: domain.DocumentKindTeamMemory, TeamID: "t2", Title: "Conventions", Content: "Deploying on Fridays is banned."},
		{ID: "notes", Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "Notes", Content: "Remember the bible."},
		{ID: "role", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "Bible for devs", Content: "bible"},
	}
	for _, d := range docs {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}

	// Title matches rank first; role documents are never memory.
	got := searchIDs(t, s, domain.MemorySearch{Query: "bible"})
	if len(got) != 3 || got[0] != "bible" || slices.Contains(got, "role") || !slices.Contains(got, "ideas") || !slices.Contains(got, "notes") {
		t.Errorf("bible = %v", got)
	}
	// Every word must match; stemming and prefixes match too.
	if got := searchIDs(t, s, domain.MemorySearch{Query: "character ARC"}); !slices.Equal(got, []string{"bible"}) {
		t.Errorf("character arc = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "deploy"}); len(got) != 2 {
		t.Errorf("deploy (stems/prefix) = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "chara"}); !slices.Equal(got, []string{"bible"}) {
		t.Errorf("prefix = %v", got)
	}
	// Query syntax is not interpreted.
	if got := searchIDs(t, s, domain.MemorySearch{Query: `"bible" OR NOT -* :(`}); len(got) != 0 && !slices.Contains(got, "bible") {
		t.Errorf("syntax = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "  ?!  "}); len(got) != 0 {
		t.Errorf("no words = %v", got)
	}

	// Filters by kind and owner, and the limit.
	if got := searchIDs(t, s, domain.MemorySearch{Query: "bible", Kinds: []domain.DocumentKind{domain.DocumentKindMemory}}); !slices.Equal(got, []string{"notes"}) {
		t.Errorf("agent level = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "bible", OwnerID: "p1"}); len(got) != 2 || got[0] != "bible" {
		t.Errorf("owner p1 = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "deploy", Kinds: []domain.DocumentKind{domain.DocumentKindTeamMemory}, OwnerID: "t1"}); len(got) != 0 {
		t.Errorf("owner t1 = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "bible", Limit: 1}); !slices.Equal(got, []string{"bible"}) {
		t.Errorf("limit = %v", got)
	}

	// Hits carry metadata and a snippet with the matches in bold.
	hits, err := s.SearchMemory(ctx, domain.MemorySearch{Query: "detective"})
	mustDo(t, err)
	if len(hits) != 1 {
		t.Fatalf("detective = %+v", hits)
	}
	h := hits[0]
	if h.Document.Title != "Series bible" || h.Document.ProjectID != "p1" || h.Document.Load != domain.DocumentLoadReference ||
		h.Document.Content != "" || h.Document.UpdatedAt.IsZero() || !strings.Contains(strings.ToLower(h.Snippet), "**detective") {
		t.Errorf("hit = %+v", h)
	}

	// The index follows updates and deletes, including cascades.
	mustDo(t, errOf(s.UpdateSharedMemory(ctx, domain.DocumentKindOrgMemory, "deploy", domain.DocumentUpdate{Title: "Rollout steps", Content: "Ship it carefully."}, domain.ActorNamed("bob"))))
	if got := searchIDs(t, s, domain.MemorySearch{Query: "checklist"}); len(got) != 0 {
		t.Errorf("old title still found: %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "carefully rollout"}); !slices.Equal(got, []string{"deploy"}) {
		t.Errorf("new content = %v", got)
	}
	mustDo(t, s.DeleteDocument(ctx, "notes", nil, domain.ActorNamed("test")), s.DeleteTeam(ctx, "t2", domain.ActorNamed("test")), s.DeleteProject(ctx, "p1", domain.ActorNamed("test")))
	if got := searchIDs(t, s, domain.MemorySearch{Query: "bible"}); len(got) != 0 {
		t.Errorf("after deletes, bible = %v", got)
	}
	if got := searchIDs(t, s, domain.MemorySearch{Query: "fridays"}); len(got) != 0 {
		t.Errorf("after team delete = %v", got)
	}
}
