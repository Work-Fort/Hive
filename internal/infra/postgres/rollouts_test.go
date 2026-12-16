// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/rollouts_test.go.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func newRollout(id string) *domain.AccountRollout {
	return &domain.AccountRollout{
		ID: id, State: domain.RolloutRunning, Account: "agy", Scope: domain.RolloutScopeAgents, Actor: "kaz",
		Agents: []*domain.RolloutAgent{
			{AgentID: "a2", Position: 0, AgentName: "a2", TeamID: "tm_1", Action: domain.RolloutActionSwitch, Status: domain.RolloutAgentWaiting, FromAccount: "work", FromModel: "m1", ToModel: "g1"},
			{AgentID: "a1", Position: 1, AgentName: "a1", TeamID: "tm_1", Action: domain.RolloutActionSkip, Status: domain.RolloutAgentSkipped, Reason: "Already on agy."},
		},
	}
}

func TestAccountRolloutStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	if _, err := s.GetActiveAccountRollout(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("no active err = %v", err)
	}
	r := newRollout("ro_1")
	if err := s.CreateAccountRollout(ctx, r); err != nil {
		t.Fatal(err)
	}
	if r.Version != 1 || r.CreatedAt.IsZero() {
		t.Errorf("created = %+v", r)
	}
	// The database allows one active rollout only.
	if err := s.CreateAccountRollout(ctx, newRollout("ro_2")); !errors.Is(err, domain.ErrRolloutActive) {
		t.Errorf("second active err = %v", err)
	}
	if _, err := s.GetAccountRollout(ctx, "ro_2"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("half-created rollout: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO account_rollouts (id, state, account, scope, created_at, updated_at) VALUES ('ro_x', 'paused', 'agy', 'all', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')"); err == nil {
		t.Error("the database took a second active rollout")
	}

	got, err := s.GetActiveAccountRollout(ctx)
	if err != nil || got.ID != "ro_1" || len(got.Agents) != 2 || got.Agents[0].AgentID != "a2" || got.Agents[1].Reason != "Already on agy." {
		t.Fatalf("active = %+v, %v", got, err)
	}
	a := got.Agents[0]
	if a.PrevSaved || a.PrevProfile != nil || a.FromModel != "m1" || a.ToModel != "g1" {
		t.Errorf("agent = %+v", a)
	}
	a.PrevProfile, a.PrevSaved = &domain.ProfileSpec{Account: "work", Model: "m1", Settings: map[string]any{"temperature": 0.5}}, true
	a.Status, a.ReplacementID = domain.RolloutAgentDraining, "rp_1"
	if err := s.UpdateRolloutAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAccountRollout(ctx, "ro_1")
	if a := got.Agents[0]; !a.PrevSaved || a.PrevProfile == nil || a.PrevProfile.Account != "work" || a.PrevProfile.Settings["temperature"] != 0.5 ||
		a.Status != domain.RolloutAgentDraining || a.ReplacementID != "rp_1" {
		t.Errorf("updated agent = %+v", a)
	}
	if err := s.UpdateRolloutAgent(ctx, &domain.RolloutAgent{RolloutID: "ro_1", AgentID: "nope"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent err = %v", err)
	}

	// Versions guard the rollout.
	stale := *got
	got.State, got.Message = domain.RolloutPaused, "Paused by kaz."
	if err := s.UpdateAccountRollout(ctx, got); err != nil || got.Version != 2 {
		t.Fatalf("pause: %v, version %d", err, got.Version)
	}
	if err := s.UpdateAccountRollout(ctx, &stale); !errors.Is(err, domain.ErrRolloutConflict) {
		t.Errorf("stale update err = %v", err)
	}
	got.State, got.FinishedAt = domain.RolloutDone, time.Now()
	if err := s.UpdateAccountRollout(ctx, got); err != nil {
		t.Fatal(err)
	}

	// Once it ended, another may start.
	if err := s.CreateAccountRollout(ctx, newRollout("ro_2")); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListAccountRollouts(ctx, 10)
	if err != nil || len(list) != 2 || list[0].ID != "ro_2" || list[1].FinishedAt.IsZero() || list[1].Message != "Paused by kaz." || list[0].Agents != nil {
		t.Errorf("list = %+v, %v", list, err)
	}
	if err := s.CreateAccountRollout(ctx, &domain.AccountRollout{ID: "ro_3", State: domain.RolloutDone, Account: "agy", Scope: domain.RolloutScopeAll,
		Agents: []*domain.RolloutAgent{{AgentID: "nope", Action: domain.RolloutActionSkip, Status: domain.RolloutAgentSkipped}}}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent err = %v", err)
	}

	// Deleting an agent removes it from rollouts.
	if err := s.DeleteAgent(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetAccountRollout(ctx, "ro_1"); len(got.Agents) != 1 {
		t.Errorf("agents after delete = %d", len(got.Agents))
	}
}

func TestAccountRolloutMigrationDown(t *testing.T) {
	s := newReplacementStore(t)
	if err := s.CreateAccountRollout(context.Background(), newRollout("ro_1")); err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.db, "migrations", 21); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := goose.Up(s.db, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
}
