// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// SearchMemory full-text searches memory documents with the search_vector
// column (title weighted above content), best ts_rank first.
func (s *Store) SearchMemory(ctx context.Context, q domain.MemorySearch) ([]domain.MemorySearchHit, error) {
	terms := domain.SearchTerms(q.Query)
	if len(terms) == 0 {
		return nil, nil
	}
	// Every term must match as a (stemmed) prefix. Terms hold only letters
	// and digits, so they cannot inject tsquery operators.
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = t + ":*"
	}
	where, args := memorySearchFilter(q, "d.")
	// The headline is computed in the outer query, only for the hits kept.
	query := "WITH q AS (SELECT to_tsquery('english', ?) AS query), hits AS (" +
		"SELECT d.id, d.kind, d.title, d.content, d.role_id, d.agent_id, d.team_id, d.project_id, d.author_id, " +
		"d.updated_by, d.load_mode, d.created_at, d.updated_at, ts_rank(d.search_vector, q.query) AS rank " +
		"FROM documents d, q WHERE d.search_vector @@ q.query" + where +
		" ORDER BY rank DESC, d.id LIMIT ?) " +
		"SELECT id, kind, title, role_id, agent_id, team_id, project_id, author_id, updated_by, load_mode, created_at, updated_at, " +
		"ts_headline('english', content, q.query, 'StartSel=**, StopSel=**, MaxWords=30, MinWords=10, MaxFragments=1, FragmentDelimiter=\" … \"') " +
		"FROM hits, q ORDER BY rank DESC, id"
	args = append([]any{strings.Join(parts, " & ")}, args...)
	args = append(args, memorySearchLimit(q.Limit))
	rows, err := s.db.QueryContext(ctx, policySQL(query), args...)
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
