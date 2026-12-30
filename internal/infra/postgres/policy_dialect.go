// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// policySQL rebinds '?' placeholders to PostgreSQL '$n' placeholders.
func policySQL(q string) string {
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func policyTS(t time.Time) any { return t.UTC() }

func policyBool(b bool) any { return b }

func parseTimeString(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func policySnapshotTxOptions() *sql.TxOptions {
	return &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
}

// Row locks order concurrent bundle transactions under READ COMMITTED.
const (
	policyForUpdate      = " FOR UPDATE"
	policyForNoKeyUpdate = " FOR NO KEY UPDATE"
	policyForShare       = " FOR SHARE"
)

// lockAgentsTable takes the table lock of an UPDATE of agents. Taken before any
// row lock, it makes tx wait for a guarded write (guardTables) while tx holds
// nothing that the guarded write may need.
func lockAgentsTable(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "LOCK TABLE agents IN ROW EXCLUSIVE MODE"); err != nil {
		return fmt.Errorf("lock agents table: %w", err)
	}
	return nil
}

// lockReferredAgent locks the agent's row (see lockAgent) before tx adds a row
// that refers to it. The foreign key alone locks it FOR KEY SHARE, and triggers
// then go on to update it: a FOR UPDATE that comes in between, as in
// FenceAgentCleanup, would deadlock with that. A missing agent is left to the
// foreign key to report.
func lockReferredAgent(ctx context.Context, tx *sql.Tx, agentID string) error {
	if err := lockAgent(ctx, tx, agentID); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	return nil
}

// agentReferrer runs each statement in a transaction of its own that first locks
// the agent that the statement refers to.
type agentReferrer struct {
	s       *Store
	agentID string
}

func (r agentReferrer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx, end, err := r.s.begin(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if err := lockReferredAgent(ctx, tx, r.agentID); err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return res, end.Commit()
}

// referringTo is for single statements that add a row that refers to the agent;
// with agentID "" they refer to none.
func (s *Store) referringTo(agentID string) provisioningExecer {
	if agentID == "" {
		return s.db
	}
	return agentReferrer{s, agentID}
}

// allowHandoffDelete lets tx delete the note with this version. The trigger
// handoff_delete_guard refuses other deletes, such as those of an older Hive
// during a rolling update.
func allowHandoffDelete(ctx context.Context, tx *sql.Tx, version string) error {
	if _, err := tx.ExecContext(ctx, "SELECT set_config('hive.handoff_version', $1, TRUE)", version); err != nil {
		return fmt.Errorf("allow the handoff delete: %w", err)
	}
	return nil
}

// invalidationPoll is how often a watch of the invalidation log looks for
// changes that another instance on this database made.
const invalidationPoll = time.Second
