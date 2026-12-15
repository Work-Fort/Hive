// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const basePromptCols = "id, name, provider_pattern, runtime_pattern, model_pattern, priority, enabled, content, team_id, created_at, updated_at"

func scanBasePrompt(row interface{ Scan(dest ...any) error }) (*domain.BasePrompt, error) {
	var b domain.BasePrompt
	var teamID sql.NullString
	if err := row.Scan(&b.ID, &b.Name, &b.ProviderPattern, &b.RuntimePattern, &b.ModelPattern,
		&b.Priority, &b.Enabled, &b.Content, &teamID, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return nil, err
	}
	b.TeamID = teamID.String
	b.CreatedAt = b.CreatedAt.UTC()
	b.UpdatedAt = b.UpdatedAt.UTC()
	return &b, nil
}

func (s *Store) CreateBasePrompt(ctx context.Context, b *domain.BasePrompt) error {
	now := time.Now().UTC()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	if b.UpdatedAt.IsZero() {
		b.UpdatedAt = now
	}
	return s.withLiveTeamTx(ctx, b.TeamID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO base_prompts ("+basePromptCols+") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)",
			b.ID, b.Name, b.ProviderPattern, b.RuntimePattern, b.ModelPattern, b.Priority,
			b.Enabled, b.Content, nullableString(b.TeamID), b.CreatedAt.UTC(), b.UpdatedAt.UTC())
		if err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: base prompt %q", domain.ErrAlreadyExists, b.Name)
			}
			return fmt.Errorf("insert base prompt: %w", err)
		}
		return nil
	})
}

func (s *Store) GetBasePrompt(ctx context.Context, id string) (*domain.BasePrompt, error) {
	b, err := scanBasePrompt(s.db.QueryRowContext(ctx,
		"SELECT "+basePromptCols+" FROM base_prompts WHERE id = $1", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: base prompt %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get base prompt: %w", err)
	}
	return b, nil
}

func (s *Store) ListBasePrompts(ctx context.Context) ([]*domain.BasePrompt, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+basePromptCols+" FROM base_prompts ORDER BY priority, name, id")
	if err != nil {
		return nil, fmt.Errorf("list base prompts: %w", err)
	}
	defer rows.Close()
	out := []*domain.BasePrompt{}
	for rows.Next() {
		b, err := scanBasePrompt(rows)
		if err != nil {
			return nil, fmt.Errorf("scan base prompt: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) UpdateBasePrompt(ctx context.Context, b *domain.BasePrompt) error {
	b.UpdatedAt = time.Now().UTC()
	return s.withLiveTeamTx(ctx, b.TeamID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE base_prompts SET name = $1, provider_pattern = $2, runtime_pattern = $3, model_pattern = $4,
		 priority = $5, enabled = $6, content = $7, team_id = $8, updated_at = $9 WHERE id = $10`,
			b.Name, b.ProviderPattern, b.RuntimePattern, b.ModelPattern, b.Priority,
			b.Enabled, b.Content, nullableString(b.TeamID), b.UpdatedAt, b.ID)
		if err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: base prompt %q", domain.ErrAlreadyExists, b.Name)
			}
			return fmt.Errorf("update base prompt: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: base prompt %q", domain.ErrNotFound, b.ID)
		}
		return nil
	})
}

func (s *Store) DeleteBasePrompt(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM base_prompts WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete base prompt: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: base prompt %q", domain.ErrNotFound, id)
	}
	return nil
}
