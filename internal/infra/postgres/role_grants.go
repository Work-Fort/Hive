// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// userRoleIDsSQL lists the exact roles of people, without duplicates.
const userRoleIDsSQL = `
SELECT principal, role_id FROM user_roles
UNION
SELECT m.principal, r.role_id FROM team_roles r
JOIN teams t ON t.id = r.team_id AND t.deleted_at IS NULL
JOIN team_members m ON m.team_id = r.team_id AND m.kind = 'user'`

// userRoleIDs returns the sorted role IDs of people by principal.
func userRoleIDs(ctx context.Context, q policyQuerier) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, userRoleIDsSQL)
	if err != nil {
		return nil, fmt.Errorf("list roles of people: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var principal, role string
		if err := rows.Scan(&principal, &role); err != nil {
			return nil, fmt.Errorf("scan role of person: %w", err)
		}
		out[principal] = append(out[principal], role)
	}
	for _, ids := range out {
		slices.Sort(ids)
	}
	return out, rows.Err()
}

// grantRole adds a row to table (user_roles or team_roles), whose column col
// names the holder, after check accepted it.
func (s *Store) grantRole(ctx context.Context, table, col, holder, roleID string, by domain.Actor, check func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	// Teams, roles and agents are deleted under this lock.
	if err := lockDirectory(ctx, tx); err != nil {
		return err
	}
	if err := check(tx); err != nil {
		return err
	}
	found, err := rowExists(ctx, tx, "SELECT 1 FROM roles WHERE id = ?", roleID)
	if err != nil {
		return fmt.Errorf("check role: %w", err)
	}
	if !found {
		return fmt.Errorf("%w: role %q", domain.ErrNotFound, roleID)
	}
	res, err := tx.ExecContext(ctx, policySQL("INSERT INTO "+table+" ("+col+", role_id, created_at, updated_by) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING"),
		holder, roleID, time.Now().UTC(), by.Name())
	if err != nil {
		return fmt.Errorf("grant role: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // granted already
	}
	if err := bumpDirectory(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit role grant: %w", err)
	}
	return nil
}

func (s *Store) revokeRole(ctx context.Context, table, col, holder, roleID string) error {
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, policySQL("DELETE FROM "+table+" WHERE "+col+" = ? AND role_id = ?"), holder, roleID)
		if err != nil {
			return fmt.Errorf("revoke role: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: role %q is not granted to %q", domain.ErrNotFound, roleID, holder)
		}
		return nil
	})
}

func (s *Store) listGrantedRoles(ctx context.Context, table, col, holder string) ([]*domain.Role, error) {
	rows, err := s.db.QueryContext(ctx, policySQL(`SELECT r.id, r.name, r.parent_id, r.builtin, r.builtin_version, r.owner_team_id, r.lock_mode, r.created_at, r.updated_at
		FROM `+table+` g JOIN roles r ON r.id = g.role_id WHERE g.`+col+` = ? ORDER BY r.name`), holder)
	if err != nil {
		return nil, fmt.Errorf("list granted roles: %w", err)
	}
	defer rows.Close()
	var out []*domain.Role
	for rows.Next() {
		var r domain.Role
		var parent, owner sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &parent, &r.Builtin, &r.BuiltinVersion, &owner, &r.LockMode, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan granted role: %w", err)
		}
		r.ParentID, r.OwnerTeamID = parent.String, owner.String
		out = append(out, &r)
	}
	return out, rows.Err()
}

func rowExists(ctx context.Context, q policyQuerier, query string, args ...any) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, policySQL(query), args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// GrantUserRole: see domain.RoleGrantStore.
func (s *Store) GrantUserRole(ctx context.Context, principal, roleID string, by domain.Actor) error {
	if err := domain.ValidateUserPrincipal(principal); err != nil {
		return err
	}
	return s.grantRole(ctx, "user_roles", "principal", principal, roleID, by, func(tx *sql.Tx) error {
		agent, err := rowExists(ctx, tx, "SELECT 1 FROM agents WHERE id = ?", principal)
		if err != nil {
			return fmt.Errorf("check principal: %w", err)
		}
		if agent {
			return fmt.Errorf("%w: %q is an agent; this grants roles to people only", domain.ErrInvalidRole, principal)
		}
		return nil
	})
}

// RevokeUserRole: see domain.RoleGrantStore.
func (s *Store) RevokeUserRole(ctx context.Context, principal, roleID string) error {
	return s.revokeRole(ctx, "user_roles", "principal", principal, roleID)
}

// ListUserRoles: see domain.RoleGrantStore.
func (s *Store) ListUserRoles(ctx context.Context, principal string) ([]*domain.Role, error) {
	return s.listGrantedRoles(ctx, "user_roles", "principal", principal)
}

// GrantTeamRole: see domain.RoleGrantStore.
func (s *Store) GrantTeamRole(ctx context.Context, teamID, roleID string, by domain.Actor) error {
	return s.grantRole(ctx, "team_roles", "team_id", teamID, roleID, by, func(tx *sql.Tx) error {
		return requireLiveTeam(ctx, tx, teamID)
	})
}

// RevokeTeamRole: see domain.RoleGrantStore.
func (s *Store) RevokeTeamRole(ctx context.Context, teamID, roleID string) error {
	return s.revokeRole(ctx, "team_roles", "team_id", teamID, roleID)
}

// ListTeamRoles: see domain.RoleGrantStore.
func (s *Store) ListTeamRoles(ctx context.Context, teamID string) ([]*domain.Role, error) {
	if err := requireLiveTeam(ctx, s.db, teamID); err != nil {
		return nil, err
	}
	return s.listGrantedRoles(ctx, "team_roles", "team_id", teamID)
}
