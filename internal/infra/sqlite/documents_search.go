// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// SearchMemory full-text searches memory documents with FTS5, ranking title
// matches above content matches (bm25).
func (s *Store) SearchMemory(ctx context.Context, q domain.MemorySearch) ([]domain.MemorySearchHit, error) {
	terms := domain.SearchTerms(q.Query)
	if len(terms) == 0 {
		return nil, nil
	}
	// Every term must match, as a whole (stemmed) word or as a prefix.
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = fmt.Sprintf(`("%s" OR "%s"*)`, t, t)
	}
	where, args := memorySearchFilter(q, "d.")
	query := "SELECT d.id, d.kind, d.title, d.role_id, d.agent_id, d.team_id, d.project_id, d.author_id, d.updated_by, " +
		"d.load_mode, d.created_at, d.updated_at, snippet(documents_fts, 2, '**', '**', '…', 24) " +
		"FROM documents_fts JOIN documents d ON d.id = documents_fts.doc_id " +
		"WHERE documents_fts MATCH ?" + where +
		" ORDER BY bm25(documents_fts, 0.0, 10.0, 1.0), d.id LIMIT ?"
	args = append([]any{strings.Join(parts, " AND ")}, args...)
	args = append(args, memorySearchLimit(q.Limit))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("search memory: %w", err)
	}
	defer rows.Close()

	var hits []domain.MemorySearchHit
	for rows.Next() {
		var h domain.MemorySearchHit
		d := &h.Document
		var roleID, agentID, teamID, projectID sql.NullString
		if err := rows.Scan(&d.ID, &d.Kind, &d.Title, &roleID, &agentID, &teamID, &projectID,
			&d.AuthorID, &d.UpdatedBy, &d.Load, &d.CreatedAt, &d.UpdatedAt, &h.Snippet); err != nil {
			return nil, fmt.Errorf("scan memory search hit: %w", err)
		}
		d.RoleID, d.AgentID, d.TeamID, d.ProjectID = roleID.String, agentID.String, teamID.String, projectID.String
		hits = append(hits, h)
	}
	return hits, rows.Err()
}
