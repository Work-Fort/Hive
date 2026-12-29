// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// freshAgent creates an agent that was never used, so that its first handoff
// also updates its row in agents.
func freshAgent(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := s.CreateAgent(context.Background(), &domain.Agent{ID: id, Name: id, TeamID: "tm_1"}); err != nil {
		t.Fatal(err)
	}
	var used bool
	if err := s.db.QueryRow("SELECT ever_used FROM agents WHERE id = $1", id).Scan(&used); err != nil || used {
		t.Fatalf("ever_used = %v, %v; want false", used, err)
	}
}

// A change that has locked the agent's row goes on to agent_authz. A handoff
// write that comes in between must wait without holding agent_authz.
func TestAgentHandoffLockOrder(t *testing.T) {
	s := handoffFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, c := range []struct {
		name  string
		write func(id, ref string) error
		want  error
	}{
		{"put", func(id, ref string) error { _, err := putHandoff(s, id, "x", ref); return err }, domain.ErrHandoffProofStale},
		{"put without proof", func(id, _ string) error { _, err := putHandoff(s, id, "x", ""); return err }, nil},
		{"mint", func(id, _ string) error { _, err := s.MintHandoffContextRef(ctx, id); return err }, nil},
		{"delete", func(id, _ string) error { return s.DeleteAgentHandoff(ctx, id, "") }, nil},
		{"set roles", func(id, _ string) error { return s.SetAgentRoles(ctx, id, nil) }, nil},
		{"set access", func(id, _ string) error {
			return s.SetAgentAccess(ctx, id, domain.AgentAccess{State: domain.AgentAccessDisabled})
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := "fresh " + c.name
			freshAgent(t, s, id)
			ref := mintHandoffRef(t, s, id)
			tx, err := s.pool.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback() //nolint:errcheck
			if _, err := tx.Exec("SELECT 1 FROM agents WHERE id = $1 FOR NO KEY UPDATE", id); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.write(id, ref) }()
			select {
			case err := <-done:
				t.Fatalf("the write finished (%v) while the agent was locked", err)
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := tx.Exec("UPDATE agents SET enabled = FALSE WHERE id = $1", id); err != nil {
				t.Fatalf("disable the agent: %v", err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, c.want) {
				t.Errorf("write = %v, want %v", err, c.want)
			}
		})
	}
}

// Handoff writes race the changes of the same agent. Each either succeeds or is
// refused; PostgreSQL never aborts one as a deadlock.
func TestAgentHandoffNoDeadlock(t *testing.T) {
	s := handoffFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	actor := domain.ActorNamed("test")
	put := func(id, ref string) error { _, err := putHandoff(s, id, "x", ref); return err }
	disable := func(id string) error {
		return s.UpdateAgentSwitch(ctx, id, &domain.AgentSwitch{Enabled: false, Step: domain.SwitchOff})
	}
	for _, c := range []struct {
		name   string
		used   bool
		change func(id string) error
	}{
		{"disable a fresh agent", false, disable},
		{"disable a used agent", true, disable},
		{"move", false, func(id string) error {
			return s.UpdateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_2"})
		}},
		{"delete a fresh agent", false, func(id string) error { return s.DeleteAgent(ctx, id, actor) }},
		{"delete a used agent", true, func(id string) error { return s.DeleteAgent(ctx, id, actor) }},
		{"change roles", false, func(id string) error {
			return s.SetAgentRoles(ctx, id, []domain.AgentRole{{RoleID: "rl-b"}})
		}},
		{"guarded change of roles", false, func(id string) error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				return tx.SetAgentRoles(ctx, id, []domain.AgentRole{{RoleID: "rl-b"}})
			})
		}},
		{"disable the access of a fresh agent", false, func(id string) error {
			return s.SetAgentAccess(ctx, id, domain.AgentAccess{State: domain.AgentAccessDisabled})
		}},
		{"guarded disable of the access of a used agent", true, func(id string) error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				return tx.SetAgentAccess(ctx, id, domain.AgentAccess{State: domain.AgentAccessDisabled})
			})
		}},
		{"revoke the key", false, func(id string) error { return s.RevokeAPIKey(ctx, "ak-"+id, time.Now()) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			for i := range 25 {
				id := fmt.Sprintf("%s-%d", c.name, i)
				freshAgent(t, s, id)
				if err := s.SetAgentRoles(ctx, id, []domain.AgentRole{{RoleID: "rl-a"}}); err != nil {
					t.Fatal(err)
				}
				if err := s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_2", Kind: domain.MemberKindAgent, Principal: id}); err != nil {
					t.Fatal(err)
				}
				if err := s.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-" + id, Name: id, Principal: id, KeyPrefix: "p", KeyHash: "h-" + id}); err != nil {
					t.Fatal(err)
				}
				ref := mintHandoffRef(t, s, id)
				if c.used {
					mustPutHandoff(t, s, id, "first", ref)
				}
				start := make(chan struct{})
				var wg sync.WaitGroup
				for range 3 {
					wg.Go(func() {
						<-start
						if err := put(id, ref); err != nil && !errors.Is(err, domain.ErrHandoffProofStale) && !errors.Is(err, domain.ErrNotFound) {
							t.Errorf("put: %v", err)
						}
					})
				}
				wg.Go(func() {
					<-start
					if err := c.change(id); err != nil {
						t.Errorf("change: %v", err)
					}
				})
				close(start)
				wg.Wait()
				wantHandoff(t, s, id, "")
			}
		})
	}
}

// Ending expired leases revokes several agents, as do changes for all agents.
// They lock them in the same order.
func TestSweepExpiredLeasesLockOrder(t *testing.T) {
	s := handoffFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ids := []string{"z", "m", "b"} // the update would find them in this order
	for _, id := range ids {
		freshAgent(t, s, id)
	}
	for range 25 {
		for _, id := range ids {
			if _, err := s.db.Exec("UPDATE agents SET assigned_role = 'a', current_project = 'p1', current_workflow_id = 'w', lease_expires_at = NOW() - INTERVAL '1 hour' WHERE id = $1", id); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			if got, err := s.SweepExpiredLeases(ctx, time.Now()); err != nil || len(got) != len(ids) {
				t.Errorf("sweep = %d agents, %v; want %d", len(got), err, len(ids))
			}
		})
		wg.Go(func() {
			if _, err := s.db.Exec("UPDATE documents SET content = content || 'x' WHERE id = 'doc-org'"); err != nil {
				t.Errorf("change organization memory: %v", err)
			}
		})
		wg.Wait()
	}
}
