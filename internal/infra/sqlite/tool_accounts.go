// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/tool_accounts.go.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const toolAccountCols = "id, tool, name, description, credential_kind, credential_ref, created_at, updated_at"

func scanToolAccount(row rowScanner) (*domain.ToolAccount, error) {
	var a domain.ToolAccount
	if err := row.Scan(&a.ID, &a.Tool, &a.Name, &a.Description, &a.Credential.Kind, &a.Credential.Ref,
		profileTime{&a.CreatedAt}, profileTime{&a.UpdatedAt}); err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateToolAccount stores a.
func (s *Store) CreateToolAccount(ctx context.Context, a *domain.ToolAccount) error {
	if err := a.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Microsecond) // as PostgreSQL stores it
	_, err := s.db.ExecContext(ctx, profileQ("INSERT INTO tool_accounts ("+toolAccountCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?)"),
		a.ID, a.Tool, a.Name, a.Description, a.Credential.Kind, a.Credential.Ref, profileTS(now), profileTS(now))
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: a tool account has ID %s or name %q", domain.ErrAlreadyExists, a.ID, a.Name)
	}
	if err != nil {
		return fmt.Errorf("create tool account: %w", err)
	}
	a.CreatedAt, a.UpdatedAt = now, now
	return nil
}

// GetToolAccount returns the account with the ID.
func (s *Store) GetToolAccount(ctx context.Context, id string) (*domain.ToolAccount, error) {
	a, err := scanToolAccount(s.db.QueryRowContext(ctx, profileQ("SELECT "+toolAccountCols+" FROM tool_accounts WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: tool account %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get tool account: %w", err)
	}
	return a, nil
}

// ListToolAccounts returns all accounts ordered by name.
func (s *Store) ListToolAccounts(ctx context.Context) ([]*domain.ToolAccount, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+toolAccountCols+" FROM tool_accounts ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list tool accounts: %w", err)
	}
	defer rows.Close()
	var out []*domain.ToolAccount
	for rows.Next() {
		a, err := scanToolAccount(rows)
		if err != nil {
			return nil, fmt.Errorf("scan tool account: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateToolAccount saves the name, description and credential of a.ID.
func (s *Store) UpdateToolAccount(ctx context.Context, a *domain.ToolAccount) error {
	if err := a.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Microsecond) // as PostgreSQL stores it
	res, err := s.db.ExecContext(ctx, profileQ(
		"UPDATE tool_accounts SET name = ?, description = ?, credential_kind = ?, credential_ref = ?, updated_at = ? WHERE id = ? AND tool = ?"),
		a.Name, a.Description, a.Credential.Kind, a.Credential.Ref, profileTS(now), a.ID, a.Tool)
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: another tool account is called %q", domain.ErrAlreadyExists, a.Name)
	}
	if err != nil {
		return fmt.Errorf("update tool account: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: tool account %q for tool %q", domain.ErrNotFound, a.ID, a.Tool)
	}
	a.UpdatedAt = now
	return nil
}

// DeleteToolAccount deletes the account and its grants.
func (s *Store) DeleteToolAccount(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM tool_accounts WHERE id = ?"), id)
	if err != nil {
		return fmt.Errorf("delete tool account: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: tool account %q", domain.ErrNotFound, id)
	}
	return nil
}

// PutToolGrant grants the account to the agent; granting again keeps the
// first grant and fills g from it.
func (s *Store) PutToolGrant(ctx context.Context, g *domain.ToolGrant) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, profileQ("SELECT 1 FROM tool_accounts WHERE id = ?"), g.ToolAccountID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: tool account %q", domain.ErrNotFound, g.ToolAccountID)
	} else if err != nil {
		return fmt.Errorf("get tool account: %w", err)
	}
	if err := tx.QueryRowContext(ctx, profileQ("SELECT 1 FROM agents WHERE id = ?"), g.AgentID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: agent %q", domain.ErrNotFound, g.AgentID)
	} else if err != nil {
		return fmt.Errorf("get agent: %w", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond) // as PostgreSQL stores it
	if _, err := tx.ExecContext(ctx, profileQ(
		`INSERT INTO tool_grants (tool_account_id, agent_id, granted_by, granted_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (tool_account_id, agent_id) DO NOTHING`),
		g.ToolAccountID, g.AgentID, g.GrantedBy, profileTS(now)); err != nil {
		return fmt.Errorf("put tool grant: %w", err)
	}
	if err := tx.QueryRowContext(ctx, profileQ("SELECT granted_by, granted_at FROM tool_grants WHERE tool_account_id = ? AND agent_id = ?"),
		g.ToolAccountID, g.AgentID).Scan(&g.GrantedBy, profileTime{&g.GrantedAt}); err != nil {
		return fmt.Errorf("get tool grant: %w", err)
	}
	return tx.Commit()
}

// DeleteToolGrant revokes a grant.
func (s *Store) DeleteToolGrant(ctx context.Context, toolAccountID, agentID string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM tool_grants WHERE tool_account_id = ? AND agent_id = ?"), toolAccountID, agentID)
	if err != nil {
		return fmt.Errorf("delete tool grant: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: agent %q has no grant of tool account %q", domain.ErrNotFound, agentID, toolAccountID)
	}
	return nil
}

// ListToolGrants lists grants, narrowed to an account and/or an agent.
func (s *Store) ListToolGrants(ctx context.Context, toolAccountID, agentID string) ([]*domain.ToolGrant, error) {
	q, args := "SELECT tool_account_id, agent_id, granted_by, granted_at FROM tool_grants WHERE 1 = 1", []any{}
	if toolAccountID != "" {
		q, args = q+" AND tool_account_id = ?", append(args, toolAccountID)
	}
	if agentID != "" {
		q, args = q+" AND agent_id = ?", append(args, agentID)
	}
	rows, err := s.db.QueryContext(ctx, profileQ(q+" ORDER BY tool_account_id, agent_id"), args...)
	if err != nil {
		return nil, fmt.Errorf("list tool grants: %w", err)
	}
	defer rows.Close()
	var out []*domain.ToolGrant
	for rows.Next() {
		var g domain.ToolGrant
		if err := rows.Scan(&g.ToolAccountID, &g.AgentID, &g.GrantedBy, profileTime{&g.GrantedAt}); err != nil {
			return nil, fmt.Errorf("scan tool grant: %w", err)
		}
		out = append(out, &g)
	}
	return out, rows.Err()
}

// ListToolBindings returns the bindings of the agent's grants.
func (s *Store) ListToolBindings(ctx context.Context, agentID string) ([]domain.ToolBinding, error) {
	rows, err := s.db.QueryContext(ctx, profileQ(
		`SELECT a.tool, a.id, a.credential_kind, a.credential_ref FROM tool_grants g
		 JOIN tool_accounts a ON a.id = g.tool_account_id
		 WHERE g.agent_id = ? ORDER BY a.tool, a.id`), agentID)
	if err != nil {
		return nil, fmt.Errorf("list tool bindings: %w", err)
	}
	defer rows.Close()
	var out []domain.ToolBinding
	for rows.Next() {
		var b domain.ToolBinding
		if err := rows.Scan(&b.Tool, &b.ToolAccountID, &b.CredentialSource.Kind, &b.CredentialSource.Ref); err != nil {
			return nil, fmt.Errorf("scan tool binding: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
