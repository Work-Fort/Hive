// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/agent_access_test.go.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func setAccess(t *testing.T, s *Store, agentID string, state domain.AgentAccessState) {
	t.Helper()
	if err := s.SetAgentAccess(context.Background(), agentID, domain.AgentAccess{State: state, ChangedBy: "op"}); err != nil {
		t.Fatal(err)
	}
}

func wantAccess(t *testing.T, s *Store, agentID string, want domain.AgentAccessState) *domain.Agent {
	t.Helper()
	a, err := s.GetAgent(context.Background(), agentID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Access.State != want {
		t.Errorf("access of %s = %q, want %q", agentID, a.Access.State, want)
	}
	return a
}

func TestAgentAccess_Store(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_1", Name: "tm_1"}))
	created := &domain.Agent{ID: "a1", Name: "Agent One", TeamID: "tm_1", Access: domain.AgentAccess{State: domain.AgentAccessDisabled}}
	mustDo(t, s.CreateAgent(ctx, created))
	if created.Access.State != domain.AgentAccessActive {
		t.Errorf("created access = %+v", created.Access)
	}
	wantAccess(t, s, "a1", domain.AgentAccessActive)

	at := time.Date(2026, 12, 29, 0, 10, 0, 0, time.UTC)
	set := domain.AgentAccess{State: domain.AgentAccessDisabled, Reason: "review", ChangedBy: "alice", ChangedAt: at}
	mustDo(t, s.SetAgentAccess(ctx, "a1", set))
	a := wantAccess(t, s, "a1", domain.AgentAccessDisabled)
	if a.Access.Reason != "review" || a.Access.ChangedBy != "alice" || !a.Access.ChangedAt.Equal(at) {
		t.Errorf("access = %+v, want %+v", a.Access, set)
	}
	// Another agent that is named like the ID of an active one doesn't block it.
	mustDo(t, s.CreateAgent(ctx, &domain.Agent{ID: "a3", Name: "a4", TeamID: "tm_1"}), s.CreateAgent(ctx, &domain.Agent{ID: "a4", Name: "Four", TeamID: "tm_1"}))
	mustDo(t, s.SetAgentAccess(ctx, "a3", set))
	for _, c := range []struct {
		id     string
		orName bool
		want   bool
	}{
		{"a1", false, true}, {"a1", true, true}, {"Agent One", true, true}, {"Agent One", false, false},
		{"a2", true, false}, {"", true, false}, {"a4", true, false}, {"a3", true, true},
	} {
		if got, err := s.AgentAccessDenied(ctx, c.id, c.orName); err != nil || got != c.want {
			t.Errorf("AgentAccessDenied(%q, %v) = %v, %v; want %v", c.id, c.orName, got, err, c.want)
		}
	}

	// An update of the agent doesn't end the quarantine.
	a.Model, a.Access = "m", domain.AgentAccess{State: domain.AgentAccessActive}
	mustDo(t, s.UpdateAgent(ctx, a))
	wantAccess(t, s, "a1", domain.AgentAccessDisabled)

	if err := s.SetAgentAccess(ctx, "a1", domain.AgentAccess{State: "paused"}); err == nil {
		t.Error("the database accepted an unknown state")
	}
	if err := s.SetAgentAccess(ctx, "nobody", set); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent: %v", err)
	}
	setAccess(t, s, "a1", domain.AgentAccessActive)
	if got, err := s.AgentAccessDenied(ctx, "a1", true); err != nil || got {
		t.Errorf("denied after enabling = %v, %v", got, err)
	}
}

// The switch and the access never change each other.
func TestAgentAccess_IndependentOfSwitch(t *testing.T) {
	s := handoffFixture(t)
	power := func(on bool) {
		t.Helper()
		a, err := s.GetAgent(context.Background(), "a1")
		mustDo(t, err)
		a.Switch.Enabled, a.Switch.Step = on, domain.SwitchOff
		if on {
			a.Switch.Step = domain.SwitchOn
		}
		mustDo(t, s.UpdateAgentSwitch(context.Background(), "a1", &a.Switch))
	}
	power(false)
	wantAccess(t, s, "a1", domain.AgentAccessActive)
	setAccess(t, s, "a1", domain.AgentAccessDisabled)
	power(true)
	power(false)
	power(true)
	if a := wantAccess(t, s, "a1", domain.AgentAccessDisabled); !a.Switch.Enabled {
		t.Error("the agent isn't switched on")
	}
	setAccess(t, s, "a1", domain.AgentAccessActive)
	setAccess(t, s, "a1", domain.AgentAccessDisabled)
	if a := wantAccess(t, s, "a1", domain.AgentAccessDisabled); !a.Switch.Enabled || a.Switch.Step != domain.SwitchOn {
		t.Errorf("the switch changed: %+v", a.Switch)
	}
}

// Disabling removes the note and the proofs of that agent only, once.
func TestAgentAccess_InvalidatesHandoff(t *testing.T) {
	s := handoffFixture(t)
	ref := mintHandoffRef(t, s, "a1")
	mustPutHandoff(t, s, "a1", "one", ref)
	mustPutHandoff(t, s, "a2", "two", mintHandoffRef(t, s, "a2"))
	gen := authzGeneration(t, s, "a1")

	// Setting the state that it has takes nothing away.
	setAccess(t, s, "a1", domain.AgentAccessActive)
	wantHandoff(t, s, "a1", "one")

	// A change that is rolled back doesn't either.
	boom := errors.New("boom")
	err := s.GuardedWrite(context.Background(), func(tx domain.GuardedTx) error {
		if err := tx.SetAgentAccess(context.Background(), "a1", domain.AgentAccess{State: domain.AgentAccessDisabled}); err != nil {
			return err
		}
		return boom
	})
	wantErr(t, "rolled back", err, boom)
	wantAccess(t, s, "a1", domain.AgentAccessActive)
	wantHandoff(t, s, "a1", "one")

	setAccess(t, s, "a1", domain.AgentAccessDisabled)
	wantHandoff(t, s, "a1", "")
	wantHandoff(t, s, "a2", "two")
	if _, err := putHandoff(s, "a1", "again", ref); err == nil {
		t.Error("the old proof still works")
	}
	setAccess(t, s, "a1", domain.AgentAccessDisabled)
	setAccess(t, s, "a1", domain.AgentAccessActive)
	wantHandoff(t, s, "a1", "")
	if _, err := putHandoff(s, "a1", "again", ref); err == nil {
		t.Error("enabling brought the old proof back")
	}
	if got := authzGeneration(t, s, "a1"); got != gen+1 {
		t.Errorf("generation = %d, want %d", got, gen+1)
	}
}

func TestAgentAccess_MigrationDownUp(t *testing.T) {
	s := handoffFixture(t)
	setAccess(t, s, "a1", domain.AgentAccessDisabled)
	mustDo(t, migrateDownTo(s, 66))
	if _, err := s.db.Exec("UPDATE agents SET model = 'm' WHERE id = 'a1'"); err != nil {
		t.Errorf("update after down: %v", err)
	}
	if _, err := s.db.Exec("SELECT access_state FROM agents"); err == nil {
		t.Error("the column is still there")
	}
	mustDo(t, migrateUp(s))
	wantAccess(t, s, "a1", domain.AgentAccessActive)
	mustPutHandoff(t, s, "a1", "one", mintHandoffRef(t, s, "a1"))
	setAccess(t, s, "a1", domain.AgentAccessDisabled)
	wantHandoff(t, s, "a1", "")
}
