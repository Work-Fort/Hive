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

const uploadCols = "upload_id, document_id, owner_actor, filename, declared_content_type, size_bytes, sha256, staging_key, committed_attachment_id, state, expires_at, created_at"

// uploadTime is t in whole seconds, which keeps SQLite's text timestamps
// comparable.
func uploadTime(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

func scanUpload(row interface{ Scan(...any) error }) (*domain.AttachmentUpload, error) {
	var u domain.AttachmentUpload
	if err := row.Scan(&u.ID, &u.DocumentID, &u.OwnerActor, &u.Filename, &u.ContentType, &u.SizeBytes, &u.SHA256,
		&u.StagingKey, &u.AttachmentID, &u.State, profileTime{&u.ExpiresAt}, profileTime{&u.CreatedAt}); err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) CreateAttachmentUpload(ctx context.Context, u *domain.AttachmentUpload) error {
	if err := u.Prepare(); err != nil {
		return err
	}
	u.State, u.AttachmentID = domain.UploadPending, ""
	u.ExpiresAt, u.CreatedAt = uploadTime(u.ExpiresAt), uploadTime(time.Now())
	return s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		if err := reserveAttachmentRoom(ctx, tx, u.DocumentID, u.SizeBytes); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO pending_document_attachment_uploads ("+uploadCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
			u.ID, u.DocumentID, u.OwnerActor, u.Filename, u.ContentType, u.SizeBytes, u.SHA256,
			u.StagingKey, u.AttachmentID, string(u.State), profileTS(u.ExpiresAt), profileTS(u.CreatedAt)); err != nil {
			return fmt.Errorf("insert attachment upload: %w", err)
		}
		return nil
	})
}

func (s *Store) GetAttachmentUpload(ctx context.Context, documentID, id string) (*domain.AttachmentUpload, error) {
	u, err := scanUpload(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+uploadCols+" FROM pending_document_attachment_uploads WHERE document_id = ? AND upload_id = ?"), documentID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: upload %q of document %q", domain.ErrNotFound, id, documentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get attachment upload: %w", err)
	}
	return u, nil
}

func (s *Store) QueueObjectDeletion(ctx context.Context, d *domain.ObjectDeletion, due time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		policySQL("INSERT INTO object_deletions (id, storage_key, size_bytes, created_at, next_attempt_at) VALUES (?, ?, ?, ?, ?)"),
		d.ID, d.StorageKey, d.SizeBytes, profileTS(uploadTime(time.Now())), profileTS(uploadTime(due))); err != nil {
		return fmt.Errorf("queue object deletion: %w", err)
	}
	return nil
}

func (s *Store) CommitAttachmentUpload(ctx context.Context, id string, a *domain.DocumentAttachment) error {
	// PostgreSQL keeps microseconds; a must equal what is read back.
	a.CreatedAt = time.Now().UTC().Truncate(time.Microsecond)
	return s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		if err := lockAttachmentDocument(ctx, tx, a.DocumentID); err != nil {
			return err
		}
		// Each of the two changes waits for, and then loses against, a sweeper
		// that took the row.
		if err := changeOne(ctx, tx,
			`UPDATE pending_document_attachment_uploads SET state = 'committed', committed_attachment_id = ?
			 WHERE upload_id = ? AND document_id = ? AND state = 'pending' AND expires_at > ?`,
			a.ID, id, a.DocumentID, profileTS(uploadTime(a.CreatedAt))); err != nil {
			return err
		}
		if err := changeOne(ctx, tx, "DELETE FROM object_deletions WHERE id = ? AND attempts = 0", domain.PromotionDeletionID(a.ID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO document_attachments (id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, storage_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)"),
			a.ID, a.DocumentID, a.Filename, a.ContentType, a.SizeBytes, a.SHA256, a.CreatedBy, a.CreatedAt, a.StorageKey); err != nil {
			return fmt.Errorf("insert attachment: %w", err)
		}
		return nil
	})
}

// changeOne runs a change of one row. ErrUploadExpired when there is none.
func changeOne(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	res, err := tx.ExecContext(ctx, policySQL(query), args...)
	if err != nil {
		return fmt.Errorf("commit attachment upload: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("commit attachment upload: %w", err)
	}
	if n != 1 {
		return domain.ErrUploadExpired
	}
	return nil
}

func (s *Store) execUpload(ctx context.Context, action, query string, args ...any) error {
	if _, err := s.db.ExecContext(ctx, policySQL(query), args...); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func (s *Store) SettleAttachmentUpload(ctx context.Context, id string) error {
	return s.execUpload(ctx, "settle attachment upload",
		"UPDATE pending_document_attachment_uploads SET state = 'settled' WHERE upload_id = ? AND state = 'committed'", id)
}

func (s *Store) AbandonAttachmentUpload(ctx context.Context, id string) error {
	return s.execUpload(ctx, "abandon attachment upload",
		"UPDATE pending_document_attachment_uploads SET state = 'expired', expires_at = ? WHERE upload_id = ? AND state = 'pending'",
		profileTS(uploadTime(time.Now())), id)
}

func (s *Store) ExpireAttachmentUploads(ctx context.Context, now time.Time, limit int) ([]*domain.AttachmentUpload, error) {
	at := profileTS(uploadTime(now))
	if err := s.execUpload(ctx, "expire attachment uploads",
		"UPDATE pending_document_attachment_uploads SET state = 'expired' WHERE state = 'pending' AND expires_at <= ?", at); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		policySQL("SELECT "+uploadCols+" FROM pending_document_attachment_uploads WHERE state <> 'pending' AND expires_at <= ? ORDER BY expires_at, upload_id LIMIT ?"), at, limit)
	if err != nil {
		return nil, fmt.Errorf("list expired attachment uploads: %w", err)
	}
	defer rows.Close()
	var out []*domain.AttachmentUpload
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, fmt.Errorf("scan attachment upload: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) PostponeAttachmentUpload(ctx context.Context, id string, until time.Time) error {
	return s.execUpload(ctx, "postpone attachment upload",
		"UPDATE pending_document_attachment_uploads SET expires_at = ? WHERE upload_id = ? AND state <> 'pending'", profileTS(uploadTime(until)), id)
}

func (s *Store) DeleteAttachmentUpload(ctx context.Context, id string) error {
	return s.execUpload(ctx, "delete attachment upload",
		"DELETE FROM pending_document_attachment_uploads WHERE upload_id = ? AND state <> 'pending'", id)
}

func (s *Store) ClaimObjectDeletions(ctx context.Context, now, retry time.Time, limit int) ([]*domain.ObjectDeletion, error) {
	due, err := s.dueObjectDeletions(ctx, now, limit)
	if err != nil {
		return nil, err
	}
	out := due[:0]
	for _, d := range due {
		// Of several callers that read the same row, one changes it.
		res, err := s.db.ExecContext(ctx,
			policySQL("UPDATE object_deletions SET attempts = attempts + 1, next_attempt_at = ? WHERE id = ? AND attempts = ?"),
			profileTS(uploadTime(retry)), d.ID, d.Attempts)
		if err != nil {
			return nil, fmt.Errorf("claim object deletion: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("claim object deletion: %w", err)
		}
		if n == 1 {
			d.Attempts++
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *Store) dueObjectDeletions(ctx context.Context, now time.Time, limit int) ([]*domain.ObjectDeletion, error) {
	rows, err := s.db.QueryContext(ctx,
		policySQL("SELECT id, storage_key, size_bytes, created_at, attempts, last_error FROM object_deletions WHERE next_attempt_at <= ? ORDER BY next_attempt_at, id LIMIT ?"),
		profileTS(uploadTime(now)), limit)
	if err != nil {
		return nil, fmt.Errorf("list object deletions: %w", err)
	}
	defer rows.Close()
	var out []*domain.ObjectDeletion
	for rows.Next() {
		var d domain.ObjectDeletion
		if err := rows.Scan(&d.ID, &d.StorageKey, &d.SizeBytes, profileTime{&d.CreatedAt}, &d.Attempts, &d.LastError); err != nil {
			return nil, fmt.Errorf("scan object deletion: %w", err)
		}
		out = append(out, &d)
	}
	return out, rows.Err()
}

func (s *Store) FailObjectDeletion(ctx context.Context, id, reason string) error {
	return s.execUpload(ctx, "fail object deletion", "UPDATE object_deletions SET last_error = ? WHERE id = ?", reason, id)
}

func (s *Store) FinishObjectDeletion(ctx context.Context, id string) error {
	return s.execUpload(ctx, "finish object deletion", "DELETE FROM object_deletions WHERE id = ?", id)
}
