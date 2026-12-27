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

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

const attachmentCols = "id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at"

func attachmentDest(a *domain.DocumentAttachment) []any {
	return []any{&a.ID, &a.DocumentID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.CreatedBy, &a.CreatedAt}
}

func (s *Store) CreateDocumentAttachment(ctx context.Context, a *domain.DocumentAttachmentData) error {
	if err := a.Prepare(); err != nil {
		return err
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	// PostgreSQL keeps microseconds; a must equal what is read back.
	a.CreatedAt = a.CreatedAt.UTC().Truncate(time.Microsecond)
	return s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		// The lock on the document makes concurrent uploads count each other.
		var id string
		err := tx.QueryRowContext(ctx, policySQL("SELECT id FROM documents WHERE id = ?"+policyForUpdate), a.DocumentID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: document %q", domain.ErrNotFound, a.DocumentID)
		}
		if err != nil {
			return fmt.Errorf("lock document: %w", err)
		}
		var count int
		var total int64
		if err := tx.QueryRowContext(ctx,
			policySQL("SELECT COUNT(*), CAST(COALESCE(SUM(size_bytes), 0) AS BIGINT) FROM document_attachments WHERE document_id = ?"),
			a.DocumentID).Scan(&count, &total); err != nil {
			return fmt.Errorf("count attachments: %w", err)
		}
		if err := domain.CheckAttachmentRoom(count, total, a.SizeBytes); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO document_attachments ("+attachmentCols+", data) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)"),
			a.ID, a.DocumentID, a.Filename, a.ContentType, a.SizeBytes, a.SHA256, a.CreatedBy, a.CreatedAt, a.Data); err != nil {
			return fmt.Errorf("insert attachment: %w", err)
		}
		return nil
	})
}

func (s *Store) ListDocumentAttachments(ctx context.Context, documentID string) ([]*domain.DocumentAttachment, error) {
	rows, err := s.db.QueryContext(ctx,
		policySQL("SELECT "+attachmentCols+" FROM document_attachments WHERE document_id = ? ORDER BY created_at, id"), documentID)
	if err != nil {
		return nil, fmt.Errorf("list attachments: %w", err)
	}
	defer rows.Close()

	var out []*domain.DocumentAttachment
	for rows.Next() {
		var a domain.DocumentAttachment
		if err := rows.Scan(attachmentDest(&a)...); err != nil {
			return nil, fmt.Errorf("scan attachment: %w", err)
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

func (s *Store) GetDocumentAttachment(ctx context.Context, documentID, id string) (*domain.DocumentAttachmentData, error) {
	var a domain.DocumentAttachmentData
	err := s.db.QueryRowContext(ctx,
		policySQL("SELECT "+attachmentCols+", data FROM document_attachments WHERE document_id = ? AND id = ?"), documentID, id).
		Scan(append(attachmentDest(&a.DocumentAttachment), &a.Data)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: attachment %q of document %q", domain.ErrNotFound, id, documentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get attachment: %w", err)
	}
	return &a, nil
}

func (s *Store) DeleteDocumentAttachment(ctx context.Context, documentID, id string) error {
	res, err := s.db.ExecContext(ctx,
		policySQL("DELETE FROM document_attachments WHERE document_id = ? AND id = ?"), documentID, id)
	if err != nil {
		return fmt.Errorf("delete attachment: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete attachment: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: attachment %q of document %q", domain.ErrNotFound, id, documentID)
	}
	return nil
}
