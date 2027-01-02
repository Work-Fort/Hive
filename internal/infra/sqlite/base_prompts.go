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

const basePromptCols = "id, name, provider_pattern, runtime_pattern, model_pattern, priority, enabled, content, team_id, created_at, updated_at, revision, updated_by"

func scanBasePrompt(row interface{ Scan(dest ...any) error }) (*domain.BasePrompt, error) {
	var b domain.BasePrompt
	var teamID sql.NullString
	var enabled int
	var createdRaw, updatedRaw string
	if err := row.Scan(&b.ID, &b.Name, &b.ProviderPattern, &b.RuntimePattern, &b.ModelPattern,
		&b.Priority, &enabled, &b.Content, &teamID, &createdRaw, &updatedRaw, &b.Revision, &b.UpdatedBy); err != nil {
		return nil, err
	}
	b.TeamID = teamID.String
	b.Enabled = enabled != 0
	var err error
	if b.CreatedAt, err = parseTimeString(createdRaw); err != nil {
		return nil, fmt.Errorf("parse created_at: %w", err)
	}
	if b.UpdatedAt, err = parseTimeString(updatedRaw); err != nil {
		return nil, fmt.Errorf("parse updated_at: %w", err)
	}
	return &b, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) CreateBasePrompt(ctx context.Context, b *domain.BasePrompt) error {
	now := time.Now().UTC()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	if b.UpdatedAt.IsZero() {
		b.UpdatedAt = now
	}
	var created *domain.BasePrompt
	err := s.withLiveTeamTx(ctx, b.TeamID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO base_prompts ("+basePromptCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			b.ID, b.Name, b.ProviderPattern, b.RuntimePattern, b.ModelPattern, b.Priority,
			boolToInt(b.Enabled), b.Content, nullableString(b.TeamID),
			b.CreatedAt.UTC().Format(time.RFC3339Nano), b.UpdatedAt.UTC().Format(time.RFC3339Nano), 1, b.UpdatedBy)
		if err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: base prompt %q", domain.ErrAlreadyExists, b.Name)
			}
			return fmt.Errorf("insert base prompt: %w", err)
		}
		created, err = txBasePrompt(ctx, tx, b.ID, "")
		return err
	})
	if err != nil {
		return err
	}
	*b = *created
	return nil
}

// txBasePrompt reads base prompt id in tx; lock is profileForUpdate to hold its
// row until the end of tx.
func txBasePrompt(ctx context.Context, tx *sql.Tx, id, lock string) (*domain.BasePrompt, error) {
	b, err := scanBasePrompt(tx.QueryRowContext(ctx, policySQL("SELECT "+basePromptCols+" FROM base_prompts WHERE id = ?"+lock), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: base prompt %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get base prompt: %w", err)
	}
	return b, nil
}

func (s *Store) GetBasePrompt(ctx context.Context, id string) (*domain.BasePrompt, error) {
	b, err := scanBasePrompt(s.db.QueryRowContext(ctx,
		"SELECT "+basePromptCols+" FROM base_prompts WHERE id = ?", id))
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

func (s *Store) UpdateBasePrompt(ctx context.Context, id, teamID string, u domain.BasePromptUpdate, actor domain.Actor) (*domain.BasePrompt, error) {
	liveTeam := teamID
	if u.TeamID != nil {
		liveTeam = *u.TeamID
	}
	var out *domain.BasePrompt
	err := s.withLiveTeamTx(ctx, liveTeam, func(tx *sql.Tx) error {
		cur, err := txBasePrompt(ctx, tx, id, profileForUpdate)
		if err != nil {
			return err
		}
		if err := cur.CheckWrite(teamID, u.BaseRevision); err != nil {
			return err
		}
		b := u.Apply(*cur)
		if b == *cur {
			out = cur
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			policySQL(`UPDATE base_prompts SET name = ?, provider_pattern = ?, runtime_pattern = ?, model_pattern = ?,
		 priority = ?, enabled = ?, content = ?, team_id = ?, updated_at = ?, updated_by = ?, revision = revision + 1 WHERE id = ?`),
			b.Name, b.ProviderPattern, b.RuntimePattern, b.ModelPattern, b.Priority,
			boolToInt(b.Enabled), b.Content, nullableString(b.TeamID), time.Now().UTC().Format(time.RFC3339Nano), actor.Name(), id); err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: base prompt %q", domain.ErrAlreadyExists, b.Name)
			}
			return fmt.Errorf("update base prompt: %w", err)
		}
		out, err = txBasePrompt(ctx, tx, id, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) DeleteBasePrompt(ctx context.Context, id, teamID string, base *int) error {
	return s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		cur, err := txBasePrompt(ctx, tx, id, profileForUpdate)
		if err != nil {
			return err
		}
		if err := cur.CheckWrite(teamID, base); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM base_prompts WHERE id = ?"), id); err != nil {
			return fmt.Errorf("delete base prompt: %w", err)
		}
		return nil
	})
}
