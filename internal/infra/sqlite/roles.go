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

func (s *Store) CreateRole(ctx context.Context, r *domain.Role) error {
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}

	var parentID *string
	if r.ParentID != "" {
		parentID = &r.ParentID
	}

	_, err := s.db.ExecContext(ctx,
		"INSERT INTO roles (id, name, parent_id, builtin, builtin_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		r.ID, r.Name, parentID, r.Builtin, r.BuiltinVersion, r.CreatedAt.UTC(), r.UpdatedAt.UTC())
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: role %q", domain.ErrAlreadyExists, r.Name)
		}
		return fmt.Errorf("insert role: %w", err)
	}
	return nil
}

func (s *Store) GetRole(ctx context.Context, id string) (*domain.Role, error) {
	var r domain.Role
	var parentID sql.NullString
	err := s.db.QueryRowContext(ctx,
		"SELECT id, name, parent_id, builtin, builtin_version, created_at, updated_at FROM roles WHERE id = ?", id,
	).Scan(&r.ID, &r.Name, &parentID, &r.Builtin, &r.BuiltinVersion, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: role %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get role: %w", err)
	}
	if parentID.Valid {
		r.ParentID = parentID.String
	}
	return &r, nil
}

func (s *Store) ListRoles(ctx context.Context, parentID string) ([]*domain.Role, error) {
	var rows *sql.Rows
	var err error

	if parentID != "" {
		rows, err = s.db.QueryContext(ctx,
			"SELECT id, name, parent_id, builtin, builtin_version, created_at, updated_at FROM roles WHERE parent_id = ? ORDER BY name",
			parentID)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT id, name, parent_id, builtin, builtin_version, created_at, updated_at FROM roles ORDER BY name")
	}
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	defer rows.Close()

	var roles []*domain.Role
	for rows.Next() {
		var r domain.Role
		var pid sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &pid, &r.Builtin, &r.BuiltinVersion, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan role: %w", err)
		}
		if pid.Valid {
			r.ParentID = pid.String
		}
		roles = append(roles, &r)
	}
	return roles, rows.Err()
}

func (s *Store) UpdateRole(ctx context.Context, id, name, parentID string) error {
	var pid *string
	if parentID != "" {
		pid = &parentID
	}

	res, err := s.db.ExecContext(ctx,
		"UPDATE roles SET name = ?, parent_id = ?, updated_at = datetime('now') WHERE id = ?",
		name, pid, id)
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: role %q", domain.ErrAlreadyExists, name)
		}
		return fmt.Errorf("update role: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: role %q", domain.ErrNotFound, id)
	}
	return nil
}

func (s *Store) DeleteRole(ctx context.Context, id string, actor domain.Actor) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Check for child roles
	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM roles WHERE parent_id = ?", id,
	).Scan(&count); err != nil {
		return fmt.Errorf("count child roles: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: role has %d child roles", domain.ErrHasDependencies, count)
	}

	// Check for agent assignments
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM agent_roles WHERE role_id = ?", id,
	).Scan(&count); err != nil {
		return fmt.Errorf("count agent assignments for role: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: role assigned to %d agents", domain.ErrHasDependencies, count)
	}

	if err := lockOwner(ctx, tx, "roles", "id", id); err != nil {
		return err
	}
	if _, err := deleteDocuments(ctx, tx, actor, "d.role_id = ?", id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM roles WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete role: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: role %q", domain.ErrNotFound, id)
	}
	return tx.Commit()
}

// GetRoleChain returns the inheritance chain from the given role to the root,
// up to maxDepth levels. Uses a recursive CTE. Ordered leaf-to-root.
func (s *Store) GetRoleChain(ctx context.Context, roleID string, maxDepth int) ([]*domain.Role, error) {
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE chain(id, name, parent_id, builtin, builtin_version, created_at, updated_at, depth) AS (
			SELECT id, name, parent_id, builtin, builtin_version, created_at, updated_at, 1
			FROM roles WHERE id = ?
			UNION ALL
			SELECT r.id, r.name, r.parent_id, r.builtin, r.builtin_version, r.created_at, r.updated_at, c.depth + 1
			FROM roles r
			JOIN chain c ON r.id = c.parent_id
			WHERE c.depth < ?
		)
		SELECT id, name, parent_id, builtin, builtin_version, created_at, updated_at FROM chain ORDER BY depth
	`, roleID, maxDepth)
	if err != nil {
		return nil, fmt.Errorf("get role chain: %w", err)
	}
	defer rows.Close()

	var chain []*domain.Role
	for rows.Next() {
		var r domain.Role
		var pid sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &pid, &r.Builtin, &r.BuiltinVersion, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan role chain: %w", err)
		}
		if pid.Valid {
			r.ParentID = pid.String
		}
		chain = append(chain, &r)
	}
	return chain, rows.Err()
}

func (s *Store) LookupRoleByName(ctx context.Context, name string) (*domain.Role, error) {
	var r domain.Role
	var parentID sql.NullString
	err := s.db.QueryRowContext(ctx,
		"SELECT id, name, parent_id, builtin, builtin_version, created_at, updated_at FROM roles WHERE name = ?", name,
	).Scan(&r.ID, &r.Name, &parentID, &r.Builtin, &r.BuiltinVersion, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: role named %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup role by name: %w", err)
	}
	if parentID.Valid {
		r.ParentID = parentID.String
	}
	return &r, nil
}

// MarkRoleBuiltin flags the role as a built-in role at the given bundle
// version. Only Hive's built-in role sync calls it; the API never does.
func (s *Store) MarkRoleBuiltin(ctx context.Context, id string, version int) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE roles SET builtin = TRUE, builtin_version = ?, updated_at = datetime('now') WHERE id = ?",
		version, id)
	if err != nil {
		return fmt.Errorf("mark role builtin: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: role %q", domain.ErrNotFound, id)
	}
	return nil
}
