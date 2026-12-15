// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/switches.go.

import (
	"context"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
)

// UpdateAgentSwitch saves sw if nobody else changed it.
func (s *Store) UpdateAgentSwitch(ctx context.Context, agentID string, sw *domain.AgentSwitch) error {
	res, err := s.db.ExecContext(ctx, profileQ(
		`UPDATE agents SET enabled = ?, switch_step = ?, switch_now = ?, switch_revision = ?, switch_error = ?,
		 switch_changed_by = ?, switch_changed_at = ?, switch_version = switch_version + 1 WHERE id = ? AND switch_version = ?`),
		sw.Enabled, string(sw.Step), sw.Now, sw.TargetRevision, sw.Error, sw.ChangedBy, replacementTS(sw.ChangedAt), agentID, sw.Version)
	if err != nil {
		return fmt.Errorf("update agent switch: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: agent %q", domain.ErrSwitchConflict, agentID)
	}
	sw.Version++
	return nil
}

// ListSwitchingAgents returns the IDs of agents whose switch is not settled.
func (s *Store) ListSwitchingAgents(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM agents WHERE switch_step NOT IN ('on', 'off', 'failed') ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list switching agents: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan switching agent: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
