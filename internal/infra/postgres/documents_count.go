// SPDX-License-Identifier: Apache-2.0
package postgres

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

import (
	"context"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
)

// CountMemory counts the memory documents of every owner by load.
func (s *Store) CountMemory(ctx context.Context) ([]domain.MemoryCount, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT kind, COALESCE(team_id, project_id, agent_id, ''), "+
			"SUM(CASE WHEN load_mode = 'reference' THEN 0 ELSE 1 END), "+
			"SUM(CASE WHEN load_mode = 'reference' THEN 1 ELSE 0 END) "+
			"FROM documents WHERE kind IN ('org_memory', 'team_memory', 'project_memory', 'memory') "+
			"GROUP BY 1, 2 ORDER BY 1, 2")
	if err != nil {
		return nil, fmt.Errorf("count memory: %w", err)
	}
	defer rows.Close()

	var counts []domain.MemoryCount
	for rows.Next() {
		var c domain.MemoryCount
		if err := rows.Scan(&c.Kind, &c.OwnerID, &c.Always, &c.Reference); err != nil {
			return nil, fmt.Errorf("scan memory count: %w", err)
		}
		counts = append(counts, c)
	}
	return counts, rows.Err()
}
