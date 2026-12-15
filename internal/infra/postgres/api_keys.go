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

const apiKeyCols = "id, name, principal, key_prefix, key_hash, scopes, expires_at, revoked_at, last_used_at, created_at"

func toNullTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC()
}

func fromNullTime(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time.UTC()
	return &t
}

func scanAPIKey(row interface {
	Scan(dest ...any) error
}) (*domain.APIKey, error) {
	var k domain.APIKey
	var scopesJSON string
	var expires, revoked, lastUsed sql.NullTime
	if err := row.Scan(
		&k.ID, &k.Name, &k.Principal, &k.KeyPrefix, &k.KeyHash,
		&scopesJSON, &expires, &revoked, &lastUsed, &k.CreatedAt,
	); err != nil {
		return nil, err
	}
	if scopesJSON != "" {
		if err := json.Unmarshal([]byte(scopesJSON), &k.Scopes); err != nil {
			return nil, fmt.Errorf("unmarshal scopes: %w", err)
		}
	}
	if k.Scopes == nil {
		k.Scopes = []string{}
	}
	k.ExpiresAt = fromNullTime(expires)
	k.RevokedAt = fromNullTime(revoked)
	k.LastUsedAt = fromNullTime(lastUsed)
	k.CreatedAt = k.CreatedAt.UTC()
	return &k, nil
}

// CreateAPIKey persists a new API key record.
func (s *Store) CreateAPIKey(ctx context.Context, k *domain.APIKey) error {
	return insertAPIKey(ctx, s.db, k)
}

func insertAPIKey(ctx context.Context, q policyQuerier, k *domain.APIKey) error {
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now().UTC()
	}
	scopes := k.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return fmt.Errorf("marshal scopes: %w", err)
	}
	_, err = q.ExecContext(ctx,
		"INSERT INTO api_keys ("+apiKeyCols+") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
		k.ID, k.Name, k.Principal, k.KeyPrefix, k.KeyHash, string(scopesJSON),
		toNullTime(k.ExpiresAt), toNullTime(k.RevokedAt), toNullTime(k.LastUsedAt),
		k.CreatedAt.UTC(),
	)
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: api key %q", domain.ErrAlreadyExists, k.ID)
		}
		return fmt.Errorf("insert api key: %w", err)
	}
	return nil
}

// GetAPIKey retrieves an API key by ID.
func (s *Store) GetAPIKey(ctx context.Context, id string) (*domain.APIKey, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+apiKeyCols+" FROM api_keys WHERE id = $1", id)
	k, err := scanAPIKey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: api key %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get api key: %w", err)
	}
	return k, nil
}

// LookupAPIKeyByHash retrieves an API key by its SHA-256 hex digest.
func (s *Store) LookupAPIKeyByHash(ctx context.Context, keyHash string) (*domain.APIKey, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+apiKeyCols+" FROM api_keys WHERE key_hash = $1", keyHash)
	k, err := scanAPIKey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: api key", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup api key: %w", err)
	}
	return k, nil
}

// ListAPIKeys lists API keys, optionally filtered by principal.
func (s *Store) ListAPIKeys(ctx context.Context, principal string) ([]*domain.APIKey, error) {
	query := "SELECT " + apiKeyCols + " FROM api_keys"
	var args []any
	if principal != "" {
		query += " WHERE principal = $1"
		args = append(args, principal)
	}
	query += " ORDER BY created_at ASC, id ASC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()

	var out []*domain.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate api keys: %w", err)
	}
	return out, nil
}

// RevokeAPIKey marks an API key as revoked. Idempotent if already revoked.
func (s *Store) RevokeAPIKey(ctx context.Context, id string, revokedAt time.Time) error {
	if revokedAt.IsZero() {
		revokedAt = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx,
		"UPDATE api_keys SET revoked_at = COALESCE(revoked_at, $1) WHERE id = $2",
		revokedAt.UTC(), id,
	)
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke api key rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: api key %q", domain.ErrNotFound, id)
	}
	return nil
}

// TouchAPIKeyLastUsed updates the last_used_at timestamp for an API key.
func (s *Store) TouchAPIKeyLastUsed(ctx context.Context, id string, usedAt time.Time) error {
	if usedAt.IsZero() {
		usedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		"UPDATE api_keys SET last_used_at = $1 WHERE id = $2",
		usedAt.UTC(), id,
	)
	if err != nil {
		return fmt.Errorf("touch api key: %w", err)
	}
	return nil
}
