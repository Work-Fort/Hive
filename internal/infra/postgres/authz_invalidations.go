// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/authz_invalidations.go.

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// commitInvalidating ends tx, which s.begin or s.db.BeginTx started, and adds
// events to the invalidation log as its last statement.
//
// The row of authz_invalidation_state is locked from there to the end of the
// commit, so numbers are given out in commit order. No transaction may take
// another lock after it, and so it can't be part of a deadlock. In a guarded
// write, which goes on after this, GuardedWrite adds the events at its end.
func (s *Store) commitInvalidating(ctx context.Context, tx *sql.Tx, end txEnd, events ...domain.AuthzInvalidation) error {
	if len(events) == 0 {
		return end.Commit()
	}
	if s.guarded != nil {
		s.guarded.invalidations = append(s.guarded.invalidations, events...)
		return end.Commit()
	}
	if err := appendAuthzInvalidations(ctx, tx, events); err != nil {
		return err
	}
	if err := end.Commit(); err != nil {
		return err
	}
	s.invalidated.Notify()
	return nil
}

func appendAuthzInvalidations(ctx context.Context, tx *sql.Tx, events []domain.AuthzInvalidation) error {
	n := int64(len(events))
	var last, dropped int64
	if err := tx.QueryRowContext(ctx, policySQL(
		"UPDATE authz_invalidation_state SET last_seq = last_seq + ? WHERE id = 1 RETURNING last_seq, dropped_through"), n).
		Scan(&last, &dropped); err != nil {
		return fmt.Errorf("number authz invalidations: %w", err)
	}
	now := time.Now()
	for i, e := range events {
		if _, err := tx.ExecContext(ctx, policySQL(
			`INSERT INTO authz_invalidations (seq, occurred_at, kind, owner, device_kind, device_serial, agent_id, team_id)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
			last-n+1+int64(i), policyTS(now), string(e.Kind), e.Device.Owner, e.Device.Kind, e.Device.Serial, e.AgentID, e.TeamID); err != nil {
			return fmt.Errorf("add authz invalidation: %w", err)
		}
	}
	drop := last - domain.MaxAuthzInvalidations
	if drop <= dropped {
		return nil
	}
	if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM authz_invalidations WHERE seq <= ?"), drop); err != nil {
		return fmt.Errorf("drop old authz invalidations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, policySQL("UPDATE authz_invalidation_state SET dropped_through = ? WHERE id = 1"), drop); err != nil {
		return fmt.Errorf("drop old authz invalidations: %w", err)
	}
	return nil
}

func policyInvalidation() domain.AuthzInvalidation {
	return domain.AuthzInvalidation{Kind: domain.InvalidatePolicy}
}

func deviceInvalidation(d domain.DeviceRef) domain.AuthzInvalidation {
	return domain.AuthzInvalidation{Kind: domain.InvalidateDeviceGrant, Device: d}
}

func agentInvalidation(agentID string) domain.AuthzInvalidation {
	return domain.AuthzInvalidation{Kind: domain.InvalidateAgentAccess, AgentID: agentID}
}

// memberInvalidation is about one member of a team, or with agentID "" about a
// person or the whole team.
func memberInvalidation(teamID, agentID string) domain.AuthzInvalidation {
	return domain.AuthzInvalidation{Kind: domain.InvalidateTeamMembership, TeamID: teamID, AgentID: agentID}
}

// teamMemberInvalidation leaves out who a person is: the log has only agent IDs.
func teamMemberInvalidation(teamID string, kind domain.MemberKind, principal string) domain.AuthzInvalidation {
	if kind != domain.MemberKindAgent {
		principal = ""
	}
	return memberInvalidation(teamID, principal)
}

// RecordPolicyChange: see domain.AuthzInvalidationStore.
func (s *Store) RecordPolicyChange(ctx context.Context) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	return s.commitInvalidating(ctx, tx, end, policyInvalidation())
}

// WatchAuthzInvalidations: see domain.AuthzInvalidationStore.
func (s *Store) WatchAuthzInvalidations() (<-chan struct{}, func()) {
	return s.invalidated.Watch(invalidationPoll)
}

// ReadAuthzInvalidations: see domain.AuthzInvalidationStore.
func (s *Store) ReadAuthzInvalidations(ctx context.Context, after uint64, limit int) (*domain.AuthzInvalidationPage, error) {
	// One snapshot, so that nothing is dropped between the two reads.
	tx, end, err := s.begin(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, fmt.Errorf("begin authz invalidations: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	p := &domain.AuthzInvalidationPage{}
	if err := tx.QueryRowContext(ctx, "SELECT stream_epoch, last_seq, dropped_through FROM authz_invalidation_state WHERE id = 1").
		Scan(&p.Epoch, &p.LastSeq, &p.DroppedThrough); err != nil {
		return nil, fmt.Errorf("read authz invalidation state: %w", err)
	}
	if after < p.LastSeq {
		if p.Events, err = listAuthzInvalidations(ctx, tx, after, limit); err != nil {
			return nil, err
		}
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("end authz invalidations: %w", err)
	}
	return p, nil
}

// listAuthzInvalidations needs an after that is below last_seq, and so fits the
// column.
func listAuthzInvalidations(ctx context.Context, tx *sql.Tx, after uint64, limit int) ([]domain.AuthzInvalidation, error) {
	rows, err := tx.QueryContext(ctx, policySQL(
		`SELECT seq, occurred_at, kind, owner, device_kind, device_serial, agent_id, team_id
		 FROM authz_invalidations WHERE seq > ? ORDER BY seq LIMIT ?`), int64(after), limit) //nolint:gosec // see above
	if err != nil {
		return nil, fmt.Errorf("list authz invalidations: %w", err)
	}
	defer rows.Close()
	var out []domain.AuthzInvalidation
	for rows.Next() {
		var e domain.AuthzInvalidation
		if err := rows.Scan(&e.Seq, tsScan{&e.OccurredAt}, &e.Kind, &e.Device.Owner, &e.Device.Kind, &e.Device.Serial, &e.AgentID, &e.TeamID); err != nil {
			return nil, fmt.Errorf("scan authz invalidation: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list authz invalidations: %w", err)
	}
	return out, nil
}
