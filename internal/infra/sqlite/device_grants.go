// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/device_grants.go.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ListDeviceGrants returns the allow-list of d.
func (s *Store) ListDeviceGrants(ctx context.Context, d domain.DeviceRef) ([]domain.DeviceGrant, error) {
	rows, err := s.db.QueryContext(ctx, profileQ(
		`SELECT COALESCE(agent_id, ''), COALESCE(team_id, ''), created_by, created_at
		 FROM device_grants WHERE owner_subject = ? AND device_kind = ? AND device_serial = ?
		 ORDER BY CASE WHEN agent_id IS NULL THEN 1 ELSE 0 END, agent_id, team_id`),
		d.Owner, d.Kind, d.Serial)
	if err != nil {
		return nil, fmt.Errorf("list device grants: %w", err)
	}
	defer rows.Close()
	out := []domain.DeviceGrant{}
	for rows.Next() {
		var g domain.DeviceGrant
		if err := rows.Scan(&g.AgentID, &g.TeamID, &g.CreatedBy, profileTime{&g.CreatedAt}); err != nil {
			return nil, fmt.Errorf("scan device grant: %w", err)
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list device grants: %w", err)
	}
	return out, nil
}

// ListOwnerDeviceGrants returns the devices of owner that have grants.
func (s *Store) ListOwnerDeviceGrants(ctx context.Context, owner string) ([]domain.OwnerDeviceGrants, error) {
	rows, err := s.db.QueryContext(ctx, profileQ(
		`SELECT device_kind, device_serial, COALESCE(agent_id, ''), COALESCE(team_id, ''), created_by, created_at
		 FROM device_grants WHERE owner_subject = ?
		 ORDER BY device_kind, device_serial, CASE WHEN agent_id IS NULL THEN 1 ELSE 0 END, agent_id, team_id`), owner)
	if err != nil {
		return nil, fmt.Errorf("list owner device grants: %w", err)
	}
	defer rows.Close()
	out := []domain.OwnerDeviceGrants{}
	for rows.Next() {
		d := domain.DeviceRef{Owner: owner}
		var g domain.DeviceGrant
		if err := rows.Scan(&d.Kind, &d.Serial, &g.AgentID, &g.TeamID, &g.CreatedBy, profileTime{&g.CreatedAt}); err != nil {
			return nil, fmt.Errorf("scan owner device grant: %w", err)
		}
		if n := len(out); n == 0 || out[n-1].Device != d {
			out = append(out, domain.OwnerDeviceGrants{Device: d})
		}
		last := &out[len(out)-1]
		last.Grants = append(last.Grants, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list owner device grants: %w", err)
	}
	// Byte order, whatever the collation of the database.
	slices.SortFunc(out, func(a, b domain.OwnerDeviceGrants) int {
		return cmp.Or(cmp.Compare(a.Device.Kind, b.Device.Kind), cmp.Compare(a.Device.Serial, b.Device.Serial))
	})
	return out, nil
}

// ReplaceDeviceGrants replaces the allow-list of d with grants.
func (s *Store) ReplaceDeviceGrants(ctx context.Context, d domain.DeviceRef, grants []domain.DeviceGrant) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if err := domain.ValidateDeviceGrants(grants); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Keep the creation time of grants that stay.
	kept := map[[2]string]time.Time{}
	rows, err := tx.QueryContext(ctx, profileQ(
		`SELECT COALESCE(agent_id, ''), COALESCE(team_id, ''), created_at FROM device_grants
		 WHERE owner_subject = ? AND device_kind = ? AND device_serial = ?`), d.Owner, d.Kind, d.Serial)
	if err != nil {
		return fmt.Errorf("read device grants: %w", err)
	}
	for rows.Next() {
		var agentID, teamID string
		var at time.Time
		if err := rows.Scan(&agentID, &teamID, profileTime{&at}); err != nil {
			rows.Close()
			return fmt.Errorf("scan device grant: %w", err)
		}
		kept[[2]string{agentID, teamID}] = at
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read device grants: %w", err)
	}

	if _, err := tx.ExecContext(ctx, profileQ(
		`DELETE FROM device_grants WHERE owner_subject = ? AND device_kind = ? AND device_serial = ?`),
		d.Owner, d.Kind, d.Serial); err != nil {
		return fmt.Errorf("clear device grants: %w", err)
	}
	now := time.Now().UTC()
	for i := range grants {
		g := &grants[i]
		if g.TeamID != "" {
			if err := requireLiveTeam(ctx, tx, g.TeamID); err != nil {
				return err
			}
		}
		g.CreatedAt = now
		if at, ok := kept[[2]string{g.AgentID, g.TeamID}]; ok {
			g.CreatedAt = at
		}
		_, err := tx.ExecContext(ctx, profileQ(
			`INSERT INTO device_grants (owner_subject, device_kind, device_serial, agent_id, team_id, created_by, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`),
			d.Owner, d.Kind, d.Serial, nullableString(g.AgentID), nullableString(g.TeamID), g.CreatedBy, profileTS(g.CreatedAt))
		if err != nil {
			if isForeignKeyViolation(err) {
				return fmt.Errorf("%w: agent %q", domain.ErrNotFound, g.AgentID)
			}
			return fmt.Errorf("insert device grant: %w", err)
		}
	}
	if err := s.commitInvalidating(ctx, tx, tx, deviceInvalidation(d)); err != nil {
		return fmt.Errorf("commit device grants: %w", err)
	}
	return nil
}

// DeleteDeviceGrants removes the allow-list of d.
func (s *Store) DeleteDeviceGrants(ctx context.Context, d domain.DeviceRef) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, profileQ(
		`DELETE FROM device_grants WHERE owner_subject = ? AND device_kind = ? AND device_serial = ?`),
		d.Owner, d.Kind, d.Serial)
	if err != nil {
		return fmt.Errorf("delete device grants: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: grants of device %s/%s", domain.ErrNotFound, d.Kind, d.Serial)
	}
	if err := s.commitInvalidating(ctx, tx, tx, deviceInvalidation(d)); err != nil {
		return fmt.Errorf("commit device grants: %w", err)
	}
	return nil
}
