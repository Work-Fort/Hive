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

func TestTeamMemoryStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}), s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "two"}))

	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, d := range []struct {
		id  string
		age time.Duration
	}{{"old", time.Hour}, {"b", 0}, {"a", 0}, {"frac", -500 * time.Millisecond}} {
		mustDo(t, s.CreateDocument(ctx, &domain.Document{
			ID: d.id, Kind: domain.DocumentKindTeamMemory, Title: d.id, TeamID: "t1",
			AuthorID: "alice", UpdatedBy: "alice", CreatedAt: at, UpdatedAt: at.Add(-d.age),
		}, domain.ActorNamed("test")))
	}
	order := func(want ...string) []*domain.Document {
		t.Helper()
		docs, err := s.ListTeamMemory(ctx, "t1")
		mustDo(t, err)
		if len(docs) != len(want) {
			t.Fatalf("got %d docs, want %v", len(docs), want)
		}
		for i, d := range docs {
			if d.ID != want[i] {
				t.Errorf("doc %d = %s, want %v", i, d.ID, want)
			}
		}
		return docs
	}
	order("frac", "a", "b", "old")

	mustDo(t, errOf(s.UpdateTeamMemory(ctx, "t1", "old", domain.DocumentUpdate{Title: "new title", Content: "body"}, domain.ActorNamed("bob"))))
	got := order("old", "frac", "a", "b")[0]
	if got.Title != "new title" || got.Content != "body" || got.AuthorID != "alice" || got.UpdatedBy != "bob" ||
		got.TeamID != "t1" || got.Kind != domain.DocumentKindTeamMemory {
		t.Errorf("updated = %+v", got)
	}
	if err := errOf(s.UpdateTeamMemory(ctx, "t2", "old", domain.DocumentUpdate{Title: "x", Content: "x"}, domain.ActorNamed("eve"))); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update through another team = %v", err)
	}

	for name, d := range map[string]*domain.Document{
		"no owner":   {ID: "x1", Kind: domain.DocumentKindTeamMemory},
		"wrong kind": {ID: "x2", Kind: domain.DocumentKindMemory, TeamID: "t1"},
	} {
		if err := s.CreateDocument(ctx, d, domain.ActorNamed("test")); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	mustDo(t, s.CreateBasePrompt(ctx, &domain.BasePrompt{ID: "bp1", Name: "p1", Content: "c", TeamID: "t1", Enabled: true}))
	mustDo(t, s.DeleteTeam(ctx, "t1", domain.ActorNamed("test")))
	order()
	if _, err := s.GetBasePrompt(ctx, "bp1"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("team prompt after team delete = %v", err)
	}
	if err := s.CreateDocument(ctx, &domain.Document{ID: "x3", Kind: domain.DocumentKindTeamMemory, TeamID: "t1"}, domain.ActorNamed("test")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("document in deleted team = %v", err)
	}
	if err := s.CreateBasePrompt(ctx, &domain.BasePrompt{ID: "bp2", Name: "p2", Content: "c", TeamID: "t1"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("prompt in deleted team = %v", err)
	}
}

func TestBasePromptTeamAndMemberships(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}), s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "two"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a-id", Name: "a", TeamID: "t1"}),
		s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "t2", Kind: domain.MemberKindAgent, Principal: "a-id"}))

	ms, err := s.ListTeamMemberships(ctx, domain.MemberKindAgent, "a-id")
	mustDo(t, err)
	if len(ms) != 2 || ms[0].TeamID != "t1" || ms[0].Explicit || ms[1].TeamID != "t2" || !ms[1].Explicit {
		t.Errorf("memberships = %+v", ms)
	}
	if ms, err := s.ListTeamMemberships(ctx, domain.MemberKindUser, "a-id"); err != nil || len(ms) != 0 {
		t.Errorf("user memberships = %+v, %v", ms, err)
	}
	if ms, err := s.ListTeamMemberships(ctx, domain.MemberKindAgent, "a"); err != nil || len(ms) != 0 {
		t.Errorf("memberships by agent name = %+v, %v", ms, err)
	}

	b := &domain.BasePrompt{ID: "bp1", Name: "p1", Content: "c", TeamID: "t1", Enabled: true}
	mustDo(t, s.CreateBasePrompt(ctx, b))
	from := "t1"
	for _, team := range []string{"t2", "", "t1"} {
		mustDo(t, errOf(s.UpdateBasePrompt(ctx, "bp1", from, domain.BasePromptUpdate{TeamID: &team}, domain.ActorNamed("test"))))
		from = team
		got, err := s.GetBasePrompt(ctx, "bp1")
		mustDo(t, err)
		if got.TeamID != team || got.Content != "c" {
			t.Errorf("after move to %q = %+v", team, got)
		}
	}
}

func TestTeamPromptsAndMemoryMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "t1"}),
		s.CreateDocument(ctx, &domain.Document{ID: "role", Kind: domain.DocumentKindRole, Title: "R", Content: "rc", RoleID: "r1"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "mem", Kind: domain.DocumentKindMemory, Title: "M", Content: "mc", AgentID: "a1"}, domain.ActorNamed("test")),
		s.CreateDocument(ctx, &domain.Document{ID: "team", Kind: domain.DocumentKindTeamMemory, Title: "T", TeamID: "t1"}, domain.ActorNamed("test")),
		s.CreateBasePrompt(ctx, &domain.BasePrompt{ID: "bp1", Name: "p1", Content: "c", TeamID: "t1"}))
	before, err := s.GetDocument(ctx, "mem")
	mustDo(t, err)

	goose.SetBaseFS(embedMigrations)
	mustDo(t, goose.SetDialect(gooseDialect), goose.DownTo(s.pool, "migrations", 15), goose.Up(s.pool, "migrations"))

	after, err := s.GetDocument(ctx, "mem")
	mustDo(t, err)
	if after.Content != "mc" || after.AgentID != "a1" || !after.CreatedAt.Equal(before.CreatedAt) || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("memory after migration = %+v, want %+v", after, before)
	}
	if d, err := s.GetDocument(ctx, "role"); err != nil || d.RoleID != "r1" || d.Content != "rc" {
		t.Errorf("role document after migration = %+v, %v", d, err)
	}
	if _, err := s.GetDocument(ctx, "team"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("team memory after down = %v", err)
	}
	if _, err := s.GetBasePrompt(ctx, "bp1"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("team prompt after down = %v", err)
	}
	mustDo(t, s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")))
	if _, err := s.GetDocument(ctx, "mem"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("memory of deleted agent = %v, cascade lost", err)
	}
}
