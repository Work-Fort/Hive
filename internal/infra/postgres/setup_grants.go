// SPDX-License-Identifier: Apache-2.0
package postgres

import (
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
//
// Every writer locks setup_grants_meta, after the directory if it needs that
// too, so issuing, disabling and revoking exclude each other.

const setupRuleCols = `r.service_principal, r.operation, r.state, r.directory_epoch, r.opt_in_after_seq, r.cutoff_digest,
	r.suspension_reason, r.revision, r.updated_by_id, r.updated_by_username, r.updated_by_kind, r.updated_at,
	(SELECT COUNT(*) FROM setup_grants g
		WHERE g.service_principal = r.service_principal AND g.operation = r.operation AND g.state = 'ACTIVE')`

func scanSetupRule(row interface{ Scan(dest ...any) error }) (*domain.SetupGrantRule, error) {
	var r domain.SetupGrantRule
	err := row.Scan(&r.ServicePrincipal, &r.Operation, &r.State, &r.Cutoff.Epoch, &r.Cutoff.AfterSeq, &r.Cutoff.Digest,
		&r.Suspension, &r.Revision, &r.UpdatedBy.ID, &r.UpdatedBy.Username, &r.UpdatedBy.Kind, tsScan{&r.UpdatedAt}, &r.ActiveGrants)
	return &r, err
}

const setupGrantCols = `service_principal, operation, team_id, state, rule_revision, issued_at,
	revoked_at, revoked_by_id, revoked_by_username, revoked_by_kind`

func scanSetupGrant(row interface{ Scan(dest ...any) error }) (*domain.SetupGrant, error) {
	var g domain.SetupGrant
	var state string
	err := row.Scan(&g.ServicePrincipal, &g.Operation, &g.TeamID, &state, &g.RuleRevision, tsScan{&g.IssuedAt},
		tsScan{&g.RevokedAt}, &g.RevokedBy.ID, &g.RevokedBy.Username, &g.RevokedBy.Kind)
	// Whatever isn't ACTIVE allows nothing.
	g.Revoked = state != "ACTIVE"
	return &g, err
}

// getSetupRule returns nil when the operation was never enabled.
func getSetupRule(ctx context.Context, q policyQuerier, principal, operation string) (*domain.SetupGrantRule, error) {
	r, err := scanSetupRule(q.QueryRowContext(ctx, policySQL("SELECT "+setupRuleCols+
		" FROM setup_grant_rules r WHERE r.service_principal = ? AND r.operation = ?"), principal, operation))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setup grant rule: %w", err)
	}
	return r, nil
}

// getSetupGrant returns nil when the grant was never issued.
func getSetupGrant(ctx context.Context, q policyQuerier, k domain.SetupGrantKey) (*domain.SetupGrant, error) {
	g, err := scanSetupGrant(q.QueryRowContext(ctx, policySQL("SELECT "+setupGrantCols+
		" FROM setup_grants WHERE service_principal = ? AND operation = ? AND team_id = ?"), k.ServicePrincipal, k.Operation, k.TeamID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setup grant: %w", err)
	}
	return g, nil
}

// lockSetupGrants makes tx the only writer of rules and grants, and returns the
// revision of the rules.
func lockSetupGrants(ctx context.Context, tx *sql.Tx) (int64, error) {
	var rev int64
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM setup_grants_meta WHERE id = 1"+profileForUpdate).Scan(&rev); err != nil {
		return 0, fmt.Errorf("lock setup grants: %w", err)
	}
	return rev, nil
}

func setSetupGrantsRevision(ctx context.Context, tx *sql.Tx, rev int64) error {
	if _, err := tx.ExecContext(ctx, policySQL("UPDATE setup_grants_meta SET revision = ? WHERE id = 1"), rev); err != nil {
		return fmt.Errorf("bump setup grants revision: %w", err)
	}
	return nil
}

// withSetupGrantsTx runs fn as the only writer. withDirectory also keeps teams
// from being created or deleted meanwhile.
func (s *Store) withSetupGrantsTx(ctx context.Context, withDirectory bool, fn func(tx *sql.Tx, revision int64) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	if withDirectory {
		if err := lockDirectory(ctx, tx); err != nil {
			return err
		}
	}
	rev, err := lockSetupGrants(ctx, tx)
	if err != nil {
		return err
	}
	if err := fn(tx, rev); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit setup grants: %w", err)
	}
	return nil
}

func (s *Store) ListSetupGrantRules(ctx context.Context) ([]domain.SetupGrantRule, int64, error) {
	tx, err := s.db.BeginTx(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, 0, fmt.Errorf("begin setup grants snapshot: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	var rev int64
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM setup_grants_meta WHERE id = 1").Scan(&rev); err != nil {
		return nil, 0, fmt.Errorf("get setup grants revision: %w", err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+setupRuleCols+" FROM setup_grant_rules r ORDER BY r.service_principal, r.operation")
	if err != nil {
		return nil, 0, fmt.Errorf("list setup grant rules: %w", err)
	}
	defer rows.Close()
	var out []domain.SetupGrantRule
	for rows.Next() {
		r, err := scanSetupRule(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan setup grant rule: %w", err)
		}
		out = append(out, *r)
	}
	return out, rev, rows.Err()
}

// replaySetupChange returns the stored answer of c, or nil.
func replaySetupChange(ctx context.Context, tx *sql.Tx, c domain.SetupGrantChange) ([]byte, error) {
	var hash, response string
	err := tx.QueryRowContext(ctx, policySQL("SELECT request_hash, response FROM setup_grant_requests WHERE caller = ? AND idempotency_key = ?"),
		c.Caller, c.IdempotencyKey).Scan(&hash, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setup grant request: %w", err)
	}
	if hash != c.RequestHash {
		return nil, domain.ErrIdempotencyConflict
	}
	return []byte(response), nil
}

// changeSetupRules runs a change of rules. change returns whether the rule of an
// operation has to be saved, after setting it to its new state; the rule is nil
// when there is none yet.
func (s *Store) changeSetupRules(ctx context.Context, withDirectory bool, c domain.SetupGrantChange, answer domain.SetupGrantAnswer,
	change func(tx *sql.Tx, operation string, r *domain.SetupGrantRule) (*domain.SetupGrantRule, error),
) (raw []byte, replayed bool, err error) {
	err = s.withSetupGrantsTx(ctx, withDirectory, func(tx *sql.Tx, rev int64) error {
		old, err := replaySetupChange(ctx, tx, c)
		if err != nil || old != nil {
			raw, replayed = old, old != nil
			return err
		}
		if c.BaseRevision != nil && *c.BaseRevision != rev {
			return domain.ErrSetupRulesStale
		}
		now, next := time.Now().UTC(), rev
		for _, op := range c.Operations {
			r, err := getSetupRule(ctx, tx, c.ServicePrincipal, op)
			if err != nil {
				return err
			}
			if r, err = change(tx, op, r); err != nil {
				return err
			}
			if r == nil {
				continue
			}
			next = rev + 1
			r.Revision, r.UpdatedBy, r.UpdatedAt = next, c.By, now
			if err := saveSetupRule(ctx, tx, r); err != nil {
				return err
			}
		}
		if next != rev {
			if err := setSetupGrantsRevision(ctx, tx, next); err != nil {
				return err
			}
		}
		rules := make([]domain.SetupGrantRule, 0, len(c.Operations))
		for _, op := range c.Operations {
			r, err := getSetupRule(ctx, tx, c.ServicePrincipal, op)
			if err != nil {
				return err
			}
			if r != nil {
				rules = append(rules, *r)
			}
		}
		if raw, err = answer(rules, next); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, policySQL(
			"INSERT INTO setup_grant_requests (caller, idempotency_key, request_hash, response, created_at) VALUES (?, ?, ?, ?, ?)"),
			c.Caller, c.IdempotencyKey, c.RequestHash, string(raw), policyTS(now)); err != nil {
			return fmt.Errorf("save setup grant request: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return raw, replayed, nil
}

func saveSetupRule(ctx context.Context, tx *sql.Tx, r *domain.SetupGrantRule) error {
	if _, err := tx.ExecContext(ctx, policySQL(`INSERT INTO setup_grant_rules (service_principal, operation, state, directory_epoch,
			opt_in_after_seq, cutoff_digest, suspension_reason, revision, updated_by_id, updated_by_username, updated_by_kind, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (service_principal, operation) DO UPDATE SET state = excluded.state, directory_epoch = excluded.directory_epoch,
			opt_in_after_seq = excluded.opt_in_after_seq, cutoff_digest = excluded.cutoff_digest,
			suspension_reason = excluded.suspension_reason, revision = excluded.revision, updated_by_id = excluded.updated_by_id,
			updated_by_username = excluded.updated_by_username, updated_by_kind = excluded.updated_by_kind, updated_at = excluded.updated_at`),
		r.ServicePrincipal, r.Operation, string(r.State), r.Cutoff.Epoch, r.Cutoff.AfterSeq, r.Cutoff.Digest, string(r.Suspension),
		r.Revision, r.UpdatedBy.ID, r.UpdatedBy.Username, r.UpdatedBy.Kind, policyTS(r.UpdatedAt)); err != nil {
		return fmt.Errorf("save setup grant rule: %w", err)
	}
	return nil
}

func (s *Store) EnableSetupGrants(ctx context.Context, c domain.SetupGrantChange, answer domain.SetupGrantAnswer) ([]byte, bool, error) {
	return s.changeSetupRules(ctx, true, c, answer, func(tx *sql.Tx, op string, r *domain.SetupGrantRule) (*domain.SetupGrantRule, error) {
		if r != nil && r.State == domain.SetupRuleEnabled {
			return nil, nil
		}
		// No team can be created before the commit, so all operations of the
		// request get the same cutoff.
		tip, err := readTeamHistoryTip(ctx, tx, "")
		if err != nil {
			return nil, err
		}
		cutoff, err := (&domain.SetupHistoryDirectory{Epoch: tip.Epoch, Watermark: tip.Watermark, Digest: tip.WatermarkDigest}).Cutoff()
		if err != nil {
			return nil, err
		}
		return &domain.SetupGrantRule{ServicePrincipal: c.ServicePrincipal, Operation: op, State: domain.SetupRuleEnabled, Cutoff: cutoff}, nil
	})
}

func (s *Store) DisableSetupGrants(ctx context.Context, c domain.SetupGrantChange, answer domain.SetupGrantAnswer) ([]byte, bool, error) {
	return s.changeSetupRules(ctx, false, c, answer, func(_ *sql.Tx, _ string, r *domain.SetupGrantRule) (*domain.SetupGrantRule, error) {
		if r == nil || r.State == domain.SetupRuleDisabled {
			return nil, nil
		}
		r.State, r.Suspension = domain.SetupRuleDisabled, ""
		return r, nil
	})
}

func (s *Store) HasSetupGrantPath(ctx context.Context, principal, operation string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, policySQL(`SELECT
		(SELECT COUNT(*) FROM setup_grant_rules WHERE service_principal = ? AND operation = ? AND state = 'ENABLED') +
		(SELECT COUNT(*) FROM setup_grants WHERE service_principal = ? AND operation = ? AND state = 'ACTIVE')`),
		principal, operation, principal, operation).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("look for setup grants: %w", err)
	}
	return n > 0, nil
}

// txSetupHistory is the team creation history as a transaction sees it.
type txSetupHistory struct{ tx *sql.Tx }

func (h txSetupHistory) Directory(ctx context.Context) (*domain.SetupHistoryDirectory, error) {
	tip, err := readTeamHistoryTip(ctx, h.tx, "")
	if err != nil {
		return nil, err
	}
	out := &domain.SetupHistoryDirectory{Epoch: tip.Epoch, Watermark: tip.Watermark, Digest: tip.WatermarkDigest}
	rows, err := h.tx.QueryContext(ctx,
		"SELECT id, COALESCE(created_seq, 0), COALESCE(creation_history_digest, '') FROM teams WHERE deleted_at IS NULL")
	if err != nil {
		return nil, fmt.Errorf("list team creation history: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t domain.SetupHistoryTeam
		if err := rows.Scan(&t.ID, &t.Seq, &t.Digest); err != nil {
			return nil, fmt.Errorf("scan team creation history: %w", err)
		}
		out.Teams = append(out.Teams, t)
	}
	return out, rows.Err()
}

func (h txSetupHistory) Checkpoint(ctx context.Context, seq int64) (*domain.TeamCreationCheckpoint, error) {
	return readTeamCheckpoint(ctx, h.tx, seq)
}

func (s *Store) IssueSetupGrant(ctx context.Context, k domain.SetupGrantKey) (out domain.SetupGrantOutcome, err error) {
	// Most calls find their grant, and need no lock.
	if rule, err := openSetupRule(ctx, s.db, k); err != nil || rule == nil {
		return out, err
	}
	denied := false
	err = s.withSetupGrantsTx(ctx, true, func(tx *sql.Tx, rev int64) error {
		rule, err := openSetupRule(ctx, tx, k)
		if err != nil || rule == nil {
			return err
		}
		proof, err := domain.ProveSetupGrant(ctx, txSetupHistory{tx}, rule.Cutoff, k.TeamID)
		if err != nil {
			return err
		}
		out, denied, err = settleSetupGrant(ctx, tx, rev, k, rule.Cutoff, proof)
		return err
	})
	if err == nil && denied {
		// Only now, so that a suspension is committed.
		err = domain.ErrDelegationDenied
	}
	return out, err
}

// openSetupRule returns the rule that may issue k. It returns nil when k is
// active already, and ErrDelegationDenied when k was revoked or no rule is on.
func openSetupRule(ctx context.Context, q policyQuerier, k domain.SetupGrantKey) (*domain.SetupGrantRule, error) {
	g, err := getSetupGrant(ctx, q, k)
	if err != nil {
		return nil, err
	}
	if g != nil {
		if g.Revoked {
			return nil, domain.ErrDelegationDenied
		}
		return nil, nil
	}
	r, err := getSetupRule(ctx, q, k.ServicePrincipal, k.Operation)
	if err != nil {
		return nil, err
	}
	if r == nil || r.State != domain.SetupRuleEnabled {
		return nil, domain.ErrDelegationDenied
	}
	return r, nil
}

// settleSetupGrant saves what proof, made for a rule with this cutoff, says: it
// issues k or suspends the rule. tx holds the lock of the rules, whose revision
// is rev. It changes nothing when the rule isn't on with that cutoff any more or
// k was revoked.
func settleSetupGrant(ctx context.Context, tx *sql.Tx, rev int64, k domain.SetupGrantKey, cutoff domain.SetupGrantCutoff, proof domain.SetupGrantProof) (out domain.SetupGrantOutcome, denied bool, err error) {
	if proof.Refused {
		return out, true, nil
	}
	rule, err := openSetupRule(ctx, tx, k)
	if errors.Is(err, domain.ErrDelegationDenied) {
		return out, true, nil
	}
	if err != nil || rule == nil {
		return out, false, err
	}
	if rule.Cutoff != cutoff {
		return out, true, nil
	}
	now := time.Now().UTC()
	if proof.Suspend != "" {
		rule.State, rule.Suspension = domain.SetupRuleSuspended, proof.Suspend
		rule.Revision, rule.UpdatedBy, rule.UpdatedAt = rev+1, domain.SetupGrantActor{}, now
		if err := saveSetupRule(ctx, tx, rule); err != nil {
			return out, true, err
		}
		out.Suspended = proof.Suspend
		return out, true, setSetupGrantsRevision(ctx, tx, rev+1)
	}
	if _, err := tx.ExecContext(ctx, policySQL(
		"INSERT INTO setup_grants (service_principal, operation, team_id, state, rule_revision, issued_at) VALUES (?, ?, ?, 'ACTIVE', ?, ?)"),
		k.ServicePrincipal, k.Operation, k.TeamID, rule.Revision, policyTS(now)); err != nil {
		return out, true, fmt.Errorf("issue setup grant: %w", err)
	}
	out.Issued = true
	return out, false, nil
}

func (s *Store) ListSetupGrants(ctx context.Context, f domain.SetupGrantFilter) ([]domain.SetupGrant, error) {
	where, args := []string{"(service_principal, operation, team_id) > (?, ?, ?)"}, []any{f.After.ServicePrincipal, f.After.Operation, f.After.TeamID}
	for _, m := range []struct{ col, value string }{
		{"service_principal", f.ServicePrincipal}, {"operation", f.Operation}, {"team_id", f.TeamID},
	} {
		if m.value != "" {
			where, args = append(where, m.col+" = ?"), append(args, m.value)
		}
	}
	if !f.IncludeRevoked {
		where = append(where, "state = 'ACTIVE'")
	}
	rows, err := s.db.QueryContext(ctx, policySQL("SELECT "+setupGrantCols+" FROM setup_grants WHERE "+strings.Join(where, " AND ")+
		" ORDER BY service_principal, operation, team_id LIMIT ?"), append(args, f.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("list setup grants: %w", err)
	}
	defer rows.Close()
	var out []domain.SetupGrant
	for rows.Next() {
		g, err := scanSetupGrant(rows)
		if err != nil {
			return nil, fmt.Errorf("scan setup grant: %w", err)
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

const revokeSetupGrants = `UPDATE setup_grants SET state = 'REVOKED', revoked_at = ?, revoked_by_id = ?, revoked_by_username = ?, revoked_by_kind = ?
	WHERE state = 'ACTIVE' AND service_principal = ?`

func (s *Store) RevokeSetupGrant(ctx context.Context, k domain.SetupGrantKey, by domain.SetupGrantActor) (g *domain.SetupGrant, changed bool, err error) {
	err = s.withSetupGrantsTx(ctx, false, func(tx *sql.Tx, _ int64) error {
		res, err := tx.ExecContext(ctx, policySQL(revokeSetupGrants+" AND operation = ? AND team_id = ?"),
			policyTS(time.Now()), by.ID, by.Username, by.Kind, k.ServicePrincipal, k.Operation, k.TeamID)
		if err != nil {
			return fmt.Errorf("revoke setup grant: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("revoke setup grant: %w", err)
		}
		changed = n > 0
		if g, err = getSetupGrant(ctx, tx, k); err == nil && g == nil {
			return fmt.Errorf("%w: setup grant", domain.ErrNotFound)
		}
		return err
	})
	return g, changed, err
}

func (s *Store) BulkRevokeSetupGrants(ctx context.Context, principal string, operations, teamIDs []string, allTeams bool, by domain.SetupGrantActor) (n int64, err error) {
	if len(operations) == 0 || allTeams == (len(teamIDs) > 0) {
		return 0, fmt.Errorf("%w: name the operations, and either teams or all teams", domain.ErrInvalidSetupGrant)
	}
	query, args := revokeSetupGrants, []any{policyTS(time.Now()), by.ID, by.Username, by.Kind, principal}
	in := func(col string, values []string) {
		query += " AND " + col + " IN (" + strings.Join(slices.Repeat([]string{"?"}, len(values)), ", ") + ")"
		for _, v := range values {
			args = append(args, v)
		}
	}
	in("operation", operations)
	if !allTeams {
		in("team_id", teamIDs)
	}
	err = s.withSetupGrantsTx(ctx, false, func(tx *sql.Tx, _ int64) error {
		res, err := tx.ExecContext(ctx, policySQL(query), args...)
		if err != nil {
			return fmt.Errorf("revoke setup grants: %w", err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}
