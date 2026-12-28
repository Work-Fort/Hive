// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestScaffoldLoadAndPresetTier(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}))
	ann := domain.ActorNamed("ann")

	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "sc", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "Steps", Content: "1. do", Load: domain.DocumentLoadScaffold}, ann))
	d, err := s.GetDocument(ctx, "sc")
	mustDo(t, err)
	if d.Load != domain.DocumentLoadScaffold {
		t.Errorf("load = %q, want scaffold", d.Load)
	}
	// Role documents are always loaded.
	if err := s.CreateDocument(ctx, &domain.Document{ID: "rd", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "R", Load: domain.DocumentLoadScaffold}, ann); err == nil {
		t.Error("a role document with load scaffold was accepted")
	}
	// The search index and its triggers still work.
	hits, err := s.SearchMemory(ctx, domain.MemorySearch{Query: "Steps", Limit: 10})
	if err != nil || len(hits) == 0 {
		t.Errorf("search = %+v, %v", hits, err)
	}

	p := &domain.ModelPreset{Name: "small", ProviderPattern: "*", ModelPattern: "*small*", Priority: 100, Tier: domain.ModelTierBasic}
	mustDo(t, s.CreateModelPreset(ctx, p))
	got, err := s.GetModelPreset(ctx, "small")
	mustDo(t, err)
	if got.Tier != domain.ModelTierBasic {
		t.Errorf("tier = %q, want basic", got.Tier)
	}
	got.Tier = domain.ModelTierFrontier
	mustDo(t, s.UpdateModelPreset(ctx, got))
	got, err = s.GetModelPreset(ctx, "small")
	mustDo(t, err)
	if got.Tier != domain.ModelTierFrontier {
		t.Errorf("updated tier = %q, want frontier", got.Tier)
	}
	mustDo(t, s.CreateModelPreset(ctx, &domain.ModelPreset{Name: "plain", ProviderPattern: "*", ModelPattern: "*", Priority: 200}))
	got, err = s.GetModelPreset(ctx, "plain")
	mustDo(t, err)
	if got.Tier != "" {
		t.Errorf("unset tier = %q, want empty", got.Tier)
	}
}

func TestTieredMemoryMigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}))
	ann := domain.ActorNamed("ann")
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "sc", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "Steps", Content: "zebra", Load: domain.DocumentLoadScaffold}, ann),
		s.CreateDocument(ctx, &domain.Document{ID: "ref", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "Ref", Content: "giraffe", Load: domain.DocumentLoadReference}, ann),
		s.CreateModelPreset(ctx, &domain.ModelPreset{Name: "p", ProviderPattern: "*", ModelPattern: "*", Priority: 1, Tier: domain.ModelTierBasic}))

	goose.SetBaseFS(embedMigrations)
	mustDo(t, goose.SetDialect(gooseDialect), goose.DownTo(s.pool, "migrations", 45))
	if _, err := s.db.Exec("SELECT tier FROM model_presets"); err == nil {
		t.Error("tier still exists after the down migration")
	}
	// Raw SQL: the store's queries need the columns of later migrations.
	var load string
	mustDo(t, s.db.QueryRow(policySQL("SELECT load_mode FROM documents WHERE id = ?"), "sc").Scan(&load))
	if load != string(domain.DocumentLoadReference) {
		t.Errorf("scaffold after down = %q, want reference", load)
	}
	if _, err := s.db.Exec(policySQL("INSERT INTO documents (id, kind, title, team_id, load_mode) VALUES (?, 'team_memory', 'X', 't1', 'scaffold')"), "x"); err == nil {
		t.Error("scaffold accepted after the down migration")
	}
	mustDo(t, goose.Up(s.pool, "migrations"))
	d, err := s.GetDocument(ctx, "ref")
	mustDo(t, err)
	if d.Load != domain.DocumentLoadReference || d.Content != "giraffe" {
		t.Errorf("document after up = %+v", d)
	}
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "y", Kind: domain.DocumentKindTeamMemory, TeamID: "t1", Title: "Y", Content: "okapi", Load: domain.DocumentLoadScaffold}, ann))
	hits, err := s.SearchMemory(ctx, domain.MemorySearch{Query: "okapi", Limit: 10})
	if err != nil || len(hits) != 1 {
		t.Errorf("search after up = %+v, %v", hits, err)
	}
	p, err := s.GetModelPreset(ctx, "p")
	mustDo(t, err)
	if p.Tier != "" {
		t.Errorf("tier after up = %q, want empty", p.Tier)
	}
}
