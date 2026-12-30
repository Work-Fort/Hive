// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

// RestoreDocumentRevision writes version number of document id as a new
// version. See domain.DocumentStore.
func (s *Store) RestoreDocumentRevision(ctx context.Context, id string, number int, actor domain.Actor) (*domain.Document, error) {
	var out *domain.Document
	err := s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		rev, err := getRevision(ctx, tx, id, number)
		if err != nil {
			return err
		}
		if rev.Purged() {
			return fmt.Errorf("%w: version %d of document %q was purged", domain.ErrRestoreConflict, number, id)
		}
		now := time.Now().UTC()
		cur, err := scanDocument(tx.QueryRowContext(ctx,
			policySQL("SELECT "+documentCols+" FROM documents WHERE id = ?"+profileForUpdate), id))
		promotedFrom, encErr := domain.EncodeMemorySources(rev.PromotedFrom)
		if encErr != nil {
			return encErr
		}
		switch {
		case err == nil:
			updatedBy := cur.UpdatedBy
			if cur.Kind.IsSharedMemory() {
				updatedBy = actor.Name()
			}
			if _, err := tx.ExecContext(ctx,
				policySQL("UPDATE documents SET title = ?, content = ?, load_mode = ?, given_by = ?, promoted_from = ?, updated_by = ?, updated_at = ? WHERE id = ?"),
				rev.Title, rev.Content, rev.Load, rev.GivenBy, promotedFrom, updatedBy, now, id); err != nil {
				return conflictOnUnique(err, "update document", id)
			}
		case errors.Is(err, sql.ErrNoRows):
			if err := restoreDeleted(ctx, tx, rev, promotedFrom, actor, now); err != nil {
				return err
			}
		default:
			return fmt.Errorf("get document: %w", err)
		}
		if err := recordRevisions(ctx, tx, domain.RevisionRestore, actor, now, "d.id = ?", id); err != nil {
			return err
		}
		out, err = scanDocument(tx.QueryRowContext(ctx, policySQL("SELECT "+documentCols+" FROM documents WHERE id = ?"), id))
		if err != nil {
			return fmt.Errorf("get document: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func conflictOnUnique(err error, what, id string) error {
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: another document of the owner has this title or ID (%s %q)", domain.ErrRestoreConflict, what, id)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// restoreDeleted inserts the document of rev again under its ID, if its owner
// still exists.
func restoreDeleted(ctx context.Context, tx *sql.Tx, rev *domain.DocumentRevision, promotedFrom string, actor domain.Actor, now time.Time) error {
	gone := func(what string) error {
		return fmt.Errorf("%w: the %s of document %q no longer exists", domain.ErrRestoreConflict, what, rev.DocumentID)
	}
	var roleID, agentID, teamID, projectID any
	switch rev.Kind {
	case domain.DocumentKindRole:
		roleID = rev.OwnerID
	case domain.DocumentKindMemory:
		if err := lockReferredAgent(ctx, tx, rev.OwnerID); err != nil {
			return err
		}
		agentID = rev.OwnerID
	case domain.DocumentKindTeamMemory:
		if err := lockDirectory(ctx, tx); err != nil {
			return err
		}
		if err := requireLiveTeam(ctx, tx, rev.OwnerID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return gone("team")
			}
			return err
		}
		teamID = rev.OwnerID
	case domain.DocumentKindProjectMemory:
		projectID = rev.OwnerID
	}
	var created time.Time
	if err := tx.QueryRowContext(ctx, policySQL("SELECT created_at FROM document_revisions WHERE document_id = ? AND number = 1"), rev.DocumentID).Scan(&created); err != nil {
		created = now
	}
	var author string
	if rev.Kind.IsSharedMemory() {
		author = actor.Name()
	}
	_, err := tx.ExecContext(ctx,
		policySQL("INSERT INTO documents ("+documentCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		rev.DocumentID, rev.Kind, rev.Title, rev.Content, roleID, agentID, teamID, projectID, author, author, rev.Load, created.UTC(), now,
		rev.GivenBy, promotedFrom)
	if err != nil {
		if isForeignKeyViolation(err) {
			return gone("owner")
		}
		return conflictOnUnique(err, "insert document", rev.DocumentID)
	}
	return nil
}

// purgeScope is the SQL condition for the revision rows r of a target.
func purgeScope(t domain.PurgeTarget) (string, []any, error) {
	switch t.Kind {
	case domain.PurgeDocument:
		return "r.document_id = ?", []any{t.ID}, nil
	case domain.PurgeAgent:
		return "r.kind = 'memory' AND r.owner_id = ?", []any{t.ID}, nil
	case domain.PurgeTeam:
		return "r.kind = 'team_memory' AND r.owner_id = ?", []any{t.ID}, nil
	case domain.PurgeProject:
		return "r.kind = 'project_memory' AND r.owner_id = ?", []any{t.ID}, nil
	case domain.PurgeRole:
		return "r.kind = 'role' AND r.owner_id = ?", []any{t.ID}, nil
	case domain.PurgeOrg:
		return "r.kind = 'org_memory'", nil, nil
	}
	return "", nil, fmt.Errorf("%w: unknown target %q", domain.ErrInvalidPurge, t.Kind)
}

type purgeCandidate struct {
	number  int
	created time.Time
	purged  bool
}

type purgeDoc struct {
	id     string
	exists bool
	revs   []purgeCandidate // ascending by number
}

// pick returns the numbers of the versions the rule purges. The current
// version of an existing document and versions already purged are never
// picked.
func (d *purgeDoc) pick(rule domain.PurgeRule) []int {
	var out []int
	for i, r := range d.revs {
		if r.purged || (d.exists && i == len(d.revs)-1) {
			continue
		}
		switch {
		case rule.Before != nil:
			if !r.created.Before(*rule.Before) {
				continue
			}
		case rule.KeepLast > 0:
			if i >= len(d.revs)-rule.KeepLast {
				continue
			}
		default:
			if !slices.Contains(rule.Revisions, r.number) {
				continue
			}
		}
		out = append(out, r.number)
	}
	return out
}

// PurgeDocumentRevisions removes the title and content of the picked
// versions. See domain.DocumentStore.
func (s *Store) PurgeDocumentRevisions(ctx context.Context, target domain.PurgeTarget, rule domain.PurgeRule, actor domain.Actor, dryRun bool) (domain.PurgeResult, error) {
	var res domain.PurgeResult
	if err := rule.Validate(); err != nil {
		return res, err
	}
	if len(rule.Revisions) > 0 && target.Kind != domain.PurgeDocument {
		return res, fmt.Errorf("%w: revisions needs a single document as target", domain.ErrInvalidPurge)
	}
	where, args, err := purgeScope(target)
	if err != nil {
		return res, err
	}
	err = s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		res = domain.PurgeResult{}
		rows, err := tx.QueryContext(ctx, policySQL(
			"SELECT r.document_id, r.number, r.created_at, r.purged_at IS NOT NULL, d.id IS NOT NULL "+
				"FROM document_revisions r LEFT JOIN documents d ON d.id = r.document_id WHERE "+where+
				" ORDER BY r.document_id, r.number"), args...)
		if err != nil {
			return fmt.Errorf("list revisions to purge: %w", err)
		}
		var docs []*purgeDoc
		for rows.Next() {
			var id string
			var c purgeCandidate
			var exists bool
			if err := rows.Scan(&id, &c.number, &c.created, &c.purged, &exists); err != nil {
				rows.Close()
				return fmt.Errorf("scan revision: %w", err)
			}
			if len(docs) == 0 || docs[len(docs)-1].id != id {
				docs = append(docs, &purgeDoc{id: id, exists: exists})
			}
			d := docs[len(docs)-1]
			d.revs = append(d.revs, c)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if len(rule.Revisions) > 0 {
			if len(docs) == 0 {
				return fmt.Errorf("%w: document %q", domain.ErrNotFound, target.ID)
			}
			d := docs[0]
			for _, n := range rule.Revisions {
				i := slices.IndexFunc(d.revs, func(r purgeCandidate) bool { return r.number == n })
				switch {
				case i < 0:
					return fmt.Errorf("%w: revision %d of document %q", domain.ErrNotFound, n, d.id)
				case d.exists && i == len(d.revs)-1:
					return fmt.Errorf("%w: version %d is the current version of the document; edit the document first", domain.ErrInvalidPurge, n)
				}
			}
		}
		now := time.Now().UTC()
		for _, d := range docs {
			picked := d.pick(rule)
			if len(picked) == 0 {
				continue
			}
			res.Documents++
			res.Revisions += len(picked)
			if dryRun {
				continue
			}
			for _, n := range picked {
				if _, err := tx.ExecContext(ctx, policySQL(
					"UPDATE document_revisions SET title = '', content = '', purged_at = ?, purged_by = ? WHERE document_id = ? AND number = ? AND purged_at IS NULL"),
					now, actor.Name(), d.id, n); err != nil {
					return fmt.Errorf("purge revision: %w", err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return domain.PurgeResult{}, err
	}
	if !dryRun && res.Revisions > 0 {
		s.afterPurge(ctx)
	}
	return res, nil
}
