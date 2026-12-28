// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/replacements_test.go.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func newReplacementStore(t *testing.T) *Store {
	t.Helper()
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm_1", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2"} {
		if err := s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_1", NexusVMID: "vm-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestAgentNexusVMID(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	a, err := s.GetAgent(ctx, "a1")
	if err != nil || a.NexusVMID != "vm-a1" {
		t.Fatalf("agent = %+v, %v", a, err)
	}
	a.NexusVMID = "vm-a2"
	if err := s.UpdateAgent(ctx, a); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("shared VM err = %v", err)
	}
	for _, id := range []string{"a1", "a2"} { // several agents may have none
		if err := s.UpdateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_1"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentReplacementStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	create := func(id, agent string) *domain.AgentReplacement {
		t.Helper()
		r, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{
			ID: id, AgentID: agent, NexusVMID: "vm-" + agent, TargetRevision: 3, Actor: "kim", Source: domain.ReplacementSourceManual,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if _, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{ID: "x", AgentID: "missing"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing agent err = %v", err)
	}
	r1 := create("r1", "a1")
	if r1.State != domain.ReplacementPending || r1.Actor != "kim" || r1.TargetRevision != 3 || r1.CreatedAt.IsZero() || !r1.DrainedAt.IsZero() {
		t.Fatalf("created = %+v", r1)
	}
	if again := create("r1b", "a1"); again.ID != "r1" {
		t.Fatalf("second request = %s, want the pending r1", again.ID)
	}
	r2 := create("r2", "a2")

	stale := *r1
	secret := "s3cret"
	r1.State, r1.PrevEnv = domain.ReplacementUpdating, map[string]*string{"KEY": &secret, "NEW": nil}
	r1.DrainedAt = time.Now()
	if err := s.UpdateAgentReplacement(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentReplacement(ctx, &stale); !errors.Is(err, domain.ErrReplacementConflict) {
		t.Fatalf("stale update err = %v", err)
	}
	// Only one replacement may be in progress, across all agents.
	r2.State = domain.ReplacementDraining
	if err := s.UpdateAgentReplacement(ctx, r2); !errors.Is(err, domain.ErrReplacementConflict) {
		t.Fatalf("second active err = %v", err)
	}
	if next := create("r3", "a1"); next.ID != "r3" {
		t.Fatalf("request during an active replacement = %s", next.ID)
	}
	if n, err := s.CountOpenReplacements(ctx); err != nil || n != 3 {
		t.Errorf("CountOpenReplacements = %d, %v", n, err)
	}
	open, err := s.ListOpenReplacements(ctx)
	if err != nil || len(open) != 3 || open[0].ID != "r1" {
		t.Fatalf("open = %v, %v", open, err)
	}
	got := open[0]
	if v, ok := got.PrevEnv["NEW"]; len(got.PrevEnv) != 2 || *got.PrevEnv["KEY"] != secret || !ok || v != nil || got.DrainedAt.IsZero() {
		t.Fatalf("active = %+v", got)
	}
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); !errors.Is(err, domain.ErrHasDependencies) {
		t.Fatalf("delete during replacement err = %v", err)
	}

	// A terminal state wipes the previous environment even if it is passed.
	r1.State = domain.ReplacementFailed
	if err := s.UpdateAgentReplacement(ctx, r1); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM agent_replacements WHERE prev_env IS NOT NULL").Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows with prev_env = %d, %v", left, err)
	}
	if err := s.UpdateAgentReplacement(ctx, r2); err != nil {
		t.Fatalf("next active: %v", err)
	}
	list, err := s.ListAgentReplacements(ctx, "a1", 1)
	if err != nil || len(list) != 1 || list[0].ID != "r3" {
		t.Fatalf("list = %v, %v", list, err)
	}
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); err != nil {
		t.Fatalf("delete with only a pending replacement: %v", err)
	}
}

func TestReplacementLockStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	if _, err := s.AcquireReplacementLock(ctx, "missing", "h", "", time.Minute); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing agent err = %v", err)
	}
	if _, err := s.GetReplacementLock(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("absent err = %v", err)
	}
	first, err := s.AcquireReplacementLock(ctx, "a1", "one", "rollout", time.Minute)
	if err != nil || first.Holder != "one" || time.Until(first.ExpiresAt) > time.Minute {
		t.Fatalf("acquire = %+v, %v", first, err)
	}
	renewed, err := s.AcquireReplacementLock(ctx, "a1", "one", "rollout", time.Hour)
	if err != nil || !renewed.ExpiresAt.After(first.ExpiresAt) || !renewed.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("renew = %+v, %v", renewed, err)
	}
	cur, err := s.AcquireReplacementLock(ctx, "a1", "two", "", time.Minute)
	if !errors.Is(err, domain.ErrReplacementLocked) || cur == nil || cur.Holder != "one" || !cur.ExpiresAt.Equal(renewed.ExpiresAt) {
		t.Fatalf("contended = %+v, %v", cur, err)
	}
	if _, err := s.AcquireReplacementLock(ctx, "a2", "two", "", time.Minute); err != nil {
		t.Fatalf("other agent: %v", err)
	}
	if err := s.ReleaseReplacementLock(ctx, "a1", "two", false); !errors.Is(err, domain.ErrReplacementLocked) {
		t.Fatalf("foreign release err = %v", err)
	}
	if err := s.ReleaseReplacementLock(ctx, "a1", "two", true); err != nil {
		t.Fatalf("force release: %v", err)
	}
	if err := s.ReleaseReplacementLock(ctx, "a1", "one", false); err != nil {
		t.Fatalf("release without a lock: %v", err)
	}
	// An expired lock does not block anyone.
	if _, err := s.AcquireReplacementLock(ctx, "a1", "one", "", -time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetReplacementLock(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expired lock err = %v", err)
	}
	if l, err := s.AcquireReplacementLock(ctx, "a1", "two", "", time.Minute); err != nil || l.Holder != "two" {
		t.Fatalf("take over = %+v, %v", l, err)
	}
}

func TestReplacementMigrationDown(t *testing.T) {
	s := newReplacementStore(t)
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 16); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	if a, err := s.GetAgent(context.Background(), "a1"); err != nil || a.NexusVMID != "" {
		t.Fatalf("agent = %+v, %v", a, err)
	}
}

func TestReplacementPrevProfileStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	prev := &domain.ProfileSpec{Account: "openai", Model: "m1", Settings: map[string]any{"temperature": 0.5}}
	r, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: "rp_1", AgentID: "a1", NexusVMID: "vm-a1", Actor: "kim", Source: domain.ReplacementSourceProfile,
		PrevProfile: prev, PrevProfileSaved: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r.PrevProfileSaved || r.PrevProfile == nil || r.PrevProfile.Account != "openai" || r.PrevProfile.Model != "m1" ||
		r.PrevProfile.Settings["temperature"] != 0.5 {
		t.Fatalf("created = %+v saved=%t", r.PrevProfile, r.PrevProfileSaved)
	}
	// A newer profile change reuses the pending replacement, which keeps the
	// profile the agent runs.
	again, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: "rp_2", AgentID: "a1", NexusVMID: "vm-a1", Actor: "kim", Source: domain.ReplacementSourceProfile,
		PrevProfile: &domain.ProfileSpec{Account: "agy-gemini"}, PrevProfileSaved: true,
	})
	if err != nil || again.ID != "rp_1" || again.PrevProfile == nil || again.PrevProfile.Account != "openai" {
		t.Fatalf("reused = %+v, %v", again, err)
	}
	// It survives updates and the end of the replacement.
	r = again
	r.State = domain.ReplacementRollingBack
	if err := s.UpdateAgentReplacement(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.State = domain.ReplacementFailed
	if err := s.UpdateAgentReplacement(ctx, r); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListAgentReplacements(ctx, "a1", 1)
	if err != nil || len(list) != 1 || !list[0].PrevProfileSaved || list[0].PrevProfile.Account != "openai" {
		t.Fatalf("after update = %+v, %v", list, err)
	}

	// No own profile before: saved, but nil. A pending replacement without a
	// recorded profile takes the one of a profile change that reuses it.
	if _, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: "rp_3", AgentID: "a2", NexusVMID: "vm-a2", Actor: "kim", Source: domain.ReplacementSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: "rp_4", AgentID: "a2", NexusVMID: "vm-a2", Actor: "kim", Source: domain.ReplacementSourceProfile, PrevProfileSaved: true,
	})
	if err != nil || got.ID != "rp_3" || !got.PrevProfileSaved || got.PrevProfile != nil {
		t.Fatalf("reused without profile = %+v, %v", got, err)
	}
	got, err = s.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: "rp_5", AgentID: "a2", NexusVMID: "vm-a2", Actor: "kim", Source: domain.ReplacementSourceProfile,
		PrevProfile: &domain.ProfileSpec{Account: "later"}, PrevProfileSaved: true,
	})
	if err != nil || got.ID != "rp_3" || got.PrevProfile != nil {
		t.Fatalf("recorded nil profile was replaced: %+v, %v", got.PrevProfile, err)
	}
}
