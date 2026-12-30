// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

const documentCols = "id, kind, title, content, role_id, agent_id, team_id, project_id, author_id, updated_by, load_mode, created_at, updated_at, given_by, promoted_from"

func scanDocument(row interface{ Scan(dest ...any) error }) (*domain.Document, error) {
	var d domain.Document
	var roleID, agentID, teamID, projectID sql.NullString
	var promotedFrom string
	if err := row.Scan(&d.ID, &d.Kind, &d.Title, &d.Content, &roleID, &agentID, &teamID, &projectID,
		&d.AuthorID, &d.UpdatedBy, &d.Load, &d.CreatedAt, &d.UpdatedAt, &d.GivenBy, &promotedFrom); err != nil {
		return nil, err
	}
	d.RoleID, d.AgentID, d.TeamID, d.ProjectID = roleID.String, agentID.String, teamID.String, projectID.String
	var err error
	if d.PromotedFrom, err = domain.DecodeMemorySources(promotedFrom); err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Store) CreateDocument(ctx context.Context, d *domain.Document, actor domain.Actor) error {
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = now
	}
	load, err := domain.ParseDocumentLoad(string(d.Load))
	if err != nil {
		return err
	}
	if err := domain.ValidateDocumentLoad(d.Kind, load); err != nil {
		return err
	}
	d.Load = load
	if d.GivenBy != "" || len(d.PromotedFrom) > 0 {
		if err := domain.ValidateDocumentMarks(d.Kind, domain.DocumentMarks{GivenBy: &d.GivenBy, PromotedFrom: &d.PromotedFrom}); err != nil {
			return err
		}
	}
	promotedFrom, err := domain.EncodeMemorySources(d.PromotedFrom)
	if err != nil {
		return err
	}
	return s.withLiveTeamTx(ctx, d.TeamID, func(tx *sql.Tx) error {
		if d.AgentID != "" {
			if err := lockReferredAgent(ctx, tx, d.AgentID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO documents ("+documentCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
			d.ID, d.Kind, d.Title, d.Content, nullableString(d.RoleID), nullableString(d.AgentID), nullableString(d.TeamID),
			nullableString(d.ProjectID), d.AuthorID, d.UpdatedBy, d.Load, d.CreatedAt.UTC(), d.UpdatedAt.UTC(), d.GivenBy, promotedFrom)
		if err != nil {
			if d.ProjectID != "" && isForeignKeyViolation(err) {
				return fmt.Errorf("%w: project %q", domain.ErrNotFound, d.ProjectID)
			}
			return fmt.Errorf("insert document: %w", err)
		}
		return recordRevisions(ctx, tx, actor.Action(domain.RevisionCreate), actor, now, "d.id = ?", d.ID)
	})
}

func (s *Store) GetDocument(ctx context.Context, id string) (*domain.Document, error) {
	d, err := scanDocument(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+documentCols+" FROM documents WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	return d, nil
}

// documentMetaCols are the document columns without the content body.
const documentMetaCols = "id, kind, title, role_id, agent_id, team_id, project_id, author_id, updated_by, load_mode, created_at, updated_at"

// GetDocumentsMetaByIDs returns the documents among ids in a single query,
// without their content. Unknown ids are skipped; the order is unspecified.
func (s *Store) GetDocumentsMetaByIDs(ctx context.Context, ids []string) ([]*domain.Document, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return s.queryDocumentsMeta(ctx, "SELECT "+documentMetaCols+" FROM documents WHERE id IN ("+placeholders+")", args...)
}

// ListDocumentsMeta returns every document of kind (all kinds when kind is
// empty) without its content, most recently updated first, then by id.
func (s *Store) ListDocumentsMeta(ctx context.Context, kind domain.DocumentKind) ([]*domain.Document, error) {
	query, args := "SELECT "+documentMetaCols+" FROM documents", []any(nil)
	if kind != "" {
		query, args = query+" WHERE kind = ?", []any{kind}
	}
	// Sorted in Go by listNewestFirst: SQLite timestamps are text that does
	// not always sort chronologically.
	return s.listNewestFirst(s.queryDocumentsMeta(ctx, query, args...))
}

// queryDocumentsMeta runs a query selecting documentMetaCols.
func (s *Store) queryDocumentsMeta(ctx context.Context, query string, args ...any) ([]*domain.Document, error) {
	rows, err := s.db.QueryContext(ctx, policySQL(query), args...)
	if err != nil {
		return nil, fmt.Errorf("get documents: %w", err)
	}
	defer rows.Close()

	var docs []*domain.Document
	for rows.Next() {
		var d domain.Document
		var roleID, agentID, teamID, projectID sql.NullString
		if err := rows.Scan(&d.ID, &d.Kind, &d.Title, &roleID, &agentID, &teamID, &projectID,
			&d.AuthorID, &d.UpdatedBy, &d.Load, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		d.RoleID, d.AgentID, d.TeamID, d.ProjectID = roleID.String, agentID.String, teamID.String, projectID.String
		docs = append(docs, &d)
	}
	return docs, rows.Err()
}

// updateDocument applies u to document id if owned accepts it, and records a
// revision when that changes it.
func (s *Store) updateDocument(ctx context.Context, id string, u domain.DocumentUpdate, actor domain.Actor, owned func(*domain.Document) bool) error {
	return s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		cur, err := scanDocument(tx.QueryRowContext(ctx,
			policySQL("SELECT "+documentCols+" FROM documents WHERE id = ?"+profileForUpdate), id))
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !owned(cur)) {
			return fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
		}
		if err != nil {
			return fmt.Errorf("get document: %w", err)
		}
		load := cur.Load
		if u.Load != "" {
			if load, err = domain.ParseDocumentLoad(string(u.Load)); err != nil {
				return err
			}
			// Role documents are always loaded.
			if err := domain.ValidateDocumentLoad(cur.Kind, load); err != nil {
				return err
			}
		}
		updatedBy := cur.UpdatedBy
		if cur.Kind.IsSharedMemory() {
			updatedBy = cmp.Or(u.UpdatedBy, actor.Name())
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE documents SET title = ?, content = ?, load_mode = ?, updated_by = ?, updated_at = ? WHERE id = ?"),
			u.Title, u.Content, load, updatedBy, now, id); err != nil {
			return fmt.Errorf("update document: %w", err)
		}
		if u.Title == cur.Title && u.Content == cur.Content && load == cur.Load {
			return nil
		}
		return recordRevisions(ctx, tx, actor.Action(domain.RevisionUpdate), actor, now, "d.id = ?", id)
	})
}

func (s *Store) UpdateDocument(ctx context.Context, id string, u domain.DocumentUpdate, actor domain.Actor) error {
	return s.updateDocument(ctx, id, u, actor, func(*domain.Document) bool { return true })
}

func (s *Store) UpdateTeamMemory(ctx context.Context, teamID, id string, u domain.DocumentUpdate, actor domain.Actor) error {
	return s.updateDocument(ctx, id, u, actor, func(d *domain.Document) bool { return d.TeamID == teamID })
}

func (s *Store) UpdateSharedMemory(ctx context.Context, kind domain.DocumentKind, id string, u domain.DocumentUpdate, actor domain.Actor) error {
	return s.updateDocument(ctx, id, u, actor, func(d *domain.Document) bool { return d.Kind == kind })
}

func (s *Store) DeleteDocument(ctx context.Context, id string, actor domain.Actor) error {
	return s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		n, err := deleteDocuments(ctx, tx, actor, "d.id = ?", id)
		if err == nil && n == 0 {
			err = fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
		}
		return err
	})
}

// SetDocumentMarks changes the review marks of memory document id. See
// domain.DocumentStore.
func (s *Store) SetDocumentMarks(ctx context.Context, id string, m domain.DocumentMarks, actor domain.Actor) (*domain.Document, error) {
	var out *domain.Document
	err := s.withLiveTeamTx(ctx, "", func(tx *sql.Tx) error {
		cur, err := scanDocument(tx.QueryRowContext(ctx,
			policySQL("SELECT "+documentCols+" FROM documents WHERE id = ?"+profileForUpdate), id))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
		}
		if err != nil {
			return fmt.Errorf("get document: %w", err)
		}
		if err := domain.ValidateDocumentMarks(cur.Kind, m); err != nil {
			return err
		}
		givenBy, sources := cur.GivenBy, cur.PromotedFrom
		if m.GivenBy != nil {
			givenBy = *m.GivenBy
		}
		if m.PromotedFrom != nil {
			sources = *m.PromotedFrom
		}
		oldSources, err := domain.EncodeMemorySources(cur.PromotedFrom)
		if err != nil {
			return err
		}
		newSources, err := domain.EncodeMemorySources(sources)
		if err != nil {
			return err
		}
		if givenBy == cur.GivenBy && newSources == oldSources {
			out = cur
			return nil
		}
		updatedBy := cur.UpdatedBy
		if cur.Kind.IsSharedMemory() {
			updatedBy = actor.Name()
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE documents SET given_by = ?, promoted_from = ?, updated_by = ?, updated_at = ? WHERE id = ?"),
			givenBy, newSources, updatedBy, now, id); err != nil {
			return fmt.Errorf("update document marks: %w", err)
		}
		if err := recordRevisions(ctx, tx, actor.Action(domain.RevisionUpdate), actor, now, "d.id = ?", id); err != nil {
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

// memoryOwnerCol is the documents column naming the owner of memory of kind;
// "" for organization memory.
func memoryOwnerCol(kind domain.DocumentKind) (string, error) {
	switch kind {
	case domain.DocumentKindMemory:
		return "agent_id", nil
	case domain.DocumentKindTeamMemory:
		return "team_id", nil
	case domain.DocumentKindProjectMemory:
		return "project_id", nil
	case domain.DocumentKindOrgMemory:
		return "", nil
	}
	return "", fmt.Errorf("list memory: %q is not a memory kind", kind)
}

// ListMemoryOf returns the memory documents of kind held by ownerIDs. See
// domain.DocumentStore.
func (s *Store) ListMemoryOf(ctx context.Context, kind domain.DocumentKind, ownerIDs []string) ([]*domain.Document, error) {
	col, err := memoryOwnerCol(kind)
	if err != nil {
		return nil, err
	}
	if ownerIDs != nil && (col == "" || len(ownerIDs) == 0) {
		return nil, nil
	}
	query, args := "SELECT "+documentCols+" FROM documents WHERE kind = ?", []any{kind}
	if ownerIDs != nil {
		query += " AND " + col + " IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(ownerIDs)), ", ") + ")"
		for _, id := range ownerIDs {
			args = append(args, id)
		}
	}
	rows, err := s.db.QueryContext(ctx, policySQL(query+" ORDER BY title, id"), args...)
	if err != nil {
		return nil, fmt.Errorf("list memory: %w", err)
	}
	defer rows.Close()
	var docs []*domain.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

func (s *Store) ListRoleDocuments(ctx context.Context, roleID string) ([]*domain.Document, error) {
	return s.listDocuments(ctx, "role_id", roleID)
}

func (s *Store) ListAgentMemory(ctx context.Context, agentID string) ([]*domain.Document, error) {
	return s.listDocuments(ctx, "agent_id", agentID)
}

func (s *Store) ListTeamMemory(ctx context.Context, teamID string) ([]*domain.Document, error) {
	return s.listNewestFirst(s.listDocuments(ctx, "team_id", teamID))
}

func (s *Store) ListProjectMemory(ctx context.Context, projectID string) ([]*domain.Document, error) {
	return s.listNewestFirst(s.listDocuments(ctx, "project_id", projectID))
}

func (s *Store) ListOrgMemory(ctx context.Context) ([]*domain.Document, error) {
	return s.listNewestFirst(s.listDocuments(ctx, "kind", string(domain.DocumentKindOrgMemory)))
}

// listNewestFirst sorts listed documents most recently updated first. Sorted
// here because SQLite stores timestamps as text that does not always sort
// chronologically.
func (s *Store) listNewestFirst(docs []*domain.Document, err error) ([]*domain.Document, error) {
	if err != nil {
		return nil, err
	}
	slices.SortFunc(docs, func(a, b *domain.Document) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	return docs, nil
}

// listDocuments returns the documents whose column col is value, by title.
func (s *Store) listDocuments(ctx context.Context, col, value string) ([]*domain.Document, error) {
	rows, err := s.db.QueryContext(ctx,
		policySQL("SELECT "+documentCols+" FROM documents WHERE "+col+" = ? ORDER BY title"), value)
	if err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	defer rows.Close()

	var docs []*domain.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

func (s *Store) LookupDocumentByOwnerAndTitle(ctx context.Context, ownerID, title string) (*domain.Document, error) {
	d, err := scanDocument(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+documentCols+" FROM documents WHERE (role_id = ? OR agent_id = ?) AND title = ?"),
		ownerID, ownerID, title))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: document titled %q for owner %q", domain.ErrNotFound, title, ownerID)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup document by owner and title: %w", err)
	}
	return d, nil
}
