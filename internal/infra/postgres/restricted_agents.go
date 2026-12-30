// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"fmt"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

// IsRestrictedAgentID: see domain.AgentStore.
func (s *Store) IsRestrictedAgentID(ctx context.Context, id string) (bool, error) {
	var found bool
	if err := s.db.QueryRowContext(ctx,
		policySQL("SELECT EXISTS (SELECT 1 FROM restricted_agent_ids WHERE agent_id = ?)"), id).Scan(boolScan{&found}); err != nil {
		return false, fmt.Errorf("look up restricted agent id: %w", err)
	}
	return found, nil
}

// recordRestrictedAgent remembers the ID of an agent that is about to be
// deleted, unless its primary team has full organization memory.
func recordRestrictedAgent(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, policySQL(`INSERT INTO restricted_agent_ids (agent_id)
		SELECT a.id FROM agents a WHERE a.id = ? AND NOT EXISTS (
			SELECT 1 FROM teams t WHERE t.id = a.team_id AND t.deleted_at IS NULL AND t.org_memory = 'full')
		ON CONFLICT (agent_id) DO NOTHING`), id); err != nil {
		return fmt.Errorf("record restricted agent id: %w", err)
	}
	return nil
}

// forgetRestrictedAgent is for a new agent with the ID: from now on its own
// primary team decides.
func forgetRestrictedAgent(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM restricted_agent_ids WHERE agent_id = ?"), id); err != nil {
		return fmt.Errorf("forget restricted agent id: %w", err)
	}
	return nil
}
