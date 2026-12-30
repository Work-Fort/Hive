// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores; only
// the dialect hooks in policy_dialect.go differ.

type policyQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// tsScan scans TEXT (RFC 3339) or native timestamp columns into a time.Time.
type tsScan struct{ dst *time.Time }

func (s tsScan) Scan(v any) error {
	switch x := v.(type) {
	case time.Time:
		*s.dst = x.UTC()
		return nil
	case string:
		t, err := parseTimeString(x)
		if err != nil {
			return err
		}
		*s.dst = t
		return nil
	case []byte:
		t, err := parseTimeString(string(x))
		if err != nil {
			return err
		}
		*s.dst = t
		return nil
	case nil:
		*s.dst = time.Time{}
		return nil
	default:
		return fmt.Errorf("unsupported timestamp type %T", v)
	}
}

// boolScan scans INTEGER (0/1) or BOOLEAN columns into a bool.
type boolScan struct{ dst *bool }

func (s boolScan) Scan(v any) error {
	switch x := v.(type) {
	case bool:
		*s.dst = x
	case int64:
		*s.dst = x != 0
	case nil:
		*s.dst = false
	default:
		return fmt.Errorf("unsupported bool type %T", v)
	}
	return nil
}

func (s *Store) withPolicyTx(ctx context.Context, fn func(tx *sql.Tx) error) (int64, error) {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin policy tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		return 0, err
	}
	var rev int64
	if err := tx.QueryRowContext(ctx,
		policySQL("UPDATE policy_meta SET revision = revision + 1, updated_at = ? WHERE id = 1 RETURNING revision"),
		policyTS(time.Now().UTC())).Scan(&rev); err != nil {
		return 0, fmt.Errorf("bump policy revision: %w", err)
	}
	if err := s.commitInvalidating(ctx, tx, end, policyInvalidation()); err != nil {
		return 0, fmt.Errorf("commit policy tx: %w", err)
	}
	return rev, nil
}

func (s *Store) GetPolicyRevision(ctx context.Context) (int64, error) {
	var rev int64
	if err := s.db.QueryRowContext(ctx, "SELECT revision FROM policy_meta WHERE id = 1").Scan(&rev); err != nil {
		return 0, fmt.Errorf("get policy revision: %w", err)
	}
	return rev, nil
}

func (s *Store) GetPolicySnapshot(ctx context.Context) (*domain.PolicySnapshot, error) {
	tx, end, err := s.begin(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, fmt.Errorf("begin policy snapshot tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	snap := &domain.PolicySnapshot{}
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM policy_meta WHERE id = 1").Scan(&snap.Revision); err != nil {
		return nil, fmt.Errorf("get policy revision: %w", err)
	}
	if snap.Groups, err = listPolicyGroups(ctx, tx); err != nil {
		return nil, err
	}
	if snap.Rules, err = listPolicyRules(ctx, tx); err != nil {
		return nil, err
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("commit policy snapshot tx: %w", err)
	}
	return snap, nil
}

// --- groups ---

func listPolicyGroups(ctx context.Context, q policyQuerier) ([]domain.PolicyGroup, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT name, description, protected, created_at, updated_at FROM policy_groups ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list policy groups: %w", err)
	}
	groups := []domain.PolicyGroup{}
	idx := map[string]int{}
	for rows.Next() {
		var g domain.PolicyGroup
		if err := rows.Scan(&g.Name, &g.Description, boolScan{&g.Protected}, tsScan{&g.CreatedAt}, tsScan{&g.UpdatedAt}); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan policy group: %w", err)
		}
		g.Members = []string{}
		idx[g.Name] = len(groups)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	mrows, err := q.QueryContext(ctx,
		"SELECT group_name, principal FROM policy_group_members ORDER BY group_name, principal")
	if err != nil {
		return nil, fmt.Errorf("list policy group members: %w", err)
	}
	defer mrows.Close()
	for mrows.Next() {
		var gName, principal string
		if err := mrows.Scan(&gName, &principal); err != nil {
			return nil, fmt.Errorf("scan policy group member: %w", err)
		}
		if i, ok := idx[gName]; ok {
			groups[i].Members = append(groups[i].Members, principal)
		}
	}
	return groups, mrows.Err()
}

func getPolicyGroup(ctx context.Context, q policyQuerier, name string) (*domain.PolicyGroup, error) {
	var g domain.PolicyGroup
	err := q.QueryRowContext(ctx,
		policySQL("SELECT name, description, protected, created_at, updated_at FROM policy_groups WHERE name = ?"), name).
		Scan(&g.Name, &g.Description, boolScan{&g.Protected}, tsScan{&g.CreatedAt}, tsScan{&g.UpdatedAt})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: policy group %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("get policy group: %w", err)
	}
	rows, err := q.QueryContext(ctx,
		policySQL("SELECT principal FROM policy_group_members WHERE group_name = ? ORDER BY principal"), name)
	if err != nil {
		return nil, fmt.Errorf("list policy group members: %w", err)
	}
	defer rows.Close()
	g.Members = []string{}
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, fmt.Errorf("scan policy group member: %w", err)
		}
		g.Members = append(g.Members, m)
	}
	return &g, rows.Err()
}

func (s *Store) ListPolicyGroups(ctx context.Context) ([]domain.PolicyGroup, error) {
	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snap.Groups, nil
}

func (s *Store) GetPolicyGroup(ctx context.Context, name string) (*domain.PolicyGroup, error) {
	return getPolicyGroup(ctx, s.db, name)
}

func insertPolicyGroup(ctx context.Context, q policyQuerier, g *domain.PolicyGroup) error {
	now := time.Now().UTC()
	if g.CreatedAt.IsZero() {
		g.CreatedAt = now
	}
	if g.UpdatedAt.IsZero() {
		g.UpdatedAt = now
	}
	_, err := q.ExecContext(ctx,
		policySQL("INSERT INTO policy_groups (name, description, protected, created_at, updated_at) VALUES (?, ?, ?, ?, ?)"),
		g.Name, g.Description, policyBool(g.Protected), policyTS(g.CreatedAt), policyTS(g.UpdatedAt))
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: policy group %q", domain.ErrAlreadyExists, g.Name)
		}
		return fmt.Errorf("insert policy group: %w", err)
	}
	members := dedupeSorted(g.Members)
	for _, m := range members {
		if _, err := q.ExecContext(ctx,
			policySQL("INSERT INTO policy_group_members (group_name, principal, created_at) VALUES (?, ?, ?)"),
			g.Name, m, policyTS(now)); err != nil {
			return fmt.Errorf("insert policy group member: %w", err)
		}
	}
	g.Members = members
	return nil
}

func (s *Store) CreatePolicyGroup(ctx context.Context, g *domain.PolicyGroup) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error { return insertPolicyGroup(ctx, tx, g) })
	return err
}

func (s *Store) UpdatePolicyGroup(ctx context.Context, g *domain.PolicyGroup) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error {
		g.UpdatedAt = time.Now().UTC()
		res, err := tx.ExecContext(ctx,
			policySQL("UPDATE policy_groups SET description = ?, protected = ?, updated_at = ? WHERE name = ?"),
			g.Description, policyBool(g.Protected), policyTS(g.UpdatedAt), g.Name)
		if err != nil {
			return fmt.Errorf("update policy group: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: policy group %q", domain.ErrNotFound, g.Name)
		}
		return nil
	})
	return err
}

func (s *Store) DeletePolicyGroup(ctx context.Context, name string) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error {
		// Delete members explicitly so behaviour does not depend on FK pragmas.
		if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_group_members WHERE group_name = ?"), name); err != nil {
			return fmt.Errorf("delete policy group members: %w", err)
		}
		res, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_groups WHERE name = ?"), name)
		if err != nil {
			return fmt.Errorf("delete policy group: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: policy group %q", domain.ErrNotFound, name)
		}
		return nil
	})
	return err
}

func (s *Store) AddPolicyGroupMember(ctx context.Context, group, principal string) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, policySQL("SELECT 1 FROM policy_groups WHERE name = ?"), group).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: policy group %q", domain.ErrNotFound, group)
		}
		if err != nil {
			return fmt.Errorf("lookup policy group: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO policy_group_members (group_name, principal, created_at) VALUES (?, ?, ?) ON CONFLICT (group_name, principal) DO NOTHING"),
			group, principal, policyTS(time.Now().UTC())); err != nil {
			return fmt.Errorf("add policy group member: %w", err)
		}
		return nil
	})
	return err
}

func (s *Store) RemovePolicyGroupMember(ctx context.Context, group, principal string) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			policySQL("DELETE FROM policy_group_members WHERE group_name = ? AND principal = ?"), group, principal)
		if err != nil {
			return fmt.Errorf("remove policy group member: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: member %q of policy group %q", domain.ErrNotFound, principal, group)
		}
		return nil
	})
	return err
}

// --- rules ---

const policyRuleCols = "id, team, principals_json, capabilities_json, description, created_at, updated_at"

func scanPolicyRule(row interface{ Scan(dest ...any) error }) (*domain.PolicyRule, error) {
	var r domain.PolicyRule
	var principalsJSON, capsJSON string
	if err := row.Scan(&r.ID, &r.Team, &principalsJSON, &capsJSON, &r.Description, tsScan{&r.CreatedAt}, tsScan{&r.UpdatedAt}); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(principalsJSON), &r.Principals); err != nil {
		return nil, fmt.Errorf("decode rule principals: %w", err)
	}
	if err := json.Unmarshal([]byte(capsJSON), &r.Capabilities); err != nil {
		return nil, fmt.Errorf("decode rule capabilities: %w", err)
	}
	if r.Principals == nil {
		r.Principals = []string{}
	}
	if r.Capabilities == nil {
		r.Capabilities = []string{}
	}
	return &r, nil
}

func listPolicyRules(ctx context.Context, q policyQuerier) ([]domain.PolicyRule, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+policyRuleCols+" FROM policy_rules ORDER BY created_at, id")
	if err != nil {
		return nil, fmt.Errorf("list policy rules: %w", err)
	}
	defer rows.Close()
	out := []domain.PolicyRule{}
	for rows.Next() {
		r, err := scanPolicyRule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan policy rule: %w", err)
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *Store) ListPolicyRules(ctx context.Context) ([]domain.PolicyRule, error) {
	return listPolicyRules(ctx, s.db)
}

func (s *Store) GetPolicyRule(ctx context.Context, id string) (*domain.PolicyRule, error) {
	r, err := scanPolicyRule(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+policyRuleCols+" FROM policy_rules WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: policy rule %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get policy rule: %w", err)
	}
	return r, nil
}

func encodeRuleLists(r *domain.PolicyRule) (string, string, error) {
	if r.Principals == nil {
		r.Principals = []string{}
	}
	if r.Capabilities == nil {
		r.Capabilities = []string{}
	}
	p, err := json.Marshal(r.Principals)
	if err != nil {
		return "", "", err
	}
	c, err := json.Marshal(r.Capabilities)
	if err != nil {
		return "", "", err
	}
	return string(p), string(c), nil
}

func insertPolicyRule(ctx context.Context, q policyQuerier, r *domain.PolicyRule) error {
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}
	p, c, err := encodeRuleLists(r)
	if err != nil {
		return fmt.Errorf("encode policy rule: %w", err)
	}
	if _, err := q.ExecContext(ctx,
		policySQL("INSERT INTO policy_rules ("+policyRuleCols+") VALUES (?, ?, ?, ?, ?, ?, ?)"),
		r.ID, r.Team, p, c, r.Description, policyTS(r.CreatedAt), policyTS(r.UpdatedAt)); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: policy rule %q", domain.ErrAlreadyExists, r.ID)
		}
		return fmt.Errorf("insert policy rule: %w", err)
	}
	return nil
}

func (s *Store) CreatePolicyRule(ctx context.Context, r *domain.PolicyRule) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error { return insertPolicyRule(ctx, tx, r) })
	return err
}

func updatePolicyRule(ctx context.Context, q policyQuerier, r *domain.PolicyRule) error {
	r.UpdatedAt = time.Now().UTC()
	p, c, err := encodeRuleLists(r)
	if err != nil {
		return fmt.Errorf("encode policy rule: %w", err)
	}
	res, err := q.ExecContext(ctx,
		policySQL("UPDATE policy_rules SET team = ?, principals_json = ?, capabilities_json = ?, description = ?, updated_at = ? WHERE id = ?"),
		r.Team, p, c, r.Description, policyTS(r.UpdatedAt), r.ID)
	if err != nil {
		return fmt.Errorf("update policy rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: policy rule %q", domain.ErrNotFound, r.ID)
	}
	return nil
}

func (s *Store) UpdatePolicyRule(ctx context.Context, r *domain.PolicyRule) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error { return updatePolicyRule(ctx, tx, r) })
	return err
}

func (s *Store) DeletePolicyRule(ctx context.Context, id string) error {
	_, err := s.withPolicyTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_rules WHERE id = ?"), id)
		if err != nil {
			return fmt.Errorf("delete policy rule: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: policy rule %q", domain.ErrNotFound, id)
		}
		return nil
	})
	return err
}

func (s *Store) ReplacePolicy(ctx context.Context, snap *domain.PolicySnapshot) (int64, error) {
	if snap == nil {
		return 0, fmt.Errorf("replace policy: nil snapshot")
	}
	return s.withPolicyTx(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			"DELETE FROM policy_group_members",
			"DELETE FROM policy_groups",
			"DELETE FROM policy_rules",
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("clear policy: %w", err)
			}
		}
		for i := range snap.Groups {
			if err := insertPolicyGroup(ctx, tx, &snap.Groups[i]); err != nil {
				return err
			}
		}
		for i := range snap.Rules {
			if err := insertPolicyRule(ctx, tx, &snap.Rules[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func dedupeSorted(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok || s == "" {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
