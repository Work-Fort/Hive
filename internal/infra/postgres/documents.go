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

const documentCols = "id, kind, title, content, role_id, agent_id, team_id, project_id, author_id, updated_by, load_mode, created_at, updated_at"

func scanDocument(row interface{ Scan(dest ...any) error }) (*domain.Document, error) {
	var d domain.Document
	var roleID, agentID, teamID, projectID sql.NullString
	if err := row.Scan(&d.ID, &d.Kind, &d.Title, &d.Content, &roleID, &agentID, &teamID, &projectID,
		&d.AuthorID, &d.UpdatedBy, &d.Load, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return nil, err
	}
	d.RoleID, d.AgentID, d.TeamID, d.ProjectID = roleID.String, agentID.String, teamID.String, projectID.String
	return &d, nil
}

func (s *Store) CreateDocument(ctx context.Context, d *domain.Document) error {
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
	return s.withLiveTeamTx(ctx, d.TeamID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO documents ("+documentCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
			d.ID, d.Kind, d.Title, d.Content, nullableString(d.RoleID), nullableString(d.AgentID), nullableString(d.TeamID),
			nullableString(d.ProjectID), d.AuthorID, d.UpdatedBy, d.Load, d.CreatedAt.UTC(), d.UpdatedAt.UTC())
		if err != nil {
			if d.ProjectID != "" && isForeignKeyViolation(err) {
				return fmt.Errorf("%w: project %q", domain.ErrNotFound, d.ProjectID)
			}
			return fmt.Errorf("insert document: %w", err)
		}
		return nil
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

// execDocument runs a statement that must affect document id.
func (s *Store) execDocument(ctx context.Context, action, id, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, policySQL(query), args...)
	if err != nil {
		return fmt.Errorf("%s document: %w", action, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
	}
	return nil
}

func (s *Store) UpdateDocument(ctx context.Context, id, title, content string) error {
	return s.execDocument(ctx, "update", id,
		"UPDATE documents SET title = ?, content = ?, updated_at = ? WHERE id = ?",
		title, content, time.Now().UTC(), id)
}

func (s *Store) UpdateTeamMemory(ctx context.Context, teamID, id, title, content, updatedBy string) error {
	return s.execDocument(ctx, "update", id,
		"UPDATE documents SET title = ?, content = ?, updated_by = ?, updated_at = ? WHERE id = ? AND team_id = ?",
		title, content, updatedBy, time.Now().UTC(), id, teamID)
}

func (s *Store) UpdateSharedMemory(ctx context.Context, kind domain.DocumentKind, id, title, content, updatedBy string) error {
	return s.execDocument(ctx, "update", id,
		"UPDATE documents SET title = ?, content = ?, updated_by = ?, updated_at = ? WHERE id = ? AND kind = ?",
		title, content, updatedBy, time.Now().UTC(), id, kind)
}

func (s *Store) SetDocumentLoad(ctx context.Context, id string, load domain.DocumentLoad) error {
	load, err := domain.ParseDocumentLoad(string(load))
	if err != nil {
		return err
	}
	// Role documents are always loaded; the kind check keeps them so.
	return s.execDocument(ctx, "update", id,
		"UPDATE documents SET load_mode = ? WHERE id = ? AND (? = 'always' OR kind <> 'role')", load, id, load)
}

func (s *Store) DeleteDocument(ctx context.Context, id string) error {
	return s.execDocument(ctx, "delete", id, "DELETE FROM documents WHERE id = ?", id)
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
