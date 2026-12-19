// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/user_preferences.go.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// userPreferenceAttempts bounds how often a write re-reads after losing a
// race with a concurrent write.
const userPreferenceAttempts = 8

type preferenceQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type storedPreference struct {
	domain.UserPreference
	deleted bool
}

// getStoredPreference returns the row including tombstones, or ErrNotFound.
func getStoredPreference(ctx context.Context, q preferenceQuerier, principal, namespace, lock string) (*storedPreference, error) {
	p := &storedPreference{UserPreference: domain.UserPreference{Principal: principal, Namespace: namespace}}
	var value string
	err := q.QueryRowContext(ctx, profileQ(
		"SELECT value, revision, deleted, updated_at FROM user_preferences WHERE principal = ? AND namespace = ?"+lock),
		principal, namespace).Scan(&value, &p.Revision, boolScan{&p.deleted}, profileTime{&p.UpdatedAt})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: preference namespace %q", domain.ErrNotFound, namespace)
	}
	if err != nil {
		return nil, fmt.Errorf("get user preference: %w", err)
	}
	if p.Value, err = domain.DecodePreferenceObject([]byte(value)); err != nil {
		return nil, fmt.Errorf("preference %q is corrupt", namespace)
	}
	if p.deleted {
		p.Value = map[string]any{}
	}
	return p, nil
}

// ListUserPreferences returns the principal's live namespaces ordered by name.
func (s *Store) ListUserPreferences(ctx context.Context, principal string) ([]domain.UserPreference, error) {
	rows, err := s.db.QueryContext(ctx, profileQ(
		"SELECT namespace, value, revision, updated_at FROM user_preferences WHERE principal = ? AND deleted = ? ORDER BY namespace"),
		principal, policyBool(false))
	if err != nil {
		return nil, fmt.Errorf("list user preferences: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.UserPreference{}
	for rows.Next() {
		p := domain.UserPreference{Principal: principal}
		var value string
		if err := rows.Scan(&p.Namespace, &value, &p.Revision, profileTime{&p.UpdatedAt}); err != nil {
			return nil, fmt.Errorf("scan user preference: %w", err)
		}
		if p.Value, err = domain.DecodePreferenceObject([]byte(value)); err != nil {
			return nil, fmt.Errorf("preference %q is corrupt", p.Namespace)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user preferences: %w", err)
	}
	return out, nil
}

// GetUserPreference returns one namespace. A reset namespace returns {} with
// its current revision; a never-written one returns ErrNotFound.
func (s *Store) GetUserPreference(ctx context.Context, principal, namespace string) (*domain.UserPreference, error) {
	p, err := getStoredPreference(ctx, s.db, principal, namespace, "")
	if err != nil {
		return nil, err
	}
	return &p.UserPreference, nil
}

// UpdateUserPreference reads, transforms and writes one namespace in a
// transaction. The write is conditional on the revision it read, so a
// concurrent writer (or a concurrent first insert) makes it retry with the
// fresh value instead of overwriting it.
func (s *Store) UpdateUserPreference(ctx context.Context, principal, namespace string, ifMatch int64,
	fn func(current map[string]any) (map[string]any, error)) (*domain.UserPreference, error) {
	for range userPreferenceAttempts {
		p, done, err := s.tryUpdateUserPreference(ctx, principal, namespace, ifMatch, fn)
		if err != nil || done {
			return p, err
		}
	}
	return nil, errors.New("update user preference: too many concurrent writes")
}

func (s *Store) tryUpdateUserPreference(ctx context.Context, principal, namespace string, ifMatch int64,
	fn func(current map[string]any) (map[string]any, error)) (*domain.UserPreference, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	cur, err := getStoredPreference(ctx, tx, principal, namespace, profileForUpdate)
	exists := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, false, err
	}
	if !exists {
		cur = &storedPreference{UserPreference: domain.UserPreference{Value: map[string]any{}}, deleted: true}
	}
	if ifMatch != domain.NoPreferenceRevision && ifMatch != cur.Revision {
		return nil, false, fmt.Errorf("%w: revision is %d", domain.ErrPreconditionFailed, cur.Revision)
	}
	next, err := fn(cur.Value)
	if err != nil {
		return nil, false, err
	}
	if next == nil {
		next = map[string]any{}
	}
	enc, err := domain.EncodePreferenceValue(next)
	if err != nil {
		return nil, false, err
	}
	if cur.deleted {
		// Reviving a tombstone or creating a namespace takes a slot.
		var n int
		if err := tx.QueryRowContext(ctx, profileQ(
			"SELECT COUNT(*) FROM user_preferences WHERE principal = ? AND deleted = ?"), principal, policyBool(false)).Scan(&n); err != nil {
			return nil, false, fmt.Errorf("count user preferences: %w", err)
		}
		if n >= domain.MaxPreferenceNamespaces {
			return nil, false, fmt.Errorf("%w: limit %d", domain.ErrPreferenceLimit, domain.MaxPreferenceNamespaces)
		}
	}
	now := time.Now().UTC()
	var res sql.Result
	if exists {
		res, err = tx.ExecContext(ctx, profileQ(
			"UPDATE user_preferences SET value = ?, revision = ?, deleted = ?, updated_at = ? WHERE principal = ? AND namespace = ? AND revision = ?"),
			string(enc), cur.Revision+1, policyBool(false), profileTS(now), principal, namespace, cur.Revision)
	} else {
		res, err = tx.ExecContext(ctx, profileQ(
			"INSERT INTO user_preferences (principal, namespace, value, revision, deleted, updated_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (principal, namespace) DO NOTHING"),
			principal, namespace, string(enc), cur.Revision+1, policyBool(false), profileTS(now))
	}
	if err != nil {
		return nil, false, fmt.Errorf("write user preference: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, false, nil // lost a race: retry with the fresh row
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit user preference: %w", err)
	}
	return &domain.UserPreference{
		Principal: principal, Namespace: namespace, Value: next, Revision: cur.Revision + 1, UpdatedAt: now,
	}, true, nil
}

// DeleteUserPreference resets one namespace: it becomes a tombstone with the
// next revision. Resetting an absent or already reset namespace is a no-op.
func (s *Store) DeleteUserPreference(ctx context.Context, principal, namespace string, ifMatch int64) error {
	for range userPreferenceAttempts {
		cur, err := getStoredPreference(ctx, s.db, principal, namespace, "")
		if errors.Is(err, domain.ErrNotFound) {
			if ifMatch != domain.NoPreferenceRevision && ifMatch != 0 {
				return fmt.Errorf("%w: revision is 0", domain.ErrPreconditionFailed)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if ifMatch != domain.NoPreferenceRevision && ifMatch != cur.Revision {
			return fmt.Errorf("%w: revision is %d", domain.ErrPreconditionFailed, cur.Revision)
		}
		if cur.deleted {
			return nil
		}
		res, err := s.db.ExecContext(ctx, profileQ(
			"UPDATE user_preferences SET value = ?, revision = ?, deleted = ?, updated_at = ? WHERE principal = ? AND namespace = ? AND revision = ?"),
			"{}", cur.Revision+1, policyBool(true), profileTS(time.Now().UTC()), principal, namespace, cur.Revision)
		if err != nil {
			return fmt.Errorf("reset user preference: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 1 {
			return nil
		}
	}
	return errors.New("reset user preference: too many concurrent writes")
}
