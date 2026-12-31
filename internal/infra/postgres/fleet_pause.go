// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/fleet_pause.go.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// GetFleetPause: see domain.FleetPauseStore.
func (s *Store) GetFleetPause(ctx context.Context) (*domain.FleetPause, error) {
	tx, end, err := s.begin(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, fmt.Errorf("begin fleet pause: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	p, err := readFleetPause(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("end fleet pause: %w", err)
	}
	return p, nil
}

func readFleetPause(ctx context.Context, tx *sql.Tx) (*domain.FleetPause, error) {
	fort, err := readFortPause(ctx, tx)
	if err != nil {
		return nil, err
	}
	scopes, err := listPauseScopes(ctx, tx, "paused")
	if err != nil {
		return nil, err
	}
	return &domain.FleetPause{Revision: fort.Revision, Fort: fort, Scopes: scopes}, nil
}

func readFortPause(ctx context.Context, tx *sql.Tx) (domain.AgentPause, error) {
	var p domain.AgentPause
	if err := tx.QueryRowContext(ctx,
		"SELECT paused, mode, revision, last_stop_revision, reason, paused_at, updated_by FROM fleet_pause WHERE id = 1").
		Scan(&p.Paused, &p.Mode, &p.Revision, &p.LastStopRevision, &p.Reason, tsScan{&p.PausedAt}, &p.UpdatedBy); err != nil {
		return p, fmt.Errorf("read fort pause: %w", err)
	}
	return p, nil
}

// listPauseScopes returns the scopes that match where, teams before agents.
func listPauseScopes(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]domain.PauseScope, error) {
	rows, err := tx.QueryContext(ctx, policySQL(
		`SELECT scope_kind, scope_id, paused, mode, revision, last_stop_revision, reason, paused_at, updated_by
		 FROM fleet_pause_scopes WHERE `+where+` ORDER BY scope_kind DESC, scope_id`), args...)
	if err != nil {
		return nil, fmt.Errorf("list pauses: %w", err)
	}
	defer rows.Close()
	var out []domain.PauseScope
	for rows.Next() {
		var p domain.PauseScope
		if err := rows.Scan(&p.Kind, &p.ID, &p.Paused, &p.Mode, &p.Revision, &p.LastStopRevision, &p.Reason, tsScan{&p.PausedAt}, &p.UpdatedBy); err != nil {
			return nil, fmt.Errorf("scan pause: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pauses: %w", err)
	}
	return out, nil
}

// GetAgentPause: see domain.FleetPauseStore.
func (s *Store) GetAgentPause(ctx context.Context, agentID string) (domain.AgentPause, error) {
	var none domain.AgentPause
	tx, end, err := s.begin(ctx, policySnapshotTxOptions())
	if err != nil {
		return none, fmt.Errorf("begin agent pause: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	var teamID string
	err = tx.QueryRowContext(ctx, policySQL("SELECT COALESCE(team_id, '') FROM agents WHERE id = ?"), agentID).Scan(&teamID)
	if errors.Is(err, sql.ErrNoRows) {
		return none, fmt.Errorf("%w: agent %s", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return none, fmt.Errorf("read the agent's team: %w", err)
	}
	fort, err := readFortPause(ctx, tx)
	if err != nil {
		return none, err
	}
	scopes, err := listPauseScopes(ctx, tx, "(scope_kind = 'team' AND scope_id = ?) OR (scope_kind = 'agent' AND scope_id = ?)", teamID, agentID)
	if err != nil {
		return none, err
	}
	if err := end.Commit(); err != nil {
		return none, fmt.Errorf("end agent pause: %w", err)
	}
	all := []domain.AgentPause{fort}
	for _, sc := range scopes {
		all = append(all, sc.AgentPause)
	}
	return domain.ResolveAgentPause(fort.Revision, all...), nil
}

// ChangeFleetPause: see domain.GuardedWriter.
func (s *Store) ChangeFleetPause(ctx context.Context, c domain.FleetPauseChange) (*domain.FleetPause, error) {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	var revision uint64
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM fleet_pause WHERE id = 1"+policyForUpdate).Scan(&revision); err != nil {
		return nil, fmt.Errorf("read pause revision: %w", err)
	}
	if c.ExpectedRevision != nil && *c.ExpectedRevision != revision {
		return nil, fmt.Errorf("%w: the pause revision is %d, not %d", domain.ErrRevisionConflict, revision, *c.ExpectedRevision)
	}
	change := pauseScopes
	if c.Resume {
		change = resumeScopes
	}
	changed, err := change(ctx, tx, c, int64(revision)+1) //nolint:gosec // it comes from a BIGINT
	if err != nil {
		return nil, err
	}
	if changed {
		if _, err := tx.ExecContext(ctx, "UPDATE fleet_pause SET revision = revision + 1 WHERE id = 1"); err != nil {
			return nil, fmt.Errorf("raise pause revision: %w", err)
		}
	}
	p, err := readFleetPause(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("commit pause: %w", err)
	}
	if s.guarded != nil {
		s.guarded.pauseChanged = true // announced once it is committed
	} else {
		s.paused.Notify()
	}
	return p, nil
}

// pauseScopes pauses what c names. A scope that is paused already keeps its
// paused_at. Only an emergency stop raises last_stop_revision.
func pauseScopes(ctx context.Context, tx *sql.Tx, c domain.FleetPauseChange, revision int64) (bool, error) {
	now := policyTS(time.Now())
	var stop int64
	if c.Mode == domain.PauseImmediate {
		stop = revision
	}
	if c.All {
		if _, err := tx.ExecContext(ctx, policySQL(
			`UPDATE fleet_pause SET paused_at = CASE WHEN paused THEN paused_at ELSE ? END, paused = TRUE, mode = ?,
			 last_stop_revision = CASE WHEN ? THEN revision + 1 ELSE last_stop_revision END, reason = ?, updated_by = ? WHERE id = 1`),
			now, string(c.Mode), c.Mode == domain.PauseImmediate, c.Reason, c.Actor); err != nil {
			return false, fmt.Errorf("pause the fort: %w", err)
		}
		return true, nil
	}
	return true, eachPauseScope(c, func(kind domain.PauseScopeKind, id string) error {
		if _, err := tx.ExecContext(ctx, policySQL(
			`INSERT INTO fleet_pause_scopes (scope_kind, scope_id, paused, mode, revision, last_stop_revision, reason, paused_at, updated_by)
			 VALUES (?, ?, TRUE, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (scope_kind, scope_id) DO UPDATE SET
			 paused_at = CASE WHEN fleet_pause_scopes.paused THEN fleet_pause_scopes.paused_at ELSE excluded.paused_at END,
			 paused = TRUE, mode = excluded.mode, revision = excluded.revision,
			 last_stop_revision = CASE WHEN excluded.last_stop_revision > 0 THEN excluded.last_stop_revision ELSE fleet_pause_scopes.last_stop_revision END,
			 reason = excluded.reason, updated_by = excluded.updated_by`),
			string(kind), id, string(c.Mode), revision, stop, c.Reason, now, c.Actor); err != nil {
			return fmt.Errorf("pause %s %s: %w", kind, id, err)
		}
		return nil
	})
}

// resumeScopes clears the pauses of what c names and keeps their
// last_stop_revision. It reports whether any of them was paused.
func resumeScopes(ctx context.Context, tx *sql.Tx, c domain.FleetPauseChange, revision int64) (changed bool, err error) {
	exec := func(query string, args ...any) error {
		res, err := tx.ExecContext(ctx, policySQL(query), args...)
		if err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		changed = changed || n > 0
		return nil
	}
	if c.All {
		err = exec("UPDATE fleet_pause SET paused = FALSE, mode = '', paused_at = NULL, reason = ?, updated_by = ? WHERE id = 1 AND paused",
			c.Reason, c.Actor)
		return changed, err
	}
	err = eachPauseScope(c, func(kind domain.PauseScopeKind, id string) error {
		return exec(`UPDATE fleet_pause_scopes SET paused = FALSE, mode = '', paused_at = NULL, reason = ?, updated_by = ?, revision = ?
			 WHERE scope_kind = ? AND scope_id = ? AND paused`, c.Reason, c.Actor, revision, string(kind), id)
	})
	return changed, err
}

func eachPauseScope(c domain.FleetPauseChange, fn func(kind domain.PauseScopeKind, id string) error) error {
	for _, id := range c.TeamIDs {
		if err := fn(domain.PauseScopeTeam, id); err != nil {
			return err
		}
	}
	for _, id := range c.AgentIDs {
		if err := fn(domain.PauseScopeAgent, id); err != nil {
			return err
		}
	}
	return nil
}

// WatchFleetPause: see domain.FleetPauseStore.
func (s *Store) WatchFleetPause() (<-chan struct{}, func()) {
	return s.paused.Watch(invalidationPoll)
}
