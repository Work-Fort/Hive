// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/tool_sets.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const toolSetCols = "name, description, content, revision, created_at, updated_at"

func scanToolSet(row rowScanner) (*domain.ToolSet, error) {
	var t domain.ToolSet
	var content string
	if err := row.Scan(&t.Name, &t.Description, &content, &t.Revision, profileTime{&t.CreatedAt}, profileTime{&t.UpdatedAt}); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(content), &t.ToolSetContent); err != nil {
		return nil, fmt.Errorf("tool set %q: decode content: %w", t.Name, err)
	}
	return &t, nil
}

// PutToolSet creates or replaces the set t.Name.
func (s *Store) PutToolSet(ctx context.Context, t *domain.ToolSet) error {
	if err := t.Normalize(); err != nil {
		return err
	}
	content, err := json.Marshal(t.ToolSetContent)
	if err != nil {
		return fmt.Errorf("encode tool set: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	old, err := scanToolSet(tx.QueryRowContext(ctx, profileQ("SELECT "+toolSetCols+" FROM tool_sets WHERE name = ?"+profileForUpdate), t.Name))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		t.Revision, t.CreatedAt, t.UpdatedAt = 1, now, now
		_, err = tx.ExecContext(ctx, profileQ("INSERT INTO tool_sets ("+toolSetCols+") VALUES (?, ?, ?, 1, ?, ?)"),
			t.Name, t.Description, string(content), profileTS(now), profileTS(now))
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: tool set %q was just created", domain.ErrAlreadyExists, t.Name)
		}
	case err != nil:
		return fmt.Errorf("get tool set: %w", err)
	default:
		t.Revision, t.CreatedAt, t.UpdatedAt = old.Revision, old.CreatedAt, now
		oldContent, encErr := json.Marshal(old.ToolSetContent)
		if encErr != nil {
			return fmt.Errorf("encode tool set: %w", encErr)
		}
		if string(oldContent) != string(content) {
			t.Revision++
		}
		_, err = tx.ExecContext(ctx, profileQ("UPDATE tool_sets SET description = ?, content = ?, revision = ?, updated_at = ? WHERE name = ?"),
			t.Description, string(content), t.Revision, profileTS(now), t.Name)
	}
	if err != nil {
		return fmt.Errorf("put tool set: %w", err)
	}
	return tx.Commit()
}

// GetToolSet returns the set called name.
func (s *Store) GetToolSet(ctx context.Context, name string) (*domain.ToolSet, error) {
	t, err := scanToolSet(s.db.QueryRowContext(ctx, profileQ("SELECT "+toolSetCols+" FROM tool_sets WHERE name = ?"), name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: tool set %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("get tool set: %w", err)
	}
	return t, nil
}

// ListToolSets returns all sets ordered by name.
func (s *Store) ListToolSets(ctx context.Context) ([]*domain.ToolSet, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+toolSetCols+" FROM tool_sets ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list tool sets: %w", err)
	}
	defer rows.Close()
	var out []*domain.ToolSet
	for rows.Next() {
		t, err := scanToolSet(rows)
		if err != nil {
			return nil, fmt.Errorf("scan tool set: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteToolSet deletes a set that no agent refers to.
func (s *Store) DeleteToolSet(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM tool_sets WHERE name = ?"), name)
	if isForeignKeyViolation(err) {
		return fmt.Errorf("%w: agents use tool set %q", domain.ErrHasDependencies, name)
	}
	if err != nil {
		return fmt.Errorf("delete tool set: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: tool set %q", domain.ErrNotFound, name)
	}
	return nil
}

// AddToolSetImage records a report of an image.
func (s *Store) AddToolSetImage(ctx context.Context, i *domain.ToolSetImage) error {
	if err := i.Normalize(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var revision int64
	err = tx.QueryRowContext(ctx, profileQ("SELECT revision FROM tool_sets WHERE name = ?"+profileForUpdate), i.ToolSet).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: tool set %q", domain.ErrNotFound, i.ToolSet)
	}
	if err != nil {
		return fmt.Errorf("get tool set: %w", err)
	}
	if i.SetRevision > revision {
		return fmt.Errorf("%w: set_revision %d is newer than tool set %q, which is at %d", domain.ErrInvalidToolSet, i.SetRevision, i.ToolSet, revision)
	}
	if toolSetImagesLock != "" {
		if _, err := tx.ExecContext(ctx, toolSetImagesLock); err != nil {
			return fmt.Errorf("lock tool set images: %w", err)
		}
	}
	var set, runtime string
	err = tx.QueryRowContext(ctx, profileQ("SELECT tool_set, runtime FROM tool_set_images WHERE image = ? LIMIT 1"), i.Image).Scan(&set, &runtime)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get tool set image: %w", err)
	}
	if err == nil && (set != i.ToolSet || runtime != i.Runtime) {
		return fmt.Errorf("%w: image %s was reported for tool set %q and runtime %q", domain.ErrAlreadyExists, i.Image, set, runtime)
	}
	i.ReportedAt, i.Failed = time.Now().UTC(), ""
	if _, err := tx.ExecContext(ctx, profileQ(
		`INSERT INTO tool_set_images (tool_set, set_revision, runtime, node_id, image, reported_by, reported_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`),
		i.ToolSet, i.SetRevision, i.Runtime, i.NodeID, i.Image, i.ReportedBy, profileTS(i.ReportedAt)); err != nil {
		return fmt.Errorf("add tool set image: %w", err)
	}
	return tx.Commit()
}

// ListToolSetImages returns the reports of set and image, newest first.
func (s *Store) ListToolSetImages(ctx context.Context, set, image string) ([]*domain.ToolSetImage, error) {
	q, args := "SELECT tool_set, set_revision, runtime, node_id, image, reported_by, reported_at, failed FROM tool_set_images WHERE 1 = 1", []any{}
	if set != "" {
		q, args = q+" AND tool_set = ?", append(args, set)
	}
	if image != "" {
		q, args = q+" AND image = ?", append(args, image)
	}
	rows, err := s.db.QueryContext(ctx, profileQ(q+" ORDER BY id DESC"), args...)
	if err != nil {
		return nil, fmt.Errorf("list tool set images: %w", err)
	}
	defer rows.Close()
	var out []*domain.ToolSetImage
	for rows.Next() {
		var i domain.ToolSetImage
		if err := rows.Scan(&i.ToolSet, &i.SetRevision, &i.Runtime, &i.NodeID, &i.Image, &i.ReportedBy, profileTime{&i.ReportedAt}, &i.Failed); err != nil {
			return nil, fmt.Errorf("scan tool set image: %w", err)
		}
		out = append(out, &i)
	}
	return out, rows.Err()
}

// FailToolSetImage marks image as failed and fails what is queued for it.
func (s *Store) FailToolSetImage(ctx context.Context, image, reason, pendingError string) ([]*domain.AgentReplacement, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, profileQ("UPDATE tool_set_images SET failed = ? WHERE image = ? AND failed = ''"), reason, image); err != nil {
		return nil, fmt.Errorf("fail tool set image: %w", err)
	}
	rows, err := tx.QueryContext(ctx, profileQ(
		`UPDATE agent_replacements SET state = 'failed', error = ?, updated_at = ?, version = version + 1
		 WHERE source = 'tool_set' AND state = 'pending' AND target_image = ? RETURNING `+replacementCols),
		pendingError, profileTS(time.Now()), image)
	if err != nil {
		return nil, fmt.Errorf("fail pending replacements: %w", err)
	}
	defer rows.Close()
	var out []*domain.AgentReplacement
	for rows.Next() {
		r, err := scanReplacement(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent replacement: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fail pending replacements: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("fail pending replacements: %w", err)
	}
	return out, tx.Commit()
}
