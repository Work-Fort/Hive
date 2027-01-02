// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestProjectStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}), s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "two"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "sharkfin", TeamID: "t1"}),
		s.CreateProject(ctx, &domain.Project{ID: "p2", Name: "hive", TeamID: "t1"}),
		s.CreateProject(ctx, &domain.Project{ID: "p3", Name: "nexus", TeamID: "t2"}))

	for name, p := range map[string]*domain.Project{
		"taken name":   {ID: "x1", Name: "sharkfin", TeamID: "t2"},
		"bad name":     {ID: "x2", Name: "Shark Fin", TeamID: "t1"},
		"unknown team": {ID: "x3", Name: "other", TeamID: "nope"},
	} {
		if err := s.CreateProject(ctx, p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := s.CreateProject(ctx, &domain.Project{ID: "x1", Name: "sharkfin", TeamID: "t2"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("taken name = %v", err)
	}

	all, err := s.ListProjects(ctx, "")
	mustDo(t, err)
	if len(all) != 3 || all[0].Name != "hive" || all[1].Name != "nexus" || all[2].Name != "sharkfin" {
		t.Errorf("all projects = %+v", all)
	}
	if ps, err := s.ListProjects(ctx, "t1"); err != nil || len(ps) != 2 {
		t.Errorf("t1 projects = %+v, %v", ps, err)
	}
	if p, err := s.LookupProjectByName(ctx, "sharkfin"); err != nil || p.ID != "p1" || p.TeamID != "t1" {
		t.Errorf("lookup = %+v, %v", p, err)
	}
	if _, err := s.GetProject(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get unknown = %v", err)
	}

	// Agents name their project; unknown names are refused.
	mustDo(t, s.CreateAgent(ctx, &domain.Agent{ID: "lead", Name: "sharkfin-lead", TeamID: "t1", Project: "sharkfin"}))
	if a, err := s.GetAgent(ctx, "lead"); err != nil || a.Project != "sharkfin" {
		t.Errorf("agent = %+v, %v", a, err)
	}
	if err := s.CreateAgent(ctx, &domain.Agent{ID: "x", Name: "x", TeamID: "t1", Project: "nope"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("agent in unknown project = %v", err)
	}
	a, err := s.GetAgent(ctx, "lead")
	mustDo(t, err)
	a.Project = "nope"
	if err := s.UpdateAgent(ctx, a); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("move to unknown project = %v", err)
	}
	a.Project = "hive"
	mustDo(t, s.UpdateAgent(ctx, a))
	if a, err := s.GetAgent(ctx, "lead"); err != nil || a.Project != "hive" {
		t.Errorf("moved agent = %+v, %v", a, err)
	}

	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "pm", Kind: domain.DocumentKindProjectMemory, Title: "T", ProjectID: "p2"}, domain.ActorNamed("test")))
	if err := s.DeleteProject(ctx, "p2", domain.ActorNamed("test")); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("delete project with agents = %v", err)
	}
	a.Project = ""
	mustDo(t, s.UpdateAgent(ctx, a), s.DeleteProject(ctx, "p2", domain.ActorNamed("test")))
	if _, err := s.GetDocument(ctx, "pm"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("project memory after delete = %v", err)
	}
	if err := s.DeleteProject(ctx, "p2", domain.ActorNamed("test")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete twice = %v", err)
	}

	// A team goes with its projects, unless agents of other teams belong to them.
	mustDo(t, s.CreateAgent(ctx, &domain.Agent{ID: "other", Name: "nexus-dev", TeamID: "t1", Project: "nexus"}))
	if err := s.DeleteTeam(ctx, "t2", domain.ActorNamed("test")); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("delete team with project agents = %v", err)
	}
	mustDo(t, s.DeleteAgent(ctx, "other", domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "nm", Kind: domain.DocumentKindProjectMemory, Title: "T", ProjectID: "p3"}, domain.ActorNamed("test")),
		s.DeleteTeam(ctx, "t2", domain.ActorNamed("test")))
	if _, err := s.GetProject(ctx, "p3"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("project of deleted team = %v", err)
	}
	if _, err := s.GetDocument(ctx, "nm"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("project memory of deleted team = %v", err)
	}
}

func TestOrgAndProjectMemoryStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "sharkfin", TeamID: "t1"}),
		s.CreateProject(ctx, &domain.Project{ID: "p2", Name: "hive", TeamID: "t1"}))

	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i, kind := range []domain.DocumentKind{domain.DocumentKindOrgMemory, domain.DocumentKindProjectMemory} {
		project := ""
		if kind == domain.DocumentKindProjectMemory {
			project = "p1"
		}
		for j, id := range []string{"old", "new"} {
			mustDo(t, s.CreateDocument(ctx, &domain.Document{
				ID: string(kind) + "-" + id, Kind: kind, Title: id, ProjectID: project,
				AuthorID: "alice", UpdatedBy: "alice", CreatedAt: at, UpdatedAt: at.Add(time.Duration(i+j) * time.Hour),
			}, domain.ActorNamed("test")))
		}
	}
	check := func(name string, docs []*domain.Document, err error, want ...string) {
		t.Helper()
		mustDo(t, err)
		if len(docs) != len(want) {
			t.Fatalf("%s: got %d docs, want %v", name, len(docs), want)
		}
		for i, d := range docs {
			if d.ID != want[i] {
				t.Errorf("%s: doc %d = %s, want %v", name, i, d.ID, want)
			}
		}
	}
	docs, err := s.ListOrgMemory(ctx)
	check("org", docs, err, "org_memory-new", "org_memory-old")
	docs, err = s.ListProjectMemory(ctx, "p1")
	check("project", docs, err, "project_memory-new", "project_memory-old")
	if docs[0].ProjectID != "p1" || docs[0].Kind != domain.DocumentKindProjectMemory {
		t.Errorf("project doc = %+v", docs[0])
	}
	docs, err = s.ListProjectMemory(ctx, "p2")
	check("other project", docs, err)

	mustDo(t, errOf(s.UpdateSharedMemory(ctx, domain.DocumentKindOrgMemory, "org_memory-old", domain.DocumentUpdate{Title: "renamed", Content: "body"}, domain.ActorNamed("bob"))))
	docs, err = s.ListOrgMemory(ctx)
	check("org after update", docs, err, "org_memory-old", "org_memory-new")
	if d := docs[0]; d.Title != "renamed" || d.Content != "body" || d.AuthorID != "alice" || d.UpdatedBy != "bob" {
		t.Errorf("updated = %+v", d)
	}
	if err := errOf(s.UpdateSharedMemory(ctx, domain.DocumentKindOrgMemory, "project_memory-old", domain.DocumentUpdate{Title: "x", Content: "x"}, domain.ActorNamed("eve"))); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update project memory as org memory = %v", err)
	}

	for name, d := range map[string]*domain.Document{
		"org with owner":        {ID: "x1", Kind: domain.DocumentKindOrgMemory, TeamID: "t1"},
		"project without owner": {ID: "x2", Kind: domain.DocumentKindProjectMemory},
		"project as team":       {ID: "x3", Kind: domain.DocumentKindProjectMemory, TeamID: "t1"},
		"team with project":     {ID: "x4", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", ProjectID: "p1"},
		"memory with project":   {ID: "x5", Kind: domain.DocumentKindMemory, ProjectID: "p1"},
	} {
		if err := s.CreateDocument(ctx, d, domain.ActorNamed("test")); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := s.CreateDocument(ctx, &domain.Document{ID: "x6", Kind: domain.DocumentKindProjectMemory, ProjectID: "nope"}, domain.ActorNamed("test")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("memory of unknown project = %v", err)
	}
}

func TestMemoryLevelsMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "sharkfin", TeamID: "t1"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "t1", Project: "sharkfin"}),
		s.CreateDocument(ctx, &domain.Document{ID: "role", Kind: domain.DocumentKindRole, Title: "R", Content: "rc", RoleID: "r1"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "mem", Kind: domain.DocumentKindMemory, Title: "M", Content: "mc", AgentID: "a1"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "team", Kind: domain.DocumentKindTeamMemory, Title: "T", TeamID: "t1", AuthorID: "al", UpdatedBy: "bo"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "org", Kind: domain.DocumentKindOrgMemory, Title: "O"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "proj", Kind: domain.DocumentKindProjectMemory, Title: "P", ProjectID: "p1"}, domain.ActorNamed("test")))
	before, err := s.GetDocument(ctx, "team")
	mustDo(t, err)

	goose.SetBaseFS(embedMigrations)
	mustDo(t, goose.SetDialect(gooseDialect), goose.DownTo(s.pool, "migrations", 23), goose.Up(s.pool, "migrations"))

	after, err := s.GetDocument(ctx, "team")
	mustDo(t, err)
	if after.TeamID != "t1" || after.AuthorID != "al" || after.UpdatedBy != "bo" || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("team memory after migration = %+v, want %+v", after, before)
	}
	for _, id := range []string{"role", "mem"} {
		if _, err := s.GetDocument(ctx, id); err != nil {
			t.Errorf("%s after migration: %v", id, err)
		}
	}
	for _, id := range []string{"org", "proj"} {
		if _, err := s.GetDocument(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s after down = %v", id, err)
		}
	}
	if a, err := s.GetAgent(ctx, "a1"); err != nil || a.Project != "" {
		t.Errorf("agent after down = %+v, %v", a, err)
	}
	if ps, err := s.ListProjects(ctx, ""); err != nil || len(ps) != 0 {
		t.Errorf("projects after down = %+v, %v", ps, err)
	}
}
