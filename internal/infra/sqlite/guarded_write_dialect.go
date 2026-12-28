// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
)

// beginGuardedWrite starts a transaction that writes at once, which takes
// SQLite's only write lock: the store's own writers wait for its single
// connection, and those of other processes for the lock.
func (s *Store) beginGuardedWrite(ctx context.Context) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE directory_meta SET revision = revision WHERE id = 1"); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("take the write lock: %w", err)
	}
	return tx, nil
}
