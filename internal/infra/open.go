// SPDX-License-Identifier: Apache-2.0
package infra

import (
	"fmt"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/postgres"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
)

// IsPostgres reports whether Open uses PostgreSQL for dsn.
func IsPostgres(dsn string) bool {
	return strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://")
}

// Open auto-detects the database backend from the DSN and returns a Store.
//
// DSN formats:
//   - postgres://... or postgresql://... -> PostgreSQL
//   - Any file path or empty string      -> SQLite (empty = :memory:)
func Open(dsn string) (domain.Store, error) {
	if IsPostgres(dsn) {
		s, err := postgres.Open(dsn)
		if err != nil {
			return nil, fmt.Errorf("open postgres store: %w", err)
		}
		return s, nil
	}
	return sqlite.Open(dsn)
}
