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
	if err := s.prepareRole(ctx, r); err != nil {
		return err
	}
	return insertRole(ctx, s.db, r)
}

// prepareRole validates a new role and fills in its defaults.
func (s *Store) prepareRole(ctx context.Context, r *domain.Role) error {
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}

	if !domain.ValidRoleLockMode(r.LockMode) {
		return fmt.Errorf("%w: lock mode %q", domain.ErrInvalidRole, r.LockMode)
	}
	if r.LockMode == "" {
		r.LockMode = domain.RoleLockInherit
	}
	return domain.CheckRoleOwnership(ctx, s, "", r.Name, r.OwnerTeamID, r.ParentID)
}

// insertRole stores a role that prepareRole accepted.
func insertRole(ctx context.Context, q provisioningExecer, r *domain.Role) error {
	var parentID, owner *string
	if r.ParentID != "" {
		parentID = &r.ParentID
	}
	if r.OwnerTeamID != "" {
		owner = &r.OwnerTeamID
	}
	_, err := q.ExecContext(ctx,
		"INSERT INTO roles (id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		r.ID, r.Name, parentID, r.Builtin, r.BuiltinVersion, owner, r.LockMode, r.CreatedAt.UTC(), r.UpdatedAt.UTC())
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
	var parentID, owner sql.NullString
	err := s.db.QueryRowContext(ctx,
		"SELECT id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at FROM roles WHERE id = ?", id,
	).Scan(&r.ID, &r.Name, &parentID, &r.Builtin, &r.BuiltinVersion, &owner, &r.LockMode, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: role %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get role: %w", err)
	}
	if parentID.Valid {
		r.ParentID = parentID.String
	}
	r.OwnerTeamID = owner.String
	return &r, nil
}

func (s *Store) ListRoles(ctx context.Context, parentID string) ([]*domain.Role, error) {
	var rows *sql.Rows
	var err error

	if parentID != "" {
		rows, err = s.db.QueryContext(ctx,
			"SELECT id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at FROM roles WHERE parent_id = ? ORDER BY name",
			parentID)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at FROM roles ORDER BY name")
	}
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	defer rows.Close()

	var roles []*domain.Role
	for rows.Next() {
		var r domain.Role
		var pid, owner sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &pid, &r.Builtin, &r.BuiltinVersion, &owner, &r.LockMode, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan role: %w", err)
		}
		if pid.Valid {
			r.ParentID = pid.String
		}
		r.OwnerTeamID = owner.String
		roles = append(roles, &r)
	}
	return roles, rows.Err()
}

func (s *Store) UpdateRole(ctx context.Context, id, name, parentID string) error {
	cur, err := s.GetRole(ctx, id)
	if err != nil {
		return err
	}
	if err := domain.CheckRoleOwnership(ctx, s, "", name, cur.OwnerTeamID, parentID); err != nil {
		return err
	}
	var pid *string
	if parentID != "" {
		pid = &parentID
	}

	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	res, err := tx.ExecContext(ctx,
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
	var events []domain.AuthzInvalidation
	if name != cur.Name {
		// Bundle assignments go by role name.
		events = append(events, policyInvalidation())
	}
	return s.commitInvalidating(ctx, tx, end, events...)
}

func (s *Store) DeleteRole(ctx context.Context, id string, actor domain.Actor) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback()
	// People may hold the role: their grants go with it.
	if err := bumpDirectory(ctx, tx); err != nil {
		return err
	}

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
	return s.commitInvalidating(ctx, tx, end, policyInvalidation())
}

// GetRoleChain returns the inheritance chain from the given role to the root,
// up to maxDepth levels. Uses a recursive CTE. Ordered leaf-to-root.
func (s *Store) GetRoleChain(ctx context.Context, roleID string, maxDepth int) ([]*domain.Role, error) {
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE chain(id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at, depth) AS (
			SELECT id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at, 1
			FROM roles WHERE id = ?
			UNION ALL
			SELECT r.id, r.name, r.parent_id, r.builtin, r.builtin_version, r.owner_team_id, r.lock_mode, r.created_at, r.updated_at, c.depth + 1
			FROM roles r
			JOIN chain c ON r.id = c.parent_id
			WHERE c.depth < ?
		)
		SELECT id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at FROM chain ORDER BY depth
	`, roleID, maxDepth)
	if err != nil {
		return nil, fmt.Errorf("get role chain: %w", err)
	}
	defer rows.Close()

	var chain []*domain.Role
	for rows.Next() {
		var r domain.Role
		var pid, owner sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &pid, &r.Builtin, &r.BuiltinVersion, &owner, &r.LockMode, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan role chain: %w", err)
		}
		if pid.Valid {
			r.ParentID = pid.String
		}
		r.OwnerTeamID = owner.String
		chain = append(chain, &r)
	}
	return chain, rows.Err()
}

func (s *Store) LookupRoleByName(ctx context.Context, name string) (*domain.Role, error) {
	var r domain.Role
	var parentID, owner sql.NullString
	err := s.db.QueryRowContext(ctx,
		"SELECT id, name, parent_id, builtin, builtin_version, owner_team_id, lock_mode, created_at, updated_at FROM roles WHERE name = ?", name,
	).Scan(&r.ID, &r.Name, &parentID, &r.Builtin, &r.BuiltinVersion, &owner, &r.LockMode, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: role named %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup role by name: %w", err)
	}
	if parentID.Valid {
		r.ParentID = parentID.String
	}
	r.OwnerTeamID = owner.String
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

// SetRoleOwner moves the role to a team; "" removes the owner.
func (s *Store) SetRoleOwner(ctx context.Context, id, ownerTeamID string) error {
	cur, err := s.GetRole(ctx, id)
	if err != nil {
		return err
	}
	if err := domain.CheckRoleOwnership(ctx, s, id, cur.Name, ownerTeamID, cur.ParentID); err != nil {
		return err
	}
	var owner *string
	if ownerTeamID != "" {
		owner = &ownerTeamID
	}
	if _, err := s.db.ExecContext(ctx,
		"UPDATE roles SET owner_team_id = ?, updated_at = datetime('now') WHERE id = ?", owner, id); err != nil {
		return fmt.Errorf("set role owner: %w", err)
	}
	return nil
}

// SetRoleLock sets the lock mode of the role.
func (s *Store) SetRoleLock(ctx context.Context, id, mode string) error {
	if mode == "" || !domain.ValidRoleLockMode(mode) {
		return fmt.Errorf("%w: lock mode %q must be inherit, locked or unlocked", domain.ErrInvalidRole, mode)
	}
	res, err := s.db.ExecContext(ctx,
		"UPDATE roles SET lock_mode = ?, updated_at = datetime('now') WHERE id = ?", mode, id)
	if err != nil {
		return fmt.Errorf("set role lock: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: role %q", domain.ErrNotFound, id)
	}
	return nil
}

func (s *Store) ListRoleHolders(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT r.name, a.name FROM agent_roles ar JOIN roles r ON r.id = ar.role_id JOIN agents a ON a.id = ar.agent_id ORDER BY r.name, a.name")
	if err != nil {
		return nil, fmt.Errorf("list role holders: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var role, agent string
		if err := rows.Scan(&role, &agent); err != nil {
			return nil, fmt.Errorf("scan role holder: %w", err)
		}
		out[role] = append(out[role], agent)
	}
	return out, rows.Err()
}
