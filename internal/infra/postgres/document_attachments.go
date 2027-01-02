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

const attachmentCols = "id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, COALESCE(storage_key, '')"

func attachmentDest(a *domain.DocumentAttachment) []any {
	return []any{&a.ID, &a.DocumentID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.CreatedBy, &a.CreatedAt, &a.StorageKey}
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
		if err := reserveAttachmentRoom(ctx, tx, a.DocumentID, a.SizeBytes); err != nil {
			return err
		}
		place, file := "data", any(a.Data)
		if a.StorageKey != "" {
			place, file = "storage_key", a.StorageKey
			if err := changeOne(ctx, tx, "DELETE FROM object_deletions WHERE id = ? AND attempts = 0", domain.PromotionDeletionID(a.ID)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO document_attachments (id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, "+place+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)"),
			a.ID, a.DocumentID, a.Filename, a.ContentType, a.SizeBytes, a.SHA256, a.CreatedBy, a.CreatedAt, file); err != nil {
			return fmt.Errorf("insert attachment: %w", err)
		}
		return nil
	})
}

// lockAttachmentDocument locks a document, so that concurrent uploads to it
// count each other. ErrNotFound when it doesn't exist.
func lockAttachmentDocument(ctx context.Context, tx *sql.Tx, documentID string) error {
	var id string
	err := tx.QueryRowContext(ctx, policySQL("SELECT id FROM documents WHERE id = ?"+policyForUpdate), documentID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: document %q", domain.ErrNotFound, documentID)
	}
	if err != nil {
		return fmt.Errorf("lock document: %w", err)
	}
	return nil
}

// reserveAttachmentRoom locks a document and checks that it has room for a
// file of size bytes, next to its attachments and the uploads in progress.
func reserveAttachmentRoom(ctx context.Context, tx *sql.Tx, documentID string, size int64) error {
	if err := lockAttachmentDocument(ctx, tx, documentID); err != nil {
		return err
	}
	var count int
	var total int64
	if err := tx.QueryRowContext(ctx, policySQL(`SELECT COUNT(*), CAST(COALESCE(SUM(size_bytes), 0) AS BIGINT) FROM (
			SELECT size_bytes FROM document_attachments WHERE document_id = ?
			UNION ALL
			SELECT size_bytes FROM pending_document_attachment_uploads WHERE document_id = ? AND state = 'pending' AND expires_at > ?
		) AS files`), documentID, documentID, profileTS(uploadTime(time.Now()))).Scan(&count, &total); err != nil {
		return fmt.Errorf("count attachments: %w", err)
	}
	return domain.CheckAttachmentRoom(count, total, size)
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
