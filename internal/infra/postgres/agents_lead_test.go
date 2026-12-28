// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func seedLeadFixture(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	for _, tm := range []*domain.Team{{ID: "t_a", Name: "alpha"}, {ID: "t_b", Name: "beta"}} {
		if err := s.CreateTeam(ctx, tm); err != nil {
			t.Fatalf("create team: %v", err)
		}
	}
	// pm (t_b) <- lead (t_a) <- dev (t_a)
	for _, a := range []*domain.Agent{
		{ID: "pm", Name: "pm", TeamID: "t_b"},
		{ID: "lead", Name: "lead", TeamID: "t_a", LeadID: "pm"},
		{ID: "dev", Name: "dev", TeamID: "t_a", LeadID: "lead"},
	} {
		if err := s.CreateAgent(ctx, a); err != nil {
			t.Fatalf("create agent %s: %v", a.ID, err)
		}
	}
}

func TestAgentLead_CreateAndGet(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	ctx := context.Background()

	pm, err := s.GetAgent(ctx, "pm")
	if err != nil || pm.LeadID != "" {
		t.Fatalf("pm = %+v, %v; want no lead", pm, err)
	}
	// Cross-team lead is allowed.
	lead, err := s.GetAgent(ctx, "lead")
	if err != nil || lead.LeadID != "pm" {
		t.Fatalf("lead = %+v, %v; want LeadID=pm", lead, err)
	}
	all, err := s.ListAgents(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range all {
		got[a.ID] = a.LeadID
	}
	if got["dev"] != "lead" || got["lead"] != "pm" || got["pm"] != "" {
		t.Errorf("ListAgents leads = %v", got)
	}
}

func TestAgentLead_CreateRejectsMissingAndSelf(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	ctx := context.Background()

	err := s.CreateAgent(ctx, &domain.Agent{ID: "x", Name: "x", TeamID: "t_a", LeadID: "ghost"})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing lead: got %v, want ErrNotFound", err)
	}
	err = s.CreateAgent(ctx, &domain.Agent{ID: "y", Name: "y", TeamID: "t_a", LeadID: "y"})
	if !errors.Is(err, domain.ErrCycleDetected) {
		t.Errorf("self lead: got %v, want ErrCycleDetected", err)
	}
	if _, err := s.GetAgent(ctx, "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("rejected agent x was persisted: %v", err)
	}
}

func TestAgentLead_UpdateRejectsCycles(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	ctx := context.Background()

	cases := []struct {
		name, id, lead string
		want           error
	}{
		{"self", "pm", "pm", domain.ErrCycleDetected},
		{"two-node", "lead", "dev", domain.ErrCycleDetected},
		{"three-node", "pm", "dev", domain.ErrCycleDetected},
		{"missing", "dev", "ghost", domain.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := s.GetAgent(ctx, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			before := a.LeadID
			a.LeadID = tc.lead
			if err := s.UpdateAgent(ctx, a); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			after, _ := s.GetAgent(ctx, tc.id)
			if after.LeadID != before {
				t.Errorf("LeadID changed to %q on rejected update", after.LeadID)
			}
		})
	}
}

func TestAgentLead_UpdateSetAndClear(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	ctx := context.Background()

	dev, _ := s.GetAgent(ctx, "dev")
	dev.LeadID = "pm" // re-parent, no cycle
	if err := s.UpdateAgent(ctx, dev); err != nil {
		t.Fatalf("reparent: %v", err)
	}
	if got, _ := s.GetAgent(ctx, "dev"); got.LeadID != "pm" {
		t.Errorf("LeadID = %q, want pm", got.LeadID)
	}
	dev.LeadID = ""
	if err := s.UpdateAgent(ctx, dev); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got, _ := s.GetAgent(ctx, "dev"); got.LeadID != "" {
		t.Errorf("LeadID = %q, want empty", got.LeadID)
	}
}

func TestAgentLead_DeleteClearsReports(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	ctx := context.Background()

	before, _ := s.GetAgent(ctx, "dev")
	time.Sleep(1100 * time.Millisecond) // keep parity with SQLite (1s updated_at resolution)
	if err := s.DeleteAgent(ctx, "lead", domain.ActorNamed("test")); err != nil {
		t.Fatalf("delete lead: %v", err)
	}
	dev, err := s.GetAgent(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if dev.LeadID != "" {
		t.Errorf("dev.LeadID = %q after lead deleted, want empty", dev.LeadID)
	}
	if !dev.UpdatedAt.After(before.UpdatedAt) {
		t.Errorf("dev.UpdatedAt not bumped: before %v after %v", before.UpdatedAt, dev.UpdatedAt)
	}
}

func TestAgentLead_ListByAssignmentFilter(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	ctx := context.Background()

	got, err := s.ListAgentsByAssignment(ctx, domain.AgentAssignmentFilter{LeadID: "pm"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "lead" {
		t.Errorf("reports of pm = %+v, want [lead]", got)
	}
	got, err = s.ListAgentsByAssignment(ctx, domain.AgentAssignmentFilter{LeadID: "lead", TeamID: "t_a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "dev" {
		t.Errorf("reports of lead in t_a = %+v, want [dev]", got)
	}
}

func TestAgentLead_ClaimReturnsLead(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateTeam(ctx, &domain.Team{ID: "t_a", Name: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAgent(ctx, &domain.Agent{ID: "a_boss", Name: "boss", TeamID: "t_a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimAgent(ctx, "r", "p", "wf_boss", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAgent(ctx, &domain.Agent{ID: "a_worker", Name: "worker", TeamID: "t_a", LeadID: "a_boss"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.ClaimAgent(ctx, "r", "p", "wf_1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "a_worker" || a.LeadID != "a_boss" {
		t.Errorf("claimed %+v, want a_worker with LeadID a_boss", a)
	}
}

func TestAgentLead_MigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	seedLeadFixture(t, s)
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 9); err != nil {
		t.Fatalf("migrate down to 9: %v", err)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(lead_id) FROM agents").Scan(&n); err == nil {
		t.Error("agents.lead_id still exists after down migration")
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	a, err := s.GetAgent(context.Background(), "dev")
	if err != nil || a.LeadID != "" {
		t.Errorf("after re-up dev = %+v, %v; want empty LeadID", a, err)
	}
}
