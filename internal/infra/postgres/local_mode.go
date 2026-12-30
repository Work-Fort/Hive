// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores; only the dialect hooks differ.

const localModeCols = "issuer, jwks_url, audience, human_sub, worker_prefix, worker_team_id"

// policyInitialized relies on every policy change bumping the revision, which
// starts at 1, so that an emptied policy still counts.
func policyInitialized(ctx context.Context, q policyQuerier) (bool, error) {
	var found bool
	if err := q.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM local_mode)
		     OR EXISTS (SELECT 1 FROM policy_meta WHERE revision > 1)
		     OR EXISTS (SELECT 1 FROM policy_rules)
		     OR EXISTS (SELECT 1 FROM policy_groups)`).Scan(boolScan{&found}); err != nil {
		return false, fmt.Errorf("check for an initialized policy: %w", err)
	}
	return found, nil
}

func (s *Store) PolicyInitialized(ctx context.Context) (bool, error) {
	return policyInitialized(ctx, s.db)
}

func (s *Store) GetLocalMode(ctx context.Context) (*domain.LocalMode, error) {
	var m domain.LocalMode
	err := s.db.QueryRowContext(ctx, "SELECT "+localModeCols+" FROM local_mode WHERE id = 1").
		Scan(&m.Issuer, &m.JWKSURL, &m.Audience, &m.HumanSub, &m.WorkerPrefix, &m.WorkerTeamID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: local mode settings", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get local mode settings: %w", err)
	}
	return &m, nil
}

func (s *Store) ImportLocalSeed(ctx context.Context, seed *domain.LocalSeed, beforeCommit func() error) error {
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		// Hold the policy row, like the directory one, so that concurrent
		// importers and policy writers wait for each other.
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE policy_meta SET updated_at = ? WHERE id = 1"), policyTS(time.Now())); err != nil {
			return fmt.Errorf("lock policy: %w", err)
		}
		done, err := policyInitialized(ctx, tx)
		if err != nil {
			return err
		}
		if done {
			return domain.ErrAlreadyInitialized
		}

		if err := insertTeam(ctx, tx, seed.Team); err != nil {
			return err
		}
		for _, a := range seed.Agents {
			if err := insertAgent(ctx, tx, a); err != nil {
				return err
			}
		}
		for i := range seed.Rules {
			if err := insertPolicyRule(ctx, tx, &seed.Rules[i]); err != nil {
				return err
			}
		}
		for _, k := range seed.Keys {
			if err := insertAPIKey(ctx, tx, k); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			policySQL("INSERT INTO local_mode (id, "+localModeCols+", initialized_at) VALUES (1, ?, ?, ?, ?, ?, ?, ?)"),
			seed.Issuer, seed.JWKSURL, seed.Audience, seed.HumanSub, seed.WorkerPrefix, seed.WorkerTeamID,
			policyTS(time.Now())); err != nil {
			return fmt.Errorf("insert local mode settings: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE policy_meta SET revision = revision + 1 WHERE id = 1"); err != nil {
			return fmt.Errorf("bump policy revision: %w", err)
		}
		if beforeCommit != nil {
			return beforeCommit()
		}
		return nil
	}, policyInvalidation())
}

func (s *Store) ChangePrincipalGrants(ctx context.Context, principal string, plan func(*domain.PolicySnapshot, []*domain.APIKey) (*domain.GrantChange, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin grants tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	// Hold the policy row before reading, so that policy writers wait.
	if _, err := tx.ExecContext(ctx,
		policySQL("UPDATE policy_meta SET updated_at = ? WHERE id = 1"), policyTS(time.Now())); err != nil {
		return fmt.Errorf("lock policy: %w", err)
	}
	snap := &domain.PolicySnapshot{}
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM policy_meta WHERE id = 1").Scan(&snap.Revision); err != nil {
		return fmt.Errorf("get policy revision: %w", err)
	}
	if snap.Groups, err = listPolicyGroups(ctx, tx); err != nil {
		return err
	}
	if snap.Rules, err = listPolicyRules(ctx, tx); err != nil {
		return err
	}
	keys, err := lockAPIKeys(ctx, tx, principal)
	if err != nil {
		return err
	}

	change, err := plan(snap, keys)
	if err != nil || change.Empty() {
		return err // rolls back, so nothing was written
	}
	for id, scopes := range change.KeyScopes {
		b, err := json.Marshal(scopes)
		if err != nil {
			return fmt.Errorf("marshal scopes: %w", err)
		}
		res, err := tx.ExecContext(ctx,
			policySQL("UPDATE api_keys SET scopes = ? WHERE id = ? AND principal = ? AND revoked_at IS NULL"), string(b), id, principal)
		if err != nil {
			return fmt.Errorf("update api key scopes: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: active api key %q", domain.ErrNotFound, id)
		}
	}
	if change.UpdateRule != nil {
		if err := updatePolicyRule(ctx, tx, change.UpdateRule); err != nil {
			return err
		}
	}
	if change.CreateRule != nil {
		if err := insertPolicyRule(ctx, tx, change.CreateRule); err != nil {
			return err
		}
	}
	var events []domain.AuthzInvalidation
	if change.UpdateRule != nil || change.CreateRule != nil {
		events = append(events, policyInvalidation())
		if _, err := tx.ExecContext(ctx, "UPDATE policy_meta SET revision = revision + 1 WHERE id = 1"); err != nil {
			return fmt.Errorf("bump policy revision: %w", err)
		}
	}
	if err := s.commitInvalidating(ctx, tx, tx, events...); err != nil {
		return fmt.Errorf("commit grants: %w", err)
	}
	return nil
}

// lockAPIKeys reads principal's keys and keeps them from being revoked until
// the transaction ends.
func lockAPIKeys(ctx context.Context, tx *sql.Tx, principal string) ([]*domain.APIKey, error) {
	rows, err := tx.QueryContext(ctx,
		policySQL("SELECT "+apiKeyCols+" FROM api_keys WHERE principal = ? ORDER BY created_at, id"+policyForUpdate), principal)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()
	var out []*domain.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) CreateAPIKeyWithAgent(ctx context.Context, k *domain.APIKey, a *domain.Agent) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if err := lockDirectory(ctx, tx); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx,
		policySQL("SELECT EXISTS (SELECT 1 FROM agents WHERE id = ?)"), a.ID).Scan(boolScan{&exists}); err != nil {
		return fmt.Errorf("look up agent: %w", err)
	}
	var events []domain.AuthzInvalidation
	if !exists {
		events = append(events, memberInvalidation(a.TeamID, a.ID))
		if err := bumpDirectory(ctx, tx); err != nil {
			return err
		}
		if err := insertAgent(ctx, tx, a); err != nil {
			return err
		}
	} else if a.Runtime != "" {
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE agents SET runtime = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND runtime <> ?"),
			a.Runtime, a.ID, a.Runtime); err != nil {
			return fmt.Errorf("update agent runtime: %w", err)
		}
	}
	if err := insertAPIKey(ctx, tx, k); err != nil {
		return err
	}
	if err := s.commitInvalidating(ctx, tx, end, events...); err != nil {
		return fmt.Errorf("commit api key: %w", err)
	}
	return nil
}
