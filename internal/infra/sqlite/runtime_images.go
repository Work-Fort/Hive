// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause and the lock statement) with
// internal/infra/postgres/runtime_images.go.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const runtimeImageCols = "runtime, tool_set, image, updated_by, created_at, updated_at"

func scanRuntimeImage(row rowScanner) (*domain.RuntimeImage, error) {
	var i domain.RuntimeImage
	if err := row.Scan(&i.Runtime, &i.ToolSet, &i.Image, &i.UpdatedBy, profileTime{&i.CreatedAt}, profileTime{&i.UpdatedAt}); err != nil {
		return nil, err
	}
	return &i, nil
}

// ListRuntimeImages returns every entry ordered by runtime and tool set.
func (s *Store) ListRuntimeImages(ctx context.Context) ([]*domain.RuntimeImage, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+runtimeImageCols+" FROM runtime_images ORDER BY runtime, tool_set")
	if err != nil {
		return nil, fmt.Errorf("list runtime images: %w", err)
	}
	defer rows.Close()
	out := []*domain.RuntimeImage{}
	for rows.Next() {
		i, err := scanRuntimeImage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan runtime image: %w", err)
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// PutRuntimeImage creates or replaces the entry of i's runtime and tool set.
func (s *Store) PutRuntimeImage(ctx context.Context, i *domain.RuntimeImage) error {
	if err := i.Normalize(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if err := putRuntimeImage(ctx, tx, i, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func putRuntimeImage(ctx context.Context, tx *sql.Tx, i *domain.RuntimeImage, now time.Time) error {
	var runtime, toolSet string
	err := tx.QueryRowContext(ctx, profileQ("SELECT runtime, tool_set FROM runtime_images WHERE image = ? AND NOT (runtime = ? AND tool_set = ?)"),
		i.Image, i.Runtime, i.ToolSet).Scan(&runtime, &toolSet)
	switch {
	case err == nil:
		return fmt.Errorf("%w: image %s is listed twice, as %s/%s and %s/%s", domain.ErrAlreadyExists, i.Image, runtime, toolSet, i.Runtime, i.ToolSet)
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("find runtime image: %w", err)
	}
	_, err = tx.ExecContext(ctx, profileQ("INSERT INTO runtime_images ("+runtimeImageCols+") VALUES (?, ?, ?, ?, ?, ?) "+
		"ON CONFLICT (runtime, tool_set) DO UPDATE SET image = excluded.image, updated_by = excluded.updated_by, updated_at = excluded.updated_at"),
		i.Runtime, i.ToolSet, i.Image, i.UpdatedBy, profileTS(now), profileTS(now))
	if isUniqueViolation(err) { // another writer took the image just now
		return fmt.Errorf("%w: image %s is listed twice", domain.ErrAlreadyExists, i.Image)
	}
	if err != nil {
		return fmt.Errorf("put runtime image: %w", err)
	}
	got, err := scanRuntimeImage(tx.QueryRowContext(ctx, profileQ("SELECT "+runtimeImageCols+" FROM runtime_images WHERE runtime = ? AND tool_set = ?"), i.Runtime, i.ToolSet))
	if err != nil {
		return fmt.Errorf("get runtime image: %w", err)
	}
	*i = *got
	return nil
}

// DeleteRuntimeImage deletes the entry of runtime and toolSet.
func (s *Store) DeleteRuntimeImage(ctx context.Context, runtime, toolSet string) error {
	runtime, toolSet = strings.ToLower(strings.TrimSpace(runtime)), strings.ToLower(strings.TrimSpace(toolSet))
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM runtime_images WHERE runtime = ? AND tool_set = ?"), runtime, toolSet)
	if err != nil {
		return fmt.Errorf("delete runtime image: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: runtime image %s/%s", domain.ErrNotFound, runtime, toolSet)
	}
	return nil
}

// ImportRuntimeImages stores images while there are no entries.
func (s *Store) ImportRuntimeImages(ctx context.Context, images []*domain.RuntimeImage) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if runtimeImagesLock != "" {
		if _, err := tx.ExecContext(ctx, runtimeImagesLock); err != nil {
			return false, fmt.Errorf("lock runtime images: %w", err)
		}
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM runtime_images").Scan(&n); err != nil {
		return false, fmt.Errorf("count runtime images: %w", err)
	}
	if n > 0 {
		return false, nil
	}
	now := time.Now().UTC()
	for _, i := range images {
		if err := i.Normalize(); err != nil {
			return false, err
		}
		if err := putRuntimeImage(ctx, tx, i, now); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
