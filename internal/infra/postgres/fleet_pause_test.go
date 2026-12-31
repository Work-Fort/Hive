// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/fleet_pause_test.go.

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func changePause(t *testing.T, s *Store, c domain.FleetPauseChange) *domain.FleetPause {
	t.Helper()
	p, err := s.ChangeFleetPause(context.Background(), c)
	ok(t, err)
	return p
}

func agentPause(t *testing.T, s *Store, id string) domain.AgentPause {
	t.Helper()
	p, err := s.GetAgentPause(context.Background(), id)
	ok(t, err)
	return p
}

func TestFleetPause_Scopes(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	if p, err := s.GetFleetPause(ctx); err != nil || p.Revision != 0 || p.Fort.Paused || len(p.Scopes) != 0 {
		t.Fatalf("new store = %+v, %v", p, err)
	}
	if _, err := s.GetAgentPause(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent = %v", err)
	}

	// A graceful pause raises the revision only; escalating it is a stop.
	p := changePause(t, s, domain.FleetPauseChange{TeamIDs: []string{"tm_1"}, Mode: domain.PauseAfterTurn, Reason: "r1", Actor: "kim"})
	if len(p.Scopes) != 1 || p.Revision != 1 || p.Scopes[0].LastStopRevision != 0 || p.Scopes[0].PausedAt.IsZero() || p.Scopes[0].UpdatedBy != "kim" {
		t.Fatalf("after turn = %+v", p)
	}
	since := p.Scopes[0].PausedAt
	p = changePause(t, s, domain.FleetPauseChange{TeamIDs: []string{"tm_1"}, Mode: domain.PauseImmediate, Reason: "r2", Actor: "lee"})
	if got := p.Scopes[0]; got.Mode != domain.PauseImmediate || got.LastStopRevision != 2 || got.Revision != 2 || !got.PausedAt.Equal(since) || got.Reason != "r2" {
		t.Fatalf("escalated = %+v", got)
	}
	changePause(t, s, domain.FleetPauseChange{AgentIDs: []string{"a1"}, Mode: domain.PauseAfterTurn})
	if a := agentPause(t, s, "a1"); !a.Paused || a.Mode != domain.PauseImmediate || a.Revision != 3 || a.LastStopRevision != 2 || a.Reason != "r2" {
		t.Errorf("a1 = %+v", a)
	}

	// The stop outlives the resume, and a graceful pause doesn't hide it.
	changePause(t, s, domain.FleetPauseChange{Resume: true, TeamIDs: []string{"tm_1"}})
	if a := agentPause(t, s, "a1"); !a.Paused || a.Mode != domain.PauseAfterTurn || a.LastStopRevision != 2 {
		t.Errorf("a1 after the team's resume = %+v", a)
	}
	if a := agentPause(t, s, "a2"); a.Paused || a.Mode != "" || a.Revision != 4 || a.LastStopRevision != 2 || !a.PausedAt.IsZero() {
		t.Errorf("a2 after the team's resume = %+v", a)
	}
	changePause(t, s, domain.FleetPauseChange{TeamIDs: []string{"tm_1"}, Mode: domain.PauseAfterTurn})
	if a := agentPause(t, s, "a2"); a.LastStopRevision != 2 {
		t.Errorf("a2 paused again = %+v", a)
	}

	// The Fort works the same, apart from the others.
	p = changePause(t, s, domain.FleetPauseChange{All: true, Mode: domain.PauseImmediate, Actor: "kim"})
	if !p.Fort.Paused || p.Fort.Revision != 6 || p.Fort.LastStopRevision != 6 || len(p.Scopes) != 2 {
		t.Errorf("fort = %+v", p)
	}
	p = changePause(t, s, domain.FleetPauseChange{Resume: true, All: true})
	if p.Fort.Paused || p.Revision != 7 || p.Fort.LastStopRevision != 6 || len(p.Scopes) != 2 {
		t.Errorf("fort resumed = %+v", p)
	}
	// Nothing to resume: nothing changes.
	if p = changePause(t, s, domain.FleetPauseChange{Resume: true, All: true}); p.Revision != 7 {
		t.Errorf("resumed twice = %+v", p)
	}

	// A deleted agent takes its pause along.
	ok(t, s.DeleteAgent(ctx, "a1", domain.Actor{}))
	ok(t, s.CreateAgent(ctx, &domain.Agent{ID: "a3", Name: "a3", TeamID: "tm_1"}))
	if p, err := s.GetFleetPause(ctx); err != nil || len(p.Scopes) != 1 || p.Scopes[0].Kind != domain.PauseScopeTeam {
		t.Errorf("after the delete = %+v, %v", p, err)
	}
}

// A guarded write announces the change when it is committed, and not at all
// when it is given up.
func TestFleetPause_GuardedAndWatched(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	wake, cancel := s.paused.Watch(0)
	defer cancel()
	woken := func() bool {
		select {
		case <-wake:
			return true
		default:
			return false
		}
	}
	pause := domain.FleetPauseChange{All: true, Mode: domain.PauseImmediate}
	gaveUp := errors.New("gave up")
	if err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		if _, err := tx.ChangeFleetPause(ctx, pause); err != nil {
			return err
		}
		return gaveUp
	}); !errors.Is(err, gaveUp) || woken() {
		t.Fatalf("given up = %v", err)
	}
	if a := agentPause(t, s, "a1"); a.Paused || a.Revision != 0 {
		t.Errorf("after giving up = %+v", a)
	}
	ok(t, s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		_, err := tx.ChangeFleetPause(ctx, pause)
		if woken() {
			t.Error("announced before the commit")
		}
		return err
	}))
	if !woken() {
		t.Error("not announced")
	}
	stale := uint64(0)
	pause.ExpectedRevision = &stale
	if _, err := s.ChangeFleetPause(ctx, pause); !errors.Is(err, domain.ErrRevisionConflict) || woken() {
		t.Errorf("stale = %v", err)
	}
}
