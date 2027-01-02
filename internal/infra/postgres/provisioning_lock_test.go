// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// provisioned creates an agent that FenceAgentCleanup may remove.
func provisioned(t *testing.T, s *Store, id string) {
	t.Helper()
	_, _, err := s.ProvisionAgent(context.Background(), guardedCall(domain.OpProvisionAgent, id),
		&domain.Agent{ID: id, Name: id, TeamID: "tm-main"}, domain.ProjectPlacement{}, nil, noResponse)
	ok(t, err)
}

func fenceCleanup(ctx context.Context, w domain.GuardedWriter, id string) error {
	_, _, gone, err := w.FenceAgentCleanup(ctx, guardedCall(domain.OpCleanupAgent, "clean-"+id),
		domain.CleanupTarget{ResourceID: id, ExpectedKey: id, ExpectedRevision: 1}, time.Minute)
	if err == nil && gone {
		return errors.New("the agent is gone")
	}
	return err
}

// fences are the two ways in which the daemon fences an agent.
var fences = map[string]func(ctx context.Context, s *Store, id string) error{
	"store": func(ctx context.Context, s *Store, id string) error { return fenceCleanup(ctx, s, id) },
	"guarded write": func(ctx context.Context, s *Store, id string) error {
		return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error { return fenceCleanup(ctx, tx, id) })
	},
}

func isFenced(t *testing.T, s *Store, id string) bool {
	t.Helper()
	var fence string
	ok(t, s.pool.QueryRow("SELECT cleanup_fence FROM agents WHERE id = $1", id).Scan(&fence))
	return fence != ""
}

// A cleanup waits for a change of the agent that is being saved, and checks the
// revision and the key as they are after it.
func TestFenceAgentCleanup_ChecksUnderTheLock(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for change, query := range map[string]string{
		"revision": "UPDATE agents SET model = 'other' WHERE id = $1",
		"key":      "UPDATE provisioning_operations SET idempotency_key = idempotency_key || '-other' WHERE resource_id = $1",
	} {
		for way, fence := range fences {
			t.Run(change+" "+way, func(t *testing.T) {
				id := change + "-" + way
				provisioned(t, s, id)
				tx, err := s.pool.BeginTx(ctx, nil)
				ok(t, err)
				defer tx.Rollback() //nolint:errcheck
				ok(t, lockAgent(ctx, tx, id))
				done := make(chan error, 1)
				go func() { done <- fence(ctx, s, id) }()
				select {
				case err := <-done:
					t.Fatalf("the cleanup did not wait: %v", err)
				case <-time.After(100 * time.Millisecond):
				}
				_, err = tx.ExecContext(ctx, query, id)
				ok(t, err)
				ok(t, tx.Commit())
				if err := <-done; !errors.Is(err, domain.ErrResourceChanged) {
					t.Errorf("cleanup = %v, want %v", err, domain.ErrResourceChanged)
				}
				if isFenced(t, s, id) {
					t.Error("the changed agent is fenced")
				}
			})
		}
	}
}

// Changes of the agent wait from the checks of a cleanup until it is saved.
func TestFenceAgentCleanup_HoldsBackChanges(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for name, change := range map[string]func(id string) error{
		"update": func(id string) error {
			return s.UpdateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm-main", Model: "other"})
		},
		"access": func(id string) error {
			return s.SetAgentAccess(ctx, id, domain.AgentAccess{State: domain.AgentAccessDisabled})
		},
	} {
		t.Run(name, func(t *testing.T) {
			id := "held-" + name
			provisioned(t, s, id)
			done := make(chan error, 1)
			ok(t, s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				if err := fenceCleanup(ctx, tx, id); err != nil {
					return err
				}
				go func() { done <- change(id) }()
				select {
				case err := <-done:
					return fmt.Errorf("the change did not wait: %w", err)
				case <-time.After(100 * time.Millisecond):
					return nil
				}
			}))
			ok(t, <-done)
			if !isFenced(t, s, id) {
				t.Error("the agent is not fenced")
			}
		})
	}
}

// referrers add rows that refer to an agent and whose triggers then update it.
var referrers = map[string]func(ctx context.Context, s *Store, id string, n int) error{
	"wake spec": func(ctx context.Context, s *Store, id string, _ int) error {
		return s.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: id, NodeURL: "http://node.test"})
	},
	"profile": func(ctx context.Context, s *Store, id string, _ int) error {
		return s.PutAgentProfile(ctx, &domain.AgentProfile{AgentID: id, ProfileSpec: domain.ProfileSpec{Model: "m"}})
	},
	"applied profile": func(ctx context.Context, s *Store, id string, _ int) error {
		return s.RecordAppliedProfile(ctx, &domain.AppliedProfile{AgentID: id, Revision: 1})
	},
	"new task": func(ctx context.Context, s *Store, id string, n int) error {
		return s.CreateTask(ctx, &domain.Task{ID: fmt.Sprint(id, "-", n), TeamID: "tm-main", AgentID: id, Title: "t", Status: "pending"})
	},
	"given task": func(ctx context.Context, s *Store, id string, n int) error {
		task := &domain.Task{ID: fmt.Sprint(id, "-given-", n), TeamID: "tm-main", Title: "t", Status: "pending"}
		if err := s.CreateTask(ctx, task); err != nil {
			return err
		}
		task.AgentID = id
		return s.UpdateTask(ctx, task.ID, task)
	},
	"memory": func(ctx context.Context, s *Store, id string, n int) error {
		doc := fmt.Sprint(id, "-", n)
		return s.CreateDocument(ctx, &domain.Document{ID: doc, Kind: domain.DocumentKindMemory, Title: doc, AgentID: id}, domain.ActorNamed("test"))
	},
	"restored memory": func(ctx context.Context, s *Store, id string, n int) error {
		doc := fmt.Sprint(id, "-gone-", n)
		_, err := s.pool.ExecContext(ctx, `INSERT INTO document_revisions (document_id, number, kind, title, content, load_mode, owner_id, action, actor, created_at)
			VALUES ($1, 1, 'memory', $1, '', 'reference', $2, 'create', 'test', NOW())`, doc, id)
		if err != nil {
			return err
		}
		_, err = s.RestoreDocumentRevision(ctx, doc, 1, nil, domain.ActorNamed("test"))
		return err
	},
	"replacement": func(ctx context.Context, s *Store, id string, n int) error {
		_, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{ID: fmt.Sprint(id, "-", n), AgentID: id, NexusVMID: "vm"})
		return err
	},
}

// What adds a row that refers to an agent locks the agent first. With only the
// lock of the foreign key it would hold up a cleanup and then wait for it.
func TestReferrersLockTheAgentFirst(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for name, refer := range referrers {
		t.Run(name, func(t *testing.T) {
			provisioned(t, s, name)
			tx, err := s.pool.BeginTx(ctx, nil)
			ok(t, err)
			defer tx.Rollback() //nolint:errcheck
			// As a guarded write does (guardTables).
			_, err = tx.ExecContext(ctx, "LOCK TABLE agents IN SHARE ROW EXCLUSIVE MODE")
			ok(t, err)
			done := make(chan error, 1)
			go func() { done <- refer(ctx, s, name, 0) }()
			waitForLockWait(ctx, t, s)
			// The writer waits; it must not hold the row that a cleanup locks.
			_, err = tx.ExecContext(ctx, "SELECT 1 FROM agents WHERE id = $1 FOR UPDATE NOWAIT", name)
			if err != nil {
				t.Errorf("the writer holds the agent while it waits for the table: %v", err)
			}
			ok(t, tx.Rollback())
			ok(t, <-done)
		})
	}
}

// waitForLockWait returns when a connection to the database waits for a lock.
func waitForLockWait(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	for range 500 {
		var n int
		ok(t, s.pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&n))
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nothing waits for a lock")
}

func deadlocks(t *testing.T, s *Store) (n int64) {
	t.Helper()
	ok(t, s.pool.QueryRow("SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&n))
	return n
}

// Cleanups race changes of the same agent and writers that refer to it. Each
// either succeeds or is refused; PostgreSQL never aborts one as a deadlock.
func TestFenceAgentCleanup_NoDeadlocks(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	before := deadlocks(t, s)
	refused := func(err error) bool {
		var running *domain.OperationInProgressError
		return errors.Is(err, domain.ErrResourceChanged) || errors.Is(err, domain.ErrResourceInUse) || errors.As(err, &running)
	}
	for round := range 25 {
		for way, fence := range fences {
			id := fmt.Sprint(way, "-", round)
			provisioned(t, s, id)
			start := make(chan struct{})
			var wg sync.WaitGroup
			race := func(name string, write func() error, allowed func(error) bool) {
				wg.Go(func() {
					<-start
					if err := write(); err != nil && !allowed(err) {
						t.Errorf("%s: %s: %v", id, name, err)
					}
				})
			}
			never := func(error) bool { return false }
			race("cleanup", func() error { return fence(ctx, s, id) }, refused)
			race("update", func() error {
				return s.UpdateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: []string{"tm-main", "tm-empty"}[round%2]})
			}, never)
			race("access", func() error {
				return s.SetAgentAccess(ctx, id, domain.AgentAccess{State: domain.AgentAccessDisabled})
			}, never)
			race("guarded access", func() error {
				return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
					return tx.SetAgentAccess(ctx, id, domain.AgentAccess{State: domain.AgentAccessActive})
				})
			}, never)
			for name, refer := range referrers {
				for n := range 2 {
					race(name, func() error { return refer(ctx, s, id, n) }, func(err error) bool {
						// The triggers of migration 061 refuse use of a fenced agent.
						return strings.Contains(err.Error(), "agent is being removed")
					})
				}
			}
			close(start)
			wg.Wait()
		}
	}
	// PostgreSQL counts a deadlock when the connection next reports, within 1s.
	time.Sleep(1500 * time.Millisecond)
	if n := deadlocks(t, s) - before; n != 0 {
		t.Errorf("%d deadlocks", n)
	}
}
