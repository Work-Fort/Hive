// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/switches_test.go.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestAgentSwitchStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	get := func(id string) *domain.Agent {
		t.Helper()
		a, err := s.GetAgent(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	list := func(want ...string) {
		t.Helper()
		if ids, err := s.ListSwitchingAgents(ctx); err != nil || !slices.Equal(ids, want) {
			t.Fatalf("switching = %v, %v, want %v", ids, err, want)
		}
	}
	a := get("a1")
	if a.Switch != (domain.AgentSwitch{Enabled: true, Step: domain.SwitchOn}) {
		t.Fatalf("new agent = %+v", a.Switch)
	}
	list()

	stale, sw := a.Switch, a.Switch
	at := time.Now().UTC().Truncate(time.Millisecond)
	sw.Enabled, sw.Step, sw.Now, sw.TargetRevision = false, domain.SwitchDraining, true, 7
	sw.Error, sw.ChangedBy, sw.ChangedAt = "slow", "kim", at
	if err := s.UpdateAgentSwitch(ctx, "a1", &sw); err != nil {
		t.Fatal(err)
	}
	got := get("a1").Switch
	if !got.ChangedAt.Equal(at) {
		t.Errorf("changed at %s, want %s", got.ChangedAt, at)
	}
	got.ChangedAt = sw.ChangedAt
	if got != sw || sw.Version != 1 {
		t.Errorf("switch = %+v, want %+v", got, sw)
	}
	if err := s.UpdateAgentSwitch(ctx, "a1", &stale); !errors.Is(err, domain.ErrSwitchConflict) {
		t.Errorf("stale update err = %v", err)
	}
	list("a1")

	// An agent update does not touch the switch, whatever it was read with.
	a.Model = "m"
	if err := s.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := get("a1"); got.Switch.Enabled || got.Model != "m" {
		t.Errorf("after an update = %+v", got)
	}
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("delete while switching err = %v", err)
	}

	// The pool only hands out agents that are on.
	for _, step := range []domain.SwitchStep{domain.SwitchDraining, domain.SwitchOff, domain.SwitchStarting, domain.SwitchFailed} {
		sw.Step = step
		if err := s.UpdateAgentSwitch(ctx, "a1", &sw); err != nil {
			t.Fatal(err)
		}
		if got, err := s.ClaimAgent(ctx, "r", "p", "wf", time.Now().Add(time.Hour)); err != nil || got.ID != "a2" || !got.Switch.Enabled {
			t.Fatalf("%s: claimed %+v, %v", step, got, err)
		}
		if _, err := s.ClaimAgent(ctx, "r", "p", "wf2", time.Now().Add(time.Hour)); !errors.Is(err, domain.ErrPoolExhausted) {
			t.Fatalf("%s: second claim err = %v", step, err)
		}
		if err := s.ReleaseAgent(ctx, "a2", "wf"); err != nil {
			t.Fatal(err)
		}
	}
	list()
	// A retired duplicate can be deleted while it is off.
	sw.Step = domain.SwitchOff
	if err := s.UpdateAgentSwitch(ctx, "a1", &sw); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); err != nil {
		t.Errorf("delete while off: %v", err)
	}
	if err := s.UpdateAgentSwitch(ctx, "a1", &sw); !errors.Is(err, domain.ErrSwitchConflict) {
		t.Errorf("update of a deleted agent err = %v", err)
	}
}

// Agents from before the migration are on.
func TestAgentSwitchMigration(t *testing.T) {
	s := newReplacementStore(t)
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 18); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	a, err := s.GetAgent(context.Background(), "a1")
	if err != nil || a.NexusVMID != "vm-a1" || a.Switch != (domain.AgentSwitch{Enabled: true, Step: domain.SwitchOn}) {
		t.Fatalf("agent = %+v, %v", a, err)
	}
}
