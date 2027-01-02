// SPDX-License-Identifier: Apache-2.0
package daemon_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

func TestSweeperStart_StopsOnContextCancel(t *testing.T) {
	store, _ := sqlite.Open(sqlitetest.Path(t))
	t.Cleanup(func() { store.Close() })

	sw := daemon.NewSweeperService(store)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sw.Start(ctx, 10*time.Millisecond); close(done) }()

	// Let the ticker fire at least once.
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sweeper did not stop within 1s of cancel")
	}
}

func TestSweeperReleasesOneExpiredAgent(t *testing.T) {
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	ctx := context.Background()
	store.CreateTeam(ctx, &domain.Team{ID: "t", Name: "t"})
	store.CreateAgent(ctx, &domain.Agent{ID: "a", Name: "a", TeamID: "t"})
	past := time.Now().UTC().Add(-time.Minute)
	store.UpdateAgent(ctx, &domain.Agent{
		ID: "a", Name: "a", TeamID: "t",
		AssignedRole: "r", CurrentProject: "p",
		CurrentWorkflowID: "wf", LeaseExpiresAt: past,
	})

	sw := daemon.NewSweeperService(store)
	count, err := sw.SweepOnce(ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if count != 1 {
		t.Errorf("released count = %d, want 1", count)
	}

	got, _ := store.GetAgent(ctx, "a")
	if got.CurrentWorkflowID != "" {
		t.Errorf("agent still claimed: %+v", got)
	}
}

// stoppingStore ends the sweeper's context during a query, as a shutdown does.
type stoppingStore struct {
	domain.Store
	stop      context.CancelFunc
	inSweep   int // the sweep to interrupt, from 1
	inSignIns bool
	sweeps    int
	broken    error // what the earlier sweeps return
}

func (s *stoppingStore) SweepExpiredLeases(ctx context.Context, _ time.Time) ([]*domain.Agent, error) {
	s.sweeps++
	if s.sweeps < s.inSweep {
		return nil, s.broken
	}
	if !s.inSignIns {
		s.stop()
	}
	return nil, ctx.Err()
}

func (s *stoppingStore) ListSignInDeliveryAccounts(ctx context.Context) ([]string, error) {
	if s.sweeps >= s.inSweep {
		s.stop()
	}
	return nil, ctx.Err()
}

func TestSweeperStart_ShutdownIsNoFailure(t *testing.T) {
	for name, c := range map[string]struct {
		store stoppingStore
		warns int
	}{
		"initial sweep":          {stoppingStore{inSweep: 1}, 0},
		"initial sign-in sweep":  {stoppingStore{inSweep: 1, inSignIns: true}, 0},
		"periodic sweep":         {stoppingStore{inSweep: 2}, 0},
		"periodic sign-in sweep": {stoppingStore{inSweep: 2, inSignIns: true}, 0},
		"real failures":          {stoppingStore{inSweep: 3, broken: errors.New("database is down")}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := log.Default()
			log.SetDefault(log.New(&logs))
			t.Cleanup(func() { log.SetDefault(previous) })

			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			c.store.stop = stop
			daemon.NewSweeperService(&c.store).Start(ctx, time.Millisecond)
			if n := strings.Count(logs.String(), "WARN"); n != c.warns {
				t.Errorf("%d warnings, want %d: %s", n, c.warns, logs.String())
			}
		})
	}
}
