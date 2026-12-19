// SPDX-License-Identifier: Apache-2.0
package postgres

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

import (
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// maxMemorySearchLimit caps the hits a memory search returns.
const maxMemorySearchLimit = 1000

func memorySearchLimit(limit int) int {
	if limit <= 0 || limit > maxMemorySearchLimit {
		return maxMemorySearchLimit
	}
	return limit
}

// memorySearchFilter returns the " AND ..." conditions (with "?"
// placeholders) limiting a memory search to q's kinds and owner, on the
// documents table aliased by prefix.
func memorySearchFilter(q domain.MemorySearch, prefix string) (string, []any) {
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = []domain.DocumentKind{domain.DocumentKindOrgMemory, domain.DocumentKindTeamMemory,
			domain.DocumentKindProjectMemory, domain.DocumentKindMemory}
	}
	var b strings.Builder
	var args []any
	b.WriteString(" AND " + prefix + "kind IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(kinds)), ", ") + ")")
	for _, k := range kinds {
		args = append(args, string(k))
	}
	if q.OwnerID != "" {
		b.WriteString(" AND (" + prefix + "team_id = ? OR " + prefix + "project_id = ? OR " + prefix + "agent_id = ?)")
		args = append(args, q.OwnerID, q.OwnerID, q.OwnerID)
	}
	return b.String(), args
}
