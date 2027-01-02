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

// recordRevisions appends the current state of the documents matching where as
// their next revision. The caller holds the rows, through lockDocuments or
// because it just wrote them, so that numbers are consecutive.
func recordRevisions(ctx context.Context, tx *sql.Tx, action domain.RevisionAction, actor domain.Actor, at time.Time, where string, args ...any) error {
	_, err := tx.ExecContext(ctx, policySQL(`
		INSERT INTO document_revisions (document_id, number, kind, owner_id, title, content, load_mode, given_by, promoted_from, action, actor, created_at)
		SELECT d.id, COALESCE((SELECT MAX(r.number) FROM document_revisions r WHERE r.document_id = d.id), 0) + 1,
		       d.kind, COALESCE(d.role_id, d.agent_id, d.team_id, d.project_id, ''), d.title, d.content, d.load_mode, d.given_by, d.promoted_from,
		       CAST(? AS TEXT), CAST(? AS TEXT), `+timestampParam+`
		FROM documents d WHERE `+where),
		append([]any{string(action), actor.Name(), at}, args...)...)
	if err != nil {
		return fmt.Errorf("record document revision: %w", err)
	}
	return nil
}

// lockedDocument returns document id with its row locked for the rest of the
// transaction. base, unless nil, must be its current revision. ErrNotFound for
// an unknown document and for one that owned, unless nil, refuses.
func lockedDocument(ctx context.Context, tx *sql.Tx, id string, owned func(*domain.Document) bool, base *int) (*domain.Document, error) {
	d, err := scanDocument(tx.QueryRowContext(ctx, policySQL(selectDocuments+" WHERE id = ?"+profileForUpdate), id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owned != nil && !owned(d)) {
		return nil, fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	// The locking read may have waited for another write, and then its
	// revision is from before that write: read it again under the lock.
	d.Revision, err = checkBase(ctx, tx, id, base)
	return d, err
}

// checkBase returns the latest revision of document id, whose row the caller
// holds, and a DocumentRevisionConflictError if base is set and differs.
func checkBase(ctx context.Context, tx *sql.Tx, id string, base *int) (int, error) {
	c := domain.DocumentRevisionConflictError{}
	err := tx.QueryRowContext(ctx, policySQL("SELECT number, actor, created_at FROM document_revisions WHERE document_id = ? ORDER BY number DESC LIMIT 1"), id).
		Scan(&c.Current, &c.UpdatedBy, &c.UpdatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("get current revision: %w", err)
	}
	if base != nil && *base != c.Current {
		c.Base = *base
		return 0, &c
	}
	return c.Current, nil
}

// writtenDocument reads document id back in the transaction that wrote it.
func writtenDocument(ctx context.Context, tx *sql.Tx, id string) (*domain.Document, error) {
	d, err := scanDocument(tx.QueryRowContext(ctx, policySQL(selectDocuments+" WHERE id = ?"), id))
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	return d, nil
}

// lockDocuments makes concurrent changes of the documents matching where wait
// for the end of the transaction. Locked in ID order to avoid deadlocks.
func lockDocuments(ctx context.Context, tx *sql.Tx, where string, args ...any) error {
	if _, err := tx.ExecContext(ctx, policySQL("SELECT d.id FROM documents d WHERE "+where+" ORDER BY d.id"+profileForUpdate), args...); err != nil {
		return fmt.Errorf("lock documents: %w", err)
	}
	return nil
}

// deleteDocuments deletes the documents matching where, each with a last
// revision that holds its final content. Deleting an owner calls it before the
// foreign keys cascade, with the owner's row locked (lockOwner), so that no
// document is added in between. Returns the number of documents.
func deleteDocuments(ctx context.Context, tx *sql.Tx, actor domain.Actor, where string, args ...any) (int64, error) {
	if err := lockDocuments(ctx, tx, where, args...); err != nil {
		return 0, err
	}
	if err := recordRevisions(ctx, tx, domain.RevisionDelete, actor, time.Now().UTC(), where, args...); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, policySQL("DELETE FROM documents WHERE id IN (SELECT d.id FROM documents d WHERE "+where+")"), args...)
	if err != nil {
		return 0, fmt.Errorf("delete documents: %w", err)
	}
	return res.RowsAffected()
}

// lockOwner locks the rows of table whose column col is value against new
// references to them, such as a document created for the owner.
func lockOwner(ctx context.Context, tx *sql.Tx, table, col, value string) error {
	if _, err := tx.ExecContext(ctx, policySQL("SELECT id FROM "+table+" WHERE "+col+" = ? ORDER BY id"+profileForUpdate), value); err != nil {
		return fmt.Errorf("lock %s: %w", table, err)
	}
	return nil
}

func (s *Store) ListDocumentRevisions(ctx context.Context, documentID string, before, limit int) ([]*domain.DocumentRevision, error) {
	query, args := "SELECT document_id, number, kind, owner_id, title, load_mode, action, actor, created_at, purged_at, purged_by FROM document_revisions WHERE document_id = ?", []any{documentID}
	if before > 0 {
		query, args = query+" AND number < ?", append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, policySQL(query+" ORDER BY number DESC LIMIT ?"), append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list document revisions: %w", err)
	}
	defer rows.Close()
	var out []*domain.DocumentRevision
	for rows.Next() {
		var r revisionRow
		var purgedAt sql.NullTime
		var purgedBy sql.NullString
		if err := rows.Scan(&r.DocumentID, &r.Number, &r.Kind, &r.OwnerID, &r.Title, &r.Load, &r.Action, &r.Actor, &r.CreatedAt, &purgedAt, &purgedBy); err != nil {
			return nil, fmt.Errorf("scan document revision: %w", err)
		}
		r.setPurged(purgedAt, purgedBy)
		out = append(out, &r.DocumentRevision)
	}
	return out, rows.Err()
}

func (s *Store) GetDocumentRevision(ctx context.Context, documentID string, number int) (*domain.DocumentRevision, error) {
	return getRevision(ctx, s.db, documentID, number)
}

type revisionQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getRevision(ctx context.Context, q revisionQuerier, documentID string, number int) (*domain.DocumentRevision, error) {
	var r revisionRow
	var purgedAt sql.NullTime
	var purgedBy sql.NullString
	var promotedFrom string
	err := q.QueryRowContext(ctx, policySQL(
		"SELECT document_id, number, kind, owner_id, title, content, load_mode, given_by, promoted_from, action, actor, created_at, purged_at, purged_by FROM document_revisions WHERE document_id = ? AND number = ?"),
		documentID, number).
		Scan(&r.DocumentID, &r.Number, &r.Kind, &r.OwnerID, &r.Title, &r.Content, &r.Load, &r.GivenBy, &promotedFrom, &r.Action, &r.Actor, &r.CreatedAt, &purgedAt, &purgedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: revision %d of document %q", domain.ErrNotFound, number, documentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get document revision: %w", err)
	}
	r.setPurged(purgedAt, purgedBy)
	if r.PromotedFrom, err = domain.DecodeMemorySources(promotedFrom); err != nil {
		return nil, err
	}
	return &r.DocumentRevision, nil
}

// revisionRow adds the scan of the purge columns to a revision.
type revisionRow struct{ domain.DocumentRevision }

func (r *revisionRow) setPurged(at sql.NullTime, by sql.NullString) {
	if at.Valid {
		t := at.Time.UTC()
		r.PurgedAt = &t
		r.PurgedBy = by.String
	}
}
