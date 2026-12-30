// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// guardTables are the tables that domain.GuardReader reads. SHARE ROW
// EXCLUSIVE lets others read them but not write them, whatever code path or
// process the write comes from, and lets one guarded write run at a time.
const guardTables = `policy_groups, policy_group_members, policy_rules, policy_meta,
	policy_bundles, policy_bundle_assignments, policy_bundles_meta,
	directory_meta, teams, team_members, projects, project_handle_holders, project_leads,
	agents, restricted_agent_ids, roles, agent_roles, user_roles, team_roles, oidc_principals, api_keys`

// guardLockTimeout is how long a guarded write waits for a lock while it holds
// others. It is below PostgreSQL's deadlock_timeout (1s), so when it and
// another writer wait for each other, it lets go before PostgreSQL would abort
// one of them. guardLockAttempts bounds the retries.
const (
	guardLockTimeout  = 250 * time.Millisecond
	guardLockAttempts = 40
)

// beginGuardedWrite starts a transaction that holds the guard's tables. It is
// READ COMMITTED, so what it reads after locking includes every write that it
// waited for.
func (s *Store) beginGuardedWrite(ctx context.Context) (*sql.Tx, error) {
	for attempt := 1; ; attempt++ {
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return nil, err
		}
		err = lockGuardTables(ctx, tx)
		if err == nil {
			return tx, nil
		}
		_ = tx.Rollback()
		if !isLockTimeout(err) || attempt == guardLockAttempts {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10*time.Millisecond + rand.N(20*time.Millisecond)): //nolint:gosec // jitter
		}
	}
}

func lockGuardTables(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL lock_timeout = %d", guardLockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("limit lock waits: %w", err)
	}
	// Like every directory writer, take the directory row first: writers lock
	// it with SELECT FOR UPDATE, which the table lock does not hold back.
	if err := lockDirectory(ctx, tx); err != nil {
		return err
	}
	// Bundle writers likewise lock the bundles revision before they write
	// their tables. No writer but this one takes both rows.
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM policy_bundles_meta WHERE id = 1"+policyForUpdate); err != nil {
		return fmt.Errorf("lock bundles revision: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "LOCK TABLE "+guardTables+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return fmt.Errorf("lock guard tables: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout TO DEFAULT"); err != nil {
		return fmt.Errorf("reset lock waits: %w", err)
	}
	return nil
}

// isLockTimeout reports whether err is lock_not_available (SQLSTATE 55P03).
func isLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}
