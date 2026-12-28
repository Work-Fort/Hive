// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/profiles_test.go.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestProfileStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	team := &domain.Team{ID: "tm-prof", Name: "prof-team"}
	if err := s.CreateTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	agent := &domain.Agent{ID: "hive-dev-prof", Name: "hive-dev-prof", TeamID: team.ID}
	if err := s.CreateAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}

	acct := &domain.ProviderAccount{Name: "claude-work", Kind: domain.AccountKindClaudeACP, CredentialRef: "claude-work"}
	if err := s.CreateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProviderAccount(ctx, acct); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate account err = %v", err)
	}
	acct.BaseURL = "https://example.test/v1"
	if err := s.UpdateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProviderAccount(ctx, "claude-work")
	if err != nil || got.BaseURL != acct.BaseURL || got.CredentialRef != "claude-work" {
		t.Fatalf("get account = %+v, %v", got, err)
	}

	preset := &domain.ModelPreset{Name: "kimi", ModelPattern: "*kimi*", Priority: 5,
		Settings: map[string]any{"echo_reasoning_content": true, "context_window": 131072}}
	if err := s.CreateModelPreset(ctx, preset); err != nil {
		t.Fatal(err)
	}
	presets, err := s.ListModelPresets(ctx)
	if err != nil || len(presets) != 1 || presets[0].Settings["context_window"] != int64(131072) {
		t.Fatalf("list presets = %+v, %v", presets, err)
	}

	// Discovered models: additive, capped, never deleting.
	n, err := s.AddDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{
		{ModelID: "claude-opus-5-5", ContextWindow: 200000}, {ModelID: "claude-sonnet-5-5"}, {ModelID: "claude-opus-5-5"},
	}, 3)
	if err != nil || n != 2 {
		t.Fatalf("add models = %d, %v", n, err)
	}
	n, err = s.AddDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{{ModelID: "claude-opus-5-5", DisplayName: "Opus"}}, 3)
	if err != nil || n != 0 {
		t.Fatalf("refresh = %d, %v", n, err)
	}
	if _, err := s.AddDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{{ModelID: "a"}, {ModelID: "b"}}, 3); !errors.Is(err, domain.ErrInvalidProfile) {
		t.Fatalf("over cap err = %v", err)
	}
	if _, err := s.AddDiscoveredModels(ctx, "nope", []domain.DiscoveredModel{{ModelID: "a"}}, 3); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown account err = %v", err)
	}
	models, err := s.ListDiscoveredModels(ctx, "claude-work")
	if err != nil || len(models) != 2 || models[0].ModelID != "claude-opus-5-5" || models[0].DisplayName != "Opus" || models[0].ContextWindow != 0 {
		t.Fatalf("list models = %+v, %v", models, err)
	}

	// Each refresh replaces the reported metadata; omitted values reset.
	refresh := func(m domain.DiscoveredModel) *domain.DiscoveredModel {
		t.Helper()
		m.ModelID = "claude-opus-5-5"
		if _, err := s.AddDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{m}, 3); err != nil {
			t.Fatal(err)
		}
		all, err := s.ListDiscoveredModels(ctx, "claude-work")
		if err != nil || len(all) != 2 {
			t.Fatalf("list models = %+v, %v", all, err)
		}
		return all[0]
	}
	m := refresh(domain.DiscoveredModel{DisplayName: "Opus", ContextWindow: 200000, Features: []string{"vision", "tools"},
		DefaultSettings: map[string]any{"max_output_tokens": 64000, "top_p": 0.9, "extra_body": map[string]any{"top_k": 40}}})
	if extra, _ := m.DefaultSettings["extra_body"].(map[string]any); m.DefaultSettings["max_output_tokens"] != int64(64000) ||
		m.DefaultSettings["top_p"] != 0.9 || extra["top_k"] != int64(40) || !slices.Equal(m.Features, []string{"vision", "tools"}) {
		t.Fatalf("stored defaults = %+v", m)
	}
	if m = refresh(domain.DiscoveredModel{DefaultSettings: map[string]any{"temperature": 0.5}, Features: []string{"tools"}}); len(m.DefaultSettings) != 1 ||
		m.DefaultSettings["temperature"] != 0.5 || !slices.Equal(m.Features, []string{"tools"}) {
		t.Fatalf("replaced defaults = %+v", m)
	}
	if m = refresh(domain.DiscoveredModel{}); m.DefaultSettings == nil || len(m.DefaultSettings) != 0 || m.Features == nil || len(m.Features) != 0 ||
		m.DisplayName != "" || m.ContextWindow != 0 {
		t.Fatalf("reset defaults = %+v", m)
	}

	// Profiles.
	if _, err := s.GetAgentProfile(ctx, agent.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing profile err = %v", err)
	}
	ap := &domain.AgentProfile{AgentID: agent.ID, ProfileSpec: domain.ProfileSpec{
		Account: "claude-work", Preset: "kimi", Model: "claude-opus-5-5", Settings: map[string]any{"temperature": 0.5}, UpdatedBy: "hive-lead",
	}}
	if err := s.PutAgentProfile(ctx, ap); err != nil {
		t.Fatal(err)
	}
	ap.Model = "claude-sonnet-5-5"
	ap.Preset = ""
	if err := s.PutAgentProfile(ctx, ap); err != nil {
		t.Fatal(err)
	}
	gotP, err := s.GetAgentProfile(ctx, agent.ID)
	if err != nil || gotP.Model != "claude-sonnet-5-5" || gotP.Preset != "" || gotP.Account != "claude-work" || gotP.Settings["temperature"] != 0.5 {
		t.Fatalf("get profile = %+v, %v", gotP, err)
	}
	bad := &domain.AgentProfile{AgentID: agent.ID, ProfileSpec: domain.ProfileSpec{Account: "missing"}}
	if err := s.PutAgentProfile(ctx, bad); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("dangling account err = %v", err)
	}
	tp := &domain.TeamProfile{TeamID: team.ID, ProfileSpec: domain.ProfileSpec{Account: "claude-work", Model: "claude-opus-5-5", Preset: "kimi"}}
	if err := s.PutTeamProfile(ctx, tp); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProviderAccount(ctx, "claude-work"); !errors.Is(err, domain.ErrHasDependencies) {
		t.Fatalf("delete referenced account err = %v", err)
	}
	if err := s.DeleteModelPreset(ctx, "kimi"); !errors.Is(err, domain.ErrHasDependencies) {
		t.Fatalf("delete referenced preset err = %v", err)
	}

	// Revisions.
	r, err := s.GetProfileRevision(ctx, agent.ID)
	if err != nil || r.ProfileRevision != 0 {
		t.Fatalf("initial revision = %+v, %v", r, err)
	}
	r, _ = s.AdvanceProfileRevision(ctx, agent.ID, "h1", false, false)
	if r.ProfileRevision != 1 || r.RestartRequestedRevision != 0 {
		t.Fatalf("advance 1 = %+v", r)
	}
	r, _ = s.AdvanceProfileRevision(ctx, agent.ID, "h1", false, true)
	if r.ProfileRevision != 1 {
		t.Fatalf("unchanged hash must not bump: %+v", r)
	}
	r, _ = s.AdvanceProfileRevision(ctx, agent.ID, "h1", true, true)
	if r.ProfileRevision != 2 || r.RestartRequestedRevision != 2 {
		t.Fatalf("forced restart = %+v", r)
	}
	r, _ = s.AdvanceProfileRevision(ctx, agent.ID, "h2", false, false)
	if r.ProfileRevision != 3 || r.RestartRequestedRevision != 2 || r.ResolvedHash != "h2" {
		t.Fatalf("hash change = %+v", r)
	}

	// Cascades.
	if err := s.DeleteTeamProfile(ctx, team.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(ctx, agent.ID, domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentProfile(ctx, agent.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("profile should cascade: %v", err)
	}
	if err := s.DeleteModelPreset(ctx, "kimi"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProviderAccount(ctx, "claude-work"); err != nil {
		t.Fatal(err)
	}
	if models, _ := s.ListDiscoveredModels(ctx, "claude-work"); len(models) != 0 {
		t.Fatalf("discovered models should cascade: %v", models)
	}
}

func TestDiscoveredModelDefaults_MigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	acct := &domain.ProviderAccount{Name: "agy", Kind: domain.AccountKindAgyACP}
	if err := s.CreateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDiscoveredModels(ctx, "agy", []domain.DiscoveredModel{
		{ModelID: "m", ContextWindow: 1000, DefaultSettings: map[string]any{"top_p": 1}, Features: []string{"tools"}},
	}, 0); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 12); err != nil {
		t.Fatalf("migrate down to 12: %v", err)
	}
	if _, err := s.db.Exec("SELECT default_settings FROM discovered_models"); err == nil {
		t.Error("default_settings still exists after down migration")
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	// Rows from before the migration read back with empty defaults.
	models, err := s.ListDiscoveredModels(ctx, "agy")
	if err != nil || len(models) != 1 || models[0].ContextWindow != 1000 || len(models[0].DefaultSettings) != 0 || len(models[0].Features) != 0 {
		t.Fatalf("models after re-up = %+v, %v", models, err)
	}
}
