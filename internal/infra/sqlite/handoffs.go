// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func scanAgentHandoff(row interface{ Scan(dest ...any) error }) (*domain.AgentHandoff, error) {
	var h domain.AgentHandoff
	var updatedRaw string
	if err := row.Scan(&h.AgentID, &h.Content, &updatedRaw); err != nil {
		return nil, err
	}
	var err error
	if h.UpdatedAt, err = parseTimeString(updatedRaw); err != nil {
		return nil, fmt.Errorf("parse updated_at: %w", err)
	}
	return &h, nil
}

// PutAgentHandoff creates or replaces the agent's single handoff slot.
func (s *Store) PutAgentHandoff(ctx context.Context, agentID, content string) (*domain.AgentHandoff, error) {
	now := time.Now().UTC()
	h, err := scanAgentHandoff(s.db.QueryRowContext(ctx,
		`INSERT INTO agent_handoffs (agent_id, content, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT (agent_id) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at
		 RETURNING agent_id, content, updated_at`,
		agentID, content, now.Format(time.RFC3339Nano)))
	if err != nil {
		if isForeignKeyViolation(err) {
			return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
		}
		return nil, fmt.Errorf("put agent handoff: %w", err)
	}
	return h, nil
}

// GetAgentHandoff returns ErrNotFound when the agent has no handoff.
func (s *Store) GetAgentHandoff(ctx context.Context, agentID string) (*domain.AgentHandoff, error) {
	h, err := scanAgentHandoff(s.db.QueryRowContext(ctx,
		"SELECT agent_id, content, updated_at FROM agent_handoffs WHERE agent_id = ?", agentID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: handoff for agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get agent handoff: %w", err)
	}
	return h, nil
}

// DeleteAgentHandoff clears the agent's handoff. It succeeds when there is none.
func (s *Store) DeleteAgentHandoff(ctx context.Context, agentID string) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM agent_handoffs WHERE agent_id = ?", agentID); err != nil {
		return fmt.Errorf("delete agent handoff: %w", err)
	}
	return nil
}
