// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"testing"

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
		mustDo(t, s.CreateDocument(ctx, d))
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
