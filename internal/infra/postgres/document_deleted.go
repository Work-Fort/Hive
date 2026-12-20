// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

// ListDeletedDocuments returns the last version of each document whose last
// version is its deletion, newest deletion first, without content.
func (s *Store) ListDeletedDocuments(ctx context.Context, kind domain.DocumentKind, ownerID string, offset, limit int) ([]*domain.DocumentRevision, error) {
	query := `SELECT r.document_id, r.number, r.kind, r.owner_id, r.title, r.load_mode, r.action, r.actor, r.created_at, r.purged_at, r.purged_by
		FROM document_revisions r
		WHERE r.action = 'delete' AND r.number = (SELECT MAX(m.number) FROM document_revisions m WHERE m.document_id = r.document_id)`
	var args []any
	if kind != "" {
		query, args = query+" AND r.kind = ?", append(args, string(kind))
	}
	if ownerID != "" {
		query, args = query+" AND r.owner_id = ?", append(args, ownerID)
	}
	rows, err := s.db.QueryContext(ctx, policySQL(query+" ORDER BY r.created_at DESC, r.document_id ASC LIMIT ? OFFSET ?"), append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("list deleted documents: %w", err)
	}
	defer rows.Close()
	var out []*domain.DocumentRevision
	for rows.Next() {
		var r revisionRow
		var purgedAt sql.NullTime
		var purgedBy sql.NullString
		if err := rows.Scan(&r.DocumentID, &r.Number, &r.Kind, &r.OwnerID, &r.Title, &r.Load, &r.Action, &r.Actor, &r.CreatedAt, &purgedAt, &purgedBy); err != nil {
			return nil, fmt.Errorf("scan deleted document: %w", err)
		}
		r.setPurged(purgedAt, purgedBy)
		out = append(out, &r.DocumentRevision)
	}
	return out, rows.Err()
}
