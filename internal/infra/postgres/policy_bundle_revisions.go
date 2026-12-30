// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores; only
// the dialect hooks in policy_dialect.go differ.
//
// Every bundle write saves an immutable revision: the canonical JSON
// snapshot of all bundles and assignments after the write, its SHA-256, the
// author and the time (wi_3a1969c3).

// bundlesRecord is what a bundle write records on the revision it saves.
type bundlesRecord struct {
	author         string
	note           string
	rolledBackFrom *int64
	// base, when non-zero, must be the current revision or the write
	// fails with a *domain.RevisionConflictError.
	base int64
}

// guardRecord is the record of a write under guard.
func guardRecord(guard domain.BundleGuard) bundlesRecord {
	return bundlesRecord{author: guard.Author, base: guard.BaseRevision}
}

// bundlesQueryer is satisfied by *sql.DB and *sql.Tx.
type bundlesQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *Store) withBundlesTx(ctx context.Context, rec bundlesRecord, fn func(tx *sql.Tx) error) (int64, error) {
	r, err := s.withBundlesTxRev(ctx, rec, func(tx *sql.Tx, _ int64) error { return fn(tx) })
	return r.Revision, err
}

// withBundlesTxRev runs fn in a transaction that holds the bundles meta row
// for its whole length, so bundle writes are serialized and each saved
// snapshot is exactly the result of its write. fn gets the revision before
// the write.
func (s *Store) withBundlesTxRev(ctx context.Context, rec bundlesRecord, fn func(tx *sql.Tx, current int64) error) (domain.BundlesRevision, error) {
	var out domain.BundlesRevision
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return out, fmt.Errorf("begin bundles tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	var current int64
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM policy_bundles_meta WHERE id = 1"+policyForUpdate).Scan(&current); err != nil {
		return out, fmt.Errorf("lock bundles revision: %w", err)
	}
	if rec.base > 0 && rec.base != current {
		return out, &domain.RevisionConflictError{Base: rec.base, Current: current}
	}
	// Revisions saved before revision history existed (or the empty
	// starting state) get a baseline snapshot, so the first write can be
	// rolled back too.
	if err := saveBundlesBaseline(ctx, tx, current); err != nil {
		return out, err
	}
	if err := fn(tx, current); err != nil {
		return out, err
	}
	now := time.Now().UTC()
	var rev int64
	if err := tx.QueryRowContext(ctx,
		policySQL("UPDATE policy_bundles_meta SET revision = revision + 1, updated_at = ? WHERE id = 1 RETURNING revision"),
		policyTS(now)).Scan(&rev); err != nil {
		return out, fmt.Errorf("bump bundles revision: %w", err)
	}
	out, err = saveBundlesRevision(ctx, tx, rev, rec, now)
	if err != nil {
		return out, err
	}
	if err := s.commitInvalidating(ctx, tx, end, policyInvalidation()); err != nil {
		return out, fmt.Errorf("commit bundles tx: %w", err)
	}
	return out, nil
}

func saveBundlesBaseline(ctx context.Context, tx *sql.Tx, current int64) error {
	var n int
	if err := tx.QueryRowContext(ctx,
		policySQL("SELECT COUNT(*) FROM policy_bundle_revisions WHERE revision = ?"), current).Scan(&n); err != nil {
		return fmt.Errorf("find bundles revision: %w", err)
	}
	if n > 0 {
		return nil
	}
	_, err := saveBundlesRevision(ctx, tx, current, bundlesRecord{note: "baseline"}, time.Now().UTC())
	return err
}

func saveBundlesRevision(ctx context.Context, tx *sql.Tx, rev int64, rec bundlesRecord, now time.Time) (domain.BundlesRevision, error) {
	out := domain.BundlesRevision{Revision: rev, CreatedBy: rec.author, Note: rec.note, CreatedAt: now, RolledBackFrom: rec.rolledBackFrom}
	snap, err := loadBundlesSnapshot(ctx, tx)
	if err != nil {
		return out, err
	}
	raw, err := encodeBundlesSnapshot(snap)
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(raw)
	out.Sha256 = hex.EncodeToString(sum[:])
	var from sql.NullInt64
	if rec.rolledBackFrom != nil {
		from = sql.NullInt64{Int64: *rec.rolledBackFrom, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, policySQL(
		"INSERT INTO policy_bundle_revisions (revision, sha256, snapshot_json, created_by, note, rolled_back_from, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)"),
		rev, out.Sha256, string(raw), rec.author, rec.note, from, policyTS(now)); err != nil {
		return out, fmt.Errorf("save bundles revision: %w", err)
	}
	return out, nil
}

// --- snapshots ---

func loadBundlesSnapshot(ctx context.Context, q bundlesQueryer) (*domain.BundlesSnapshot, error) {
	snap := &domain.BundlesSnapshot{Bundles: []domain.PolicyBundle{}, Assignments: []domain.BundleAssignment{}}
	rows, err := q.QueryContext(ctx, "SELECT "+policyBundleCols+" FROM policy_bundles ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("snapshot policy bundles: %w", err)
	}
	for rows.Next() {
		b, err := scanPolicyBundle(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan policy bundle: %w", err)
		}
		snap.Bundles = append(snap.Bundles, *b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("snapshot policy bundles: %w", err)
	}
	rows, err = q.QueryContext(ctx, "SELECT "+bundleAssignmentCols+" FROM policy_bundle_assignments ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("snapshot bundle assignments: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanBundleAssignment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan bundle assignment: %w", err)
		}
		snap.Assignments = append(snap.Assignments, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("snapshot bundle assignments: %w", err)
	}
	return snap, nil
}

type snapshotBundleJSON struct {
	Name        string               `json:"name"`
	Label       string               `json:"label"`
	Description string               `json:"description"`
	Grants      []domain.BundleGrant `json:"grants"`
}

type snapshotAssignmentJSON struct {
	ID          string            `json:"id"`
	Bundle      string            `json:"bundle"`
	Target      string            `json:"target"`
	Scope       map[string]string `json:"scope"`
	Description string            `json:"description"`
}

type snapshotJSON struct {
	Bundles     []snapshotBundleJSON     `json:"bundles"`
	Assignments []snapshotAssignmentJSON `json:"assignments"`
}

func snapshotBundle(b *domain.PolicyBundle) snapshotBundleJSON {
	grants := make([]domain.BundleGrant, len(b.Grants))
	for i, g := range b.Grants {
		grants[i] = domain.BundleGrant{Permission: g.Permission}
		if len(g.Scope) > 0 {
			grants[i].Scope = maps.Clone(g.Scope)
		}
	}
	return snapshotBundleJSON{Name: b.Name, Label: b.Label, Description: b.Description, Grants: grants}
}

func snapshotAssignment(a *domain.BundleAssignment) snapshotAssignmentJSON {
	scope := maps.Clone(a.Scope)
	if scope == nil {
		scope = map[string]string{}
	}
	return snapshotAssignmentJSON{ID: a.ID, Bundle: a.Bundle, Target: a.Target, Scope: scope, Description: a.Description}
}

// encodeBundlesSnapshot returns the canonical JSON of snap: bundles by
// name, assignments by ID, map keys sorted, no timestamps.
func encodeBundlesSnapshot(snap *domain.BundlesSnapshot) ([]byte, error) {
	doc := snapshotJSON{
		Bundles:     make([]snapshotBundleJSON, len(snap.Bundles)),
		Assignments: make([]snapshotAssignmentJSON, len(snap.Assignments)),
	}
	for i := range snap.Bundles {
		doc.Bundles[i] = snapshotBundle(&snap.Bundles[i])
	}
	for i := range snap.Assignments {
		doc.Assignments[i] = snapshotAssignment(&snap.Assignments[i])
	}
	slices.SortFunc(doc.Bundles, func(x, y snapshotBundleJSON) int { return strings.Compare(x.Name, y.Name) })
	slices.SortFunc(doc.Assignments, func(x, y snapshotAssignmentJSON) int { return strings.Compare(x.ID, y.ID) })
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode bundles snapshot: %w", err)
	}
	return raw, nil
}

func decodeBundlesSnapshot(raw string) (*domain.BundlesSnapshot, error) {
	var doc snapshotJSON
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("decode bundles snapshot: %w", err)
	}
	snap := &domain.BundlesSnapshot{
		Bundles:     make([]domain.PolicyBundle, len(doc.Bundles)),
		Assignments: make([]domain.BundleAssignment, len(doc.Assignments)),
	}
	for i, b := range doc.Bundles {
		if b.Grants == nil {
			b.Grants = []domain.BundleGrant{}
		}
		snap.Bundles[i] = domain.PolicyBundle{Name: b.Name, Label: b.Label, Description: b.Description, Grants: b.Grants}
	}
	for i, a := range doc.Assignments {
		if a.Scope == nil {
			a.Scope = map[string]string{}
		}
		snap.Assignments[i] = domain.BundleAssignment{ID: a.ID, Bundle: a.Bundle, Target: a.Target, Scope: a.Scope, Description: a.Description}
	}
	return snap, nil
}

func sameJSON(x, y any) bool {
	a, errA := json.Marshal(x)
	b, errB := json.Marshal(y)
	return errA == nil && errB == nil && bytes.Equal(a, b)
}

// --- reads ---

const bundlesRevisionCols = "revision, sha256, created_by, note, rolled_back_from, created_at"

func scanBundlesRevision(row interface{ Scan(dest ...any) error }, extra ...any) (*domain.BundlesRevision, error) {
	var r domain.BundlesRevision
	var from sql.NullInt64
	dest := append([]any{&r.Revision, &r.Sha256, &r.CreatedBy, &r.Note, &from, tsScan{&r.CreatedAt}}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if from.Valid {
		r.RolledBackFrom = &from.Int64
	}
	return &r, nil
}

func (s *Store) ListBundlesRevisions(ctx context.Context, before int64, limit int) ([]domain.BundlesRevision, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, policySQL(
		"SELECT "+bundlesRevisionCols+" FROM policy_bundle_revisions WHERE revision < ? ORDER BY revision DESC LIMIT ?"),
		before, limit)
	if err != nil {
		return nil, fmt.Errorf("list bundles revisions: %w", err)
	}
	defer rows.Close()
	out := []domain.BundlesRevision{}
	for rows.Next() {
		r, err := scanBundlesRevision(rows)
		if err != nil {
			return nil, fmt.Errorf("scan bundles revision: %w", err)
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func getBundlesRevisionSnapshot(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, revision int64) (*domain.BundlesRevision, *domain.BundlesSnapshot, error) {
	var raw string
	r, err := scanBundlesRevision(q.QueryRowContext(ctx, policySQL(
		"SELECT "+bundlesRevisionCols+", snapshot_json FROM policy_bundle_revisions WHERE revision = ?"), revision), &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("%w: bundles revision %d", domain.ErrNotFound, revision)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("get bundles revision: %w", err)
	}
	snap, err := decodeBundlesSnapshot(raw)
	if err != nil {
		return nil, nil, err
	}
	return r, snap, nil
}

func (s *Store) GetBundlesRevisionSnapshot(ctx context.Context, revision int64) (*domain.BundlesRevision, *domain.BundlesSnapshot, error) {
	return getBundlesRevisionSnapshot(ctx, s.db, revision)
}

// --- rollback ---

func (s *Store) RollbackBundles(ctx context.Context, revision, baseRevision int64, note string, validate func(*domain.BundlesSnapshot) error, guard domain.BundleGuard) (*domain.BundlesRevision, error) {
	from := revision
	rec := guardRecord(guard)
	rec.note, rec.rolledBackFrom = note, &from
	if baseRevision > 0 {
		rec.base = baseRevision
	}
	out, err := s.withBundlesTxRev(ctx, rec, func(tx *sql.Tx, _ int64) error {
		_, target, err := getBundlesRevisionSnapshot(ctx, tx, revision)
		if err != nil {
			return err
		}
		if validate != nil {
			if err := validate(target); err != nil {
				return err
			}
		}
		cur, err := loadBundlesSnapshot(ctx, tx)
		if err != nil {
			return err
		}
		return applyBundlesSnapshot(ctx, tx, cur, target, guard)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// applyBundlesSnapshot turns cur into target, checking the guard for every
// bundle or assignment it changes. Unchanged rows keep their timestamps.
func applyBundlesSnapshot(ctx context.Context, tx *sql.Tx, cur, target *domain.BundlesSnapshot, guard domain.BundleGuard) error {
	curB := map[string]*domain.PolicyBundle{}
	for i := range cur.Bundles {
		curB[cur.Bundles[i].Name] = &cur.Bundles[i]
	}
	tgtB := map[string]*domain.PolicyBundle{}
	for i := range target.Bundles {
		tgtB[target.Bundles[i].Name] = &target.Bundles[i]
	}
	curA := map[string]*domain.BundleAssignment{}
	for i := range cur.Assignments {
		curA[cur.Assignments[i].ID] = &cur.Assignments[i]
	}
	tgtA := map[string]*domain.BundleAssignment{}
	for i := range target.Assignments {
		tgtA[target.Assignments[i].ID] = &target.Assignments[i]
	}
	privileged := func(m map[string]*domain.PolicyBundle, name string) bool {
		b, ok := m[name]
		return ok && guard.IsPrivileged(b.Grants)
	}

	// Check every change before writing anything.
	for _, name := range slices.Sorted(maps.Keys(unionKeys(curB, tgtB))) {
		c, t := curB[name], tgtB[name]
		if c != nil && t != nil && sameJSON(snapshotBundle(c), snapshotBundle(t)) {
			continue
		}
		if !guard.AllowPrivileged && (privileged(curB, name) || privileged(tgtB, name)) {
			return fmt.Errorf("%w: the rollback changes privileged bundle %q", domain.ErrPrivilegedBundle, name)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(unionKeys(curA, tgtA))) {
		c, t := curA[id], tgtA[id]
		if t != nil {
			if _, ok := tgtB[t.Bundle]; !ok {
				return fmt.Errorf("%w: assignment %q names bundle %q, which the revision doesn't have", domain.ErrNotFound, id, t.Bundle)
			}
			if !domain.IsUnscoped(t.Scope) && guard.IsUnscopedOnly(tgtB[t.Bundle].Grants) {
				return fmt.Errorf("%w: privileged bundle %q has scoped assignment %q", domain.ErrPrivilegedScoped, t.Bundle, id)
			}
		}
		if c != nil && t != nil && sameJSON(snapshotAssignment(c), snapshotAssignment(t)) {
			continue
		}
		if guard.AllowPrivileged {
			continue
		}
		for _, a := range []*domain.BundleAssignment{c, t} {
			if a == nil {
				continue
			}
			if err := guard.CheckTarget(a.Target); err != nil {
				return err
			}
		}
		if (c != nil && privileged(curB, c.Bundle)) || (t != nil && privileged(tgtB, t.Bundle)) {
			return fmt.Errorf("%w: the rollback changes assignment %q of a privileged bundle", domain.ErrPrivilegedBundle, id)
		}
	}

	now := policyTS(time.Now().UTC())
	// Assignments go before the bundles they leave and after the bundles
	// they need.
	for _, a := range cur.Assignments {
		if _, keep := tgtA[a.ID]; !keep {
			if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_bundle_assignments WHERE id = ?"), a.ID); err != nil {
				return fmt.Errorf("rollback: delete bundle assignment: %w", err)
			}
		}
	}
	for _, t := range target.Bundles {
		grants, err := encodeBundleGrants(t.Grants)
		if err != nil {
			return err
		}
		c := curB[t.Name]
		switch {
		case c == nil:
			if _, err := tx.ExecContext(ctx,
				policySQL("INSERT INTO policy_bundles ("+policyBundleCols+") VALUES (?, ?, ?, ?, ?, ?)"),
				t.Name, t.Label, t.Description, grants, now, now); err != nil {
				return fmt.Errorf("rollback: create policy bundle: %w", err)
			}
		case !sameJSON(snapshotBundle(c), snapshotBundle(&t)):
			if _, err := tx.ExecContext(ctx,
				policySQL("UPDATE policy_bundles SET label = ?, description = ?, grants_json = ?, updated_at = ? WHERE name = ?"),
				t.Label, t.Description, grants, now, t.Name); err != nil {
				return fmt.Errorf("rollback: update policy bundle: %w", err)
			}
		}
	}
	for _, t := range target.Assignments {
		scope, err := encodeScope(t.Scope)
		if err != nil {
			return err
		}
		c := curA[t.ID]
		switch {
		case c == nil:
			if _, err := tx.ExecContext(ctx,
				policySQL("INSERT INTO policy_bundle_assignments ("+bundleAssignmentCols+") VALUES (?, ?, ?, ?, ?, ?, ?)"),
				t.ID, t.Bundle, t.Target, scope, t.Description, now, now); err != nil {
				return fmt.Errorf("rollback: create bundle assignment: %w", err)
			}
		case !sameJSON(snapshotAssignment(c), snapshotAssignment(&t)):
			if _, err := tx.ExecContext(ctx,
				policySQL("UPDATE policy_bundle_assignments SET bundle = ?, target = ?, scope_json = ?, description = ?, updated_at = ? WHERE id = ?"),
				t.Bundle, t.Target, scope, t.Description, now, t.ID); err != nil {
				return fmt.Errorf("rollback: update bundle assignment: %w", err)
			}
		}
	}
	for _, b := range cur.Bundles {
		if _, keep := tgtB[b.Name]; !keep {
			if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM policy_bundles WHERE name = ?"), b.Name); err != nil {
				return fmt.Errorf("rollback: delete policy bundle: %w", err)
			}
		}
	}
	return nil
}

func unionKeys[V any](a, b map[string]V) map[string]struct{} {
	out := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		out[k] = struct{}{}
	}
	for k := range b {
		out[k] = struct{}{}
	}
	return out
}
