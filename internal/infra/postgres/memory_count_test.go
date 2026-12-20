// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"slices"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestCountMemory(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if got, err := s.CountMemory(ctx); err != nil || len(got) != 0 {
		t.Errorf("empty store = %+v, %v", got, err)
	}
	ref := domain.DocumentLoadReference
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "two"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "hive", TeamID: "t1"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "t1"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}))
	for _, d := range []*domain.Document{
		{ID: "o1", Kind: domain.DocumentKindOrgMemory, Title: "o1"},
		{ID: "o2", Kind: domain.DocumentKindOrgMemory, Title: "o2", Load: ref},
		{ID: "t1a", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "t1a"},
		{ID: "t1b", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "t1b"},
		{ID: "t2r", Kind: domain.DocumentKindTeamMemory, TeamID: "t2", Title: "t2r", Load: ref},
		{ID: "pr", Kind: domain.DocumentKindProjectMemory, ProjectID: "p1", Title: "pr", Load: ref},
		{ID: "m", Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "m"},
		{ID: "role", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "role"},
	} {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}
	got, err := s.CountMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.MemoryCount{
		{Kind: domain.DocumentKindMemory, OwnerID: "a1", Always: 1},
		{Kind: domain.DocumentKindOrgMemory, Always: 1, Reference: 1},
		{Kind: domain.DocumentKindProjectMemory, OwnerID: "p1", Reference: 1},
		{Kind: domain.DocumentKindTeamMemory, OwnerID: "t1", Always: 2},
		{Kind: domain.DocumentKindTeamMemory, OwnerID: "t2", Reference: 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("counts = %+v, want %+v", got, want)
	}
}
