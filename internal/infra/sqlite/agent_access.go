// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/agent_access.go.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
)

// SetAgentAccess: see domain.AgentStore. A trigger (migration 067) removes the
// agent's handoff and writer proofs when this disables it.
func (s *Store) SetAgentAccess(ctx context.Context, agentID string, access domain.AgentAccess) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if err := lockAgent(ctx, tx, agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, policySQL(
		"UPDATE agents SET access_state = ?, access_reason = ?, access_changed_by = ?, access_changed_at = ? WHERE id = ?"),
		string(access.State), access.Reason, access.ChangedBy, replacementTS(access.ChangedAt), agentID); err != nil {
		return fmt.Errorf("set agent access: %w", err)
	}
	return s.commitInvalidating(ctx, tx, end, agentInvalidation(agentID))
}

// AgentAccessDenied: see domain.AgentStore.
func (s *Store) AgentAccessDenied(ctx context.Context, id string, orName bool) (bool, error) {
	found, denied, err := agentAccessDenied(ctx, s.db, "id", id)
	if err != nil || found || !orName {
		return denied, err
	}
	_, denied, err = agentAccessDenied(ctx, s.db, "name", id)
	return denied, err
}

// agentAccessDenied reads the access of the agent whose column (id or name) has
// the value.
func agentAccessDenied(ctx context.Context, q policyQuerier, column, value string) (found, denied bool, err error) {
	err = q.QueryRowContext(ctx, policySQL("SELECT access_state <> 'active' FROM agents WHERE "+column+" = ?"), value).Scan(&denied)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("read agent access: %w", err)
	}
	return true, denied, nil
}
