// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestGetDocumentsMetaByIDs(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "alice", TeamID: "t1"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "hive", TeamID: "t1"}))
	docs := []*domain.Document{
		{ID: "d_org", Kind: domain.DocumentKindOrgMemory, Title: "org", Content: "big"},
		{ID: "d_team", Kind: domain.DocumentKindTeamMemory, Title: "team", Content: "big", TeamID: "t1"},
		{ID: "d_proj", Kind: domain.DocumentKindProjectMemory, Title: "proj", Content: "big", ProjectID: "p1"},
		{ID: "d_mem", Kind: domain.DocumentKindMemory, Title: "mem", Content: "big", AgentID: "a1"},
		{ID: "d_role", Kind: domain.DocumentKindRole, Title: "role", Content: "big", RoleID: "r1"},
	}
	for _, d := range docs {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}

	if got, err := s.GetDocumentsMetaByIDs(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty ids = %+v, %v", got, err)
	}
	got, err := s.GetDocumentsMetaByIDs(ctx, []string{"d_org", "d_team", "d_proj", "d_mem", "d_role", "nope"})
	mustDo(t, err)
	if len(got) != len(docs) {
		t.Fatalf("got %d docs, want %d", len(got), len(docs))
	}
	byID := map[string]*domain.Document{}
	for _, d := range got {
		if d.Content != "" {
			t.Errorf("%s: content loaded", d.ID)
		}
		byID[d.ID] = d
	}
	for _, want := range docs {
		d := byID[want.ID]
		if d == nil {
			t.Errorf("%s missing", want.ID)
			continue
		}
		if d.Kind != want.Kind || d.Title != want.Title || d.TeamID != want.TeamID || d.ProjectID != want.ProjectID ||
			d.AgentID != want.AgentID || d.RoleID != want.RoleID || d.CreatedAt.IsZero() {
			t.Errorf("%s = %+v", want.ID, d)
		}
	}
}

func TestListDocumentsMeta(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "alice", TeamID: "t1"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "hive", TeamID: "t1"}))
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	docs := []*domain.Document{
		{ID: "d_org", Kind: domain.DocumentKindOrgMemory, Title: "org", Content: "big", UpdatedAt: base.Add(time.Minute)},
		{ID: "d_team", Kind: domain.DocumentKindTeamMemory, Title: "team", Content: "big", TeamID: "t1", UpdatedAt: base.Add(5 * time.Minute)},
		{ID: "d_proj", Kind: domain.DocumentKindProjectMemory, Title: "proj", Content: "big", ProjectID: "p1", UpdatedAt: base.Add(3 * time.Minute)},
		{ID: "d_mem", Kind: domain.DocumentKindMemory, Title: "mem", Content: "big", AgentID: "a1", UpdatedAt: base.Add(3 * time.Minute)},
		{ID: "d_role", Kind: domain.DocumentKindRole, Title: "role", Content: "big", RoleID: "r1", UpdatedAt: base},
		{ID: "d_org2", Kind: domain.DocumentKindOrgMemory, Title: "org2", Content: "big", UpdatedAt: base.Add(10 * time.Minute)},
	}
	for _, d := range docs {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}

	ids := func(docs []*domain.Document) []string {
		out := make([]string, len(docs))
		for i, d := range docs {
			if d.Content != "" {
				t.Errorf("%s: content loaded", d.ID)
			}
			out[i] = d.ID
		}
		return out
	}
	got, err := s.ListDocumentsMeta(ctx, "")
	mustDo(t, err)
	// d_mem and d_proj share updated_at and fall back to id order.
	if want := []string{"d_org2", "d_team", "d_mem", "d_proj", "d_org", "d_role"}; !slices.Equal(ids(got), want) {
		t.Errorf("all = %v, want %v", ids(got), want)
	}
	got, err = s.ListDocumentsMeta(ctx, domain.DocumentKindOrgMemory)
	mustDo(t, err)
	if want := []string{"d_org2", "d_org"}; !slices.Equal(ids(got), want) {
		t.Errorf("org = %v, want %v", ids(got), want)
	}
	got, err = s.ListDocumentsMeta(ctx, domain.DocumentKindRole)
	mustDo(t, err)
	if want := []string{"d_role"}; !slices.Equal(ids(got), want) || got[0].RoleID != "r1" {
		t.Errorf("role = %+v", got)
	}
}
