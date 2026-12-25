// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores; only
// the dialect hooks in policy_dialect.go differ.

func (s *Store) GetBundlesRevision(ctx context.Context) (int64, error) {
	var rev int64
	if err := s.db.QueryRowContext(ctx, "SELECT revision FROM policy_bundles_meta WHERE id = 1").Scan(&rev); err != nil {
		return 0, fmt.Errorf("get bundles revision: %w", err)
	}
	return rev, nil
}

// --- bundles ---

const policyBundleCols = "name, label, description, grants_json, created_at, updated_at"

func scanPolicyBundle(row interface{ Scan(dest ...any) error }) (*domain.PolicyBundle, error) {
	var b domain.PolicyBundle
	var grantsJSON string
	if err := row.Scan(&b.Name, &b.Label, &b.Description, &grantsJSON, tsScan{&b.CreatedAt}, tsScan{&b.UpdatedAt}); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(grantsJSON), &b.Grants); err != nil {
		return nil, fmt.Errorf("decode bundle grants: %w", err)
	}
	if b.Grants == nil {
		b.Grants = []domain.BundleGrant{}
	}
	return &b, nil
}

func encodeBundleGrants(grants []domain.BundleGrant) (string, error) {
	if grants == nil {
		grants = []domain.BundleGrant{}
	}
	raw, err := json.Marshal(grants)
	if err != nil {
		return "", fmt.Errorf("encode bundle grants: %w", err)
	}
	return string(raw), nil
}

func (s *Store) ListPolicyBundles(ctx context.Context) ([]domain.PolicyBundle, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+policyBundleCols+" FROM policy_bundles ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list policy bundles: %w", err)
	}
	defer rows.Close()
	out := []domain.PolicyBundle{}
	for rows.Next() {
		b, err := scanPolicyBundle(rows)
		if err != nil {
			return nil, fmt.Errorf("scan policy bundle: %w", err)
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

func (s *Store) GetPolicyBundle(ctx context.Context, name string) (*domain.PolicyBundle, error) {
	b, err := scanPolicyBundle(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+policyBundleCols+" FROM policy_bundles WHERE name = ?"), name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: policy bundle %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("get policy bundle: %w", err)
	}
	return b, nil
}

func (s *Store) CreatePolicyBundle(ctx context.Context, b *domain.PolicyBundle, guard domain.BundleGuard) (int64, error) {
	grants, err := encodeBundleGrants(b.Grants)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	rev, err := s.withBundlesTx(ctx, guardRecord(guard), func(tx *sql.Tx) error {
		if !guard.AllowPrivileged && guard.IsPrivileged(b.Grants) {
			return fmt.Errorf("%w: bundle %q would be privileged", domain.ErrPrivilegedBundle, b.Name)
		}
		_, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO policy_bundles ("+policyBundleCols+") VALUES (?, ?, ?, ?, ?, ?)"),
			b.Name, b.Label, b.Description, grants, policyTS(now), policyTS(now))
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: policy bundle %q", domain.ErrAlreadyExists, b.Name)
		}
		if err != nil {
			return fmt.Errorf("create policy bundle: %w", err)
		}
		return nil
	})
	if err == nil {
		b.CreatedAt, b.UpdatedAt = now, now
	}
	return rev, err
}

func (s *Store) UpdatePolicyBundle(ctx context.Context, b *domain.PolicyBundle, guard domain.BundleGuard) (int64, error) {
	grants, err := encodeBundleGrants(b.Grants)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	var createdAt time.Time
	rev, err := s.withBundlesTx(ctx, guardRecord(guard), func(tx *sql.Tx) error {
		// Locking the bundle row orders this update against assignment
		// writes of the bundle, which lock it too.
		cur, err := lockPolicyBundle(ctx, tx, b.Name, policyForUpdate)
		if err != nil {
			return err
		}
		privileged := guard.IsPrivileged(b.Grants)
		if !guard.AllowPrivileged && (privileged || guard.IsPrivileged(cur.Grants)) {
			return fmt.Errorf("%w: bundle %q is or would become privileged", domain.ErrPrivilegedBundle, b.Name)
		}
		if err := checkBundleTargets(ctx, tx, b.Name, guard); err != nil {
			return err
		}
		if guard.IsUnscopedOnly(b.Grants) {
			id, err := firstScopedAssignment(ctx, tx, b.Name)
			if err != nil {
				return err
			}
			if id != "" {
				return fmt.Errorf("%w: the bundle would become privileged but assignment %q has a scope", domain.ErrPrivilegedScoped, id)
			}
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE policy_bundles SET label = ?, description = ?, grants_json = ?, updated_at = ? WHERE name = ?"),
			b.Label, b.Description, grants, policyTS(now), b.Name); err != nil {
			return fmt.Errorf("update policy bundle: %w", err)
		}
		createdAt = cur.CreatedAt
		return nil
	})
	if err == nil {
		b.CreatedAt, b.UpdatedAt = createdAt, now
	}
	return rev, err
}

func (s *Store) DeletePolicyBundle(ctx context.Context, name string, guard domain.BundleGuard) (int64, error) {
	return s.withBundlesTx(ctx, guardRecord(guard), func(tx *sql.Tx) error {
		cur, err := lockPolicyBundle(ctx, tx, name, policyForUpdate)
		if err != nil {
			return err
		}
		if !guard.AllowPrivileged && guard.IsPrivileged(cur.Grants) {
			return fmt.Errorf("%w: bundle %q is privileged", domain.ErrPrivilegedBundle, name)
		}
		var n int
		if err := tx.QueryRowContext(ctx,
			policySQL("SELECT COUNT(*) FROM policy_bundle_assignments WHERE bundle = ?"), name).Scan(&n); err != nil {
			return fmt.Errorf("count bundle assignments: %w", err)
		}
		if n > 0 {
			return fmt.Errorf("%w: policy bundle %q has %d assignment(s)", domain.ErrHasDependencies, name, n)
		}
		res, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_bundles WHERE name = ?"), name)
		if err != nil {
			return fmt.Errorf("delete policy bundle: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: policy bundle %q", domain.ErrNotFound, name)
		}
		return nil
	})
}

// --- central assignments ---

const bundleAssignmentCols = "id, bundle, target, scope_json, description, created_at, updated_at"

func scanBundleAssignment(row interface{ Scan(dest ...any) error }) (*domain.BundleAssignment, error) {
	var a domain.BundleAssignment
	var scopeJSON string
	if err := row.Scan(&a.ID, &a.Bundle, &a.Target, &scopeJSON, &a.Description, tsScan{&a.CreatedAt}, tsScan{&a.UpdatedAt}); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(scopeJSON), &a.Scope); err != nil {
		return nil, fmt.Errorf("decode assignment scope: %w", err)
	}
	if a.Scope == nil {
		a.Scope = map[string]string{}
	}
	return &a, nil
}

func encodeScope(scope map[string]string) (string, error) {
	if scope == nil {
		scope = map[string]string{}
	}
	raw, err := json.Marshal(scope)
	if err != nil {
		return "", fmt.Errorf("encode assignment scope: %w", err)
	}
	return string(raw), nil
}

// firstScopedAssignment returns the ID of the oldest assignment of bundle
// whose scope is not unscoped under domain.IsUnscoped ({team: "*"} counts as
// unscoped), or "" when there is none.
func firstScopedAssignment(ctx context.Context, tx *sql.Tx, bundle string) (string, error) {
	rows, err := tx.QueryContext(ctx, policySQL(
		"SELECT id, scope_json FROM policy_bundle_assignments WHERE bundle = ? AND scope_json <> '{}' ORDER BY created_at, id"),
		bundle)
	if err != nil {
		return "", fmt.Errorf("find scoped bundle assignments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, scopeJSON string
		if err := rows.Scan(&id, &scopeJSON); err != nil {
			return "", fmt.Errorf("find scoped bundle assignments: %w", err)
		}
		var scope map[string]string
		if err := json.Unmarshal([]byte(scopeJSON), &scope); err != nil {
			return "", fmt.Errorf("decode assignment scope: %w", err)
		}
		if !domain.IsUnscoped(scope) {
			return id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("find scoped bundle assignments: %w", err)
	}
	return "", nil
}

// checkBundleTargets enforces the guard on changing what the assignments of
// bundle give: AllowPrivileged when one of them has a protected target.
func checkBundleTargets(ctx context.Context, tx *sql.Tx, bundle string, guard domain.BundleGuard) error {
	if guard.AllowPrivileged || guard.ProtectedTarget == nil {
		return nil
	}
	rows, err := tx.QueryContext(ctx, policySQL(
		"SELECT DISTINCT target FROM policy_bundle_assignments WHERE bundle = ? ORDER BY target"), bundle)
	if err != nil {
		return fmt.Errorf("list bundle targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			return fmt.Errorf("list bundle targets: %w", err)
		}
		if err := guard.CheckTarget(target); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list bundle targets: %w", err)
	}
	return nil
}

// lockPolicyBundle reads a bundle inside tx and locks its row (lock is
// policyForUpdate or policyForShare; SQLite serializes writes instead).
func lockPolicyBundle(ctx context.Context, tx *sql.Tx, name, lock string) (*domain.PolicyBundle, error) {
	b, err := scanPolicyBundle(tx.QueryRowContext(ctx,
		policySQL("SELECT "+policyBundleCols+" FROM policy_bundles WHERE name = ?"+lock), name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: policy bundle %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup policy bundle: %w", err)
	}
	return b, nil
}

// lockBundleAssignment reads an assignment inside tx and locks its row.
func lockBundleAssignment(ctx context.Context, tx *sql.Tx, id string) (*domain.BundleAssignment, error) {
	a, err := scanBundleAssignment(tx.QueryRowContext(ctx,
		policySQL("SELECT "+bundleAssignmentCols+" FROM policy_bundle_assignments WHERE id = ?"+policyForUpdate), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: bundle assignment %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get bundle assignment: %w", err)
	}
	return a, nil
}

// checkAssignable re-reads the bundle of a in tx, holding a share lock on
// it until the transaction ends, and enforces the guard: AllowPrivileged
// to assign a privileged bundle or to a protected target, and no assignment
// scope for an unscoped-only bundle.
func checkAssignable(ctx context.Context, tx *sql.Tx, a *domain.BundleAssignment, guard domain.BundleGuard) error {
	b, err := lockPolicyBundle(ctx, tx, a.Bundle, policyForShare)
	if err != nil {
		return err
	}
	if err := guard.CheckTarget(a.Target); err != nil {
		return err
	}
	if !guard.AllowPrivileged && guard.IsPrivileged(b.Grants) {
		return fmt.Errorf("%w: bundle %q is privileged", domain.ErrPrivilegedBundle, b.Name)
	}
	if guard.IsUnscopedOnly(b.Grants) && !domain.IsUnscoped(a.Scope) {
		return fmt.Errorf("%w: privileged bundle %q can't be assigned with a scope", domain.ErrPrivilegedScoped, b.Name)
	}
	return nil
}

// checkUnassignable enforces the guard on removing an assignment of
// bundle (deleting it or moving it to another bundle).
func checkUnassignable(ctx context.Context, tx *sql.Tx, bundle string, guard domain.BundleGuard) error {
	if guard.AllowPrivileged {
		return nil
	}
	b, err := lockPolicyBundle(ctx, tx, bundle, policyForShare)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if guard.IsPrivileged(b.Grants) {
		return fmt.Errorf("%w: bundle %q is privileged", domain.ErrPrivilegedBundle, b.Name)
	}
	return nil
}

func (s *Store) ListBundleAssignments(ctx context.Context) ([]domain.BundleAssignment, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+bundleAssignmentCols+" FROM policy_bundle_assignments ORDER BY created_at, id")
	if err != nil {
		return nil, fmt.Errorf("list bundle assignments: %w", err)
	}
	defer rows.Close()
	out := []domain.BundleAssignment{}
	for rows.Next() {
		a, err := scanBundleAssignment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan bundle assignment: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) GetBundleAssignment(ctx context.Context, id string) (*domain.BundleAssignment, error) {
	a, err := scanBundleAssignment(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+bundleAssignmentCols+" FROM policy_bundle_assignments WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: bundle assignment %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get bundle assignment: %w", err)
	}
	return a, nil
}

func (s *Store) CreateBundleAssignment(ctx context.Context, a *domain.BundleAssignment, guard domain.BundleGuard) (int64, error) {
	scope, err := encodeScope(a.Scope)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	rev, err := s.withBundlesTx(ctx, guardRecord(guard), func(tx *sql.Tx) error {
		if err := checkAssignable(ctx, tx, a, guard); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO policy_bundle_assignments ("+bundleAssignmentCols+") VALUES (?, ?, ?, ?, ?, ?, ?)"),
			a.ID, a.Bundle, a.Target, scope, a.Description, policyTS(now), policyTS(now))
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: bundle assignment %q", domain.ErrAlreadyExists, a.ID)
		}
		if err != nil {
			return fmt.Errorf("create bundle assignment: %w", err)
		}
		return nil
	})
	if err == nil {
		a.CreatedAt, a.UpdatedAt = now, now
	}
	return rev, err
}

func (s *Store) UpdateBundleAssignment(ctx context.Context, a *domain.BundleAssignment, guard domain.BundleGuard) (int64, error) {
	scope, err := encodeScope(a.Scope)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	var createdAt time.Time
	rev, err := s.withBundlesTx(ctx, guardRecord(guard), func(tx *sql.Tx) error {
		cur, err := lockBundleAssignment(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if err := guard.CheckTarget(cur.Target); err != nil {
			return err
		}
		if cur.Bundle != a.Bundle {
			// Moving away from a privileged bundle changes who holds it.
			if err := checkUnassignable(ctx, tx, cur.Bundle, guard); err != nil {
				return err
			}
		}
		if err := checkAssignable(ctx, tx, a, guard); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE policy_bundle_assignments SET bundle = ?, target = ?, scope_json = ?, description = ?, updated_at = ? WHERE id = ?"),
			a.Bundle, a.Target, scope, a.Description, policyTS(now), a.ID); err != nil {
			return fmt.Errorf("update bundle assignment: %w", err)
		}
		createdAt = cur.CreatedAt
		return nil
	})
	if err == nil {
		a.CreatedAt, a.UpdatedAt = createdAt, now
	}
	return rev, err
}

func (s *Store) DeleteBundleAssignment(ctx context.Context, id string, guard domain.BundleGuard) (int64, error) {
	return s.withBundlesTx(ctx, guardRecord(guard), func(tx *sql.Tx) error {
		cur, err := lockBundleAssignment(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := guard.CheckTarget(cur.Target); err != nil {
			return err
		}
		if err := checkUnassignable(ctx, tx, cur.Bundle, guard); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_bundle_assignments WHERE id = ?"), id)
		if err != nil {
			return fmt.Errorf("delete bundle assignment: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: bundle assignment %q", domain.ErrNotFound, id)
		}
		return nil
	})
}
