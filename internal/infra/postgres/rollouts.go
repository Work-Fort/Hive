// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/rollouts.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const rolloutCols = "id, state, account, model, preset, scope, team_id, actor, message, confirmed, version, created_at, updated_at, finished_at, auto"

const rolloutAgentCols = "rollout_id, agent_id, position, agent_name, team_id, action, status, reason, from_account, from_model, to_model, prev_profile, prev_saved, replacement_id, updated_at, hold_check, hold_id, to_revision, pending_since"

// rolloutSpec is the stored form of a previous profile.
type rolloutSpec struct {
	Account  string                `json:"account,omitempty"`
	Preset   string                `json:"preset,omitempty"`
	Model    string                `json:"model,omitempty"`
	Settings map[string]any        `json:"settings,omitempty"`
	Routing  *domain.RoutingPolicy `json:"routing,omitempty"`
}

// toSpec returns the domain profile spec.
func (r rolloutSpec) toSpec() *domain.ProfileSpec {
	spec := &domain.ProfileSpec{Account: r.Account, Preset: r.Preset, Model: r.Model, Settings: r.Settings}
	if r.Routing != nil {
		spec.Routing = *r.Routing
	}
	return spec
}

func scanRollout(row interface{ Scan(dest ...any) error }) (*domain.AccountRollout, error) {
	var r domain.AccountRollout
	if err := row.Scan(&r.ID, &r.State, &r.Account, &r.Model, &r.Preset, &r.Scope, &r.TeamID, &r.Actor, &r.Message, &r.Confirmed,
		&r.Version, replacementTime{&r.CreatedAt}, replacementTime{&r.UpdatedAt}, replacementTime{&r.FinishedAt}, &r.Auto); err != nil {
		return nil, err
	}
	return &r, nil
}

func scanRolloutAgent(row interface{ Scan(dest ...any) error }) (*domain.RolloutAgent, error) {
	var a domain.RolloutAgent
	var prev sql.NullString
	if err := row.Scan(&a.RolloutID, &a.AgentID, &a.Position, &a.AgentName, &a.TeamID, &a.Action, &a.Status, &a.Reason,
		&a.FromAccount, &a.FromModel, &a.ToModel, &prev, &a.PrevSaved, &a.ReplacementID, replacementTime{&a.UpdatedAt}, &a.HoldCheck, &a.HoldID, &a.ToRevision, replacementTime{&a.PendingSince}); err != nil {
		return nil, err
	}
	if prev.Valid {
		var spec rolloutSpec
		if json.Unmarshal([]byte(prev.String), &spec) != nil {
			return nil, fmt.Errorf("rollout %s agent %s: prev_profile is corrupt", a.RolloutID, a.AgentID)
		}
		a.PrevProfile = spec.toSpec()
	}
	return &a, nil
}

func encodePrevProfile(p *domain.ProfileSpec) (any, error) {
	if p == nil {
		return nil, nil
	}
	stored := rolloutSpec{Account: p.Account, Preset: p.Preset, Model: p.Model, Settings: p.Settings}
	if !p.Routing.IsZero() {
		routing := p.Routing
		stored.Routing = &routing
	}
	b, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("encode prev_profile: %w", err)
	}
	return string(b), nil
}

// CreateAccountRollout stores r and its agents in one transaction.
func (s *Store) CreateAccountRollout(ctx context.Context, r *domain.AccountRollout) error {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, profileQ(
		`INSERT INTO account_rollouts (id, state, account, model, preset, scope, team_id, actor, message, confirmed, version, created_at, updated_at, auto)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`),
		r.ID, string(r.State), r.Account, r.Model, r.Preset, string(r.Scope), r.TeamID, r.Actor, r.Message, r.Confirmed, profileTS(now), profileTS(now), r.Auto)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.ErrRolloutActive
		}
		return fmt.Errorf("create account rollout: %w", err)
	}
	for _, a := range r.Agents {
		prev, err := encodePrevProfile(a.PrevProfile)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, profileQ(
			`INSERT INTO account_rollout_agents (`+rolloutAgentCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			r.ID, a.AgentID, a.Position, a.AgentName, a.TeamID, string(a.Action), string(a.Status), a.Reason,
			a.FromAccount, a.FromModel, a.ToModel, prev, a.PrevSaved, a.ReplacementID, profileTS(now), a.HoldCheck, a.HoldID, a.ToRevision, replacementTS(a.PendingSince))
		if err != nil {
			return fmt.Errorf("create account rollout agent: %w", err)
		}
		a.RolloutID, a.UpdatedAt = r.ID, now
	}
	if err := tx.Commit(); err != nil {
		if isUniqueViolation(err) {
			return domain.ErrRolloutActive
		}
		return fmt.Errorf("commit account rollout: %w", err)
	}
	r.Version, r.CreatedAt, r.UpdatedAt = 1, now, now
	return nil
}

func (s *Store) rolloutAgents(ctx context.Context, r *domain.AccountRollout) error {
	rows, err := s.db.QueryContext(ctx, profileQ("SELECT "+rolloutAgentCols+" FROM account_rollout_agents WHERE rollout_id = ? ORDER BY position, agent_id"), r.ID)
	if err != nil {
		return fmt.Errorf("list account rollout agents: %w", err)
	}
	defer rows.Close()
	r.Agents = []*domain.RolloutAgent{}
	for rows.Next() {
		a, err := scanRolloutAgent(rows)
		if err != nil {
			return fmt.Errorf("scan account rollout agent: %w", err)
		}
		r.Agents = append(r.Agents, a)
	}
	return rows.Err()
}

func (s *Store) getRollout(ctx context.Context, where string, args ...any) (*domain.AccountRollout, error) {
	r, err := scanRollout(s.db.QueryRowContext(ctx, profileQ("SELECT "+rolloutCols+" FROM account_rollouts WHERE "+where), args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: account rollout", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get account rollout: %w", err)
	}
	if err := s.rolloutAgents(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

// GetAccountRollout returns the rollout with its agents.
func (s *Store) GetAccountRollout(ctx context.Context, id string) (*domain.AccountRollout, error) {
	return s.getRollout(ctx, "id = ?", id)
}

// GetActiveAccountRollout returns the running, paused or cancelling rollout.
func (s *Store) GetActiveAccountRollout(ctx context.Context) (*domain.AccountRollout, error) {
	return s.getRollout(ctx, "state IN ('running', 'paused', 'cancelling') ORDER BY created_at DESC LIMIT 1")
}

// ListAccountRollouts returns rollouts without their agents, newest first.
func (s *Store) ListAccountRollouts(ctx context.Context, limit int) ([]*domain.AccountRollout, error) {
	rows, err := s.db.QueryContext(ctx, profileQ("SELECT "+rolloutCols+" FROM account_rollouts ORDER BY created_at DESC, id DESC LIMIT ?"), limit)
	if err != nil {
		return nil, fmt.Errorf("list account rollouts: %w", err)
	}
	defer rows.Close()
	out := []*domain.AccountRollout{}
	for rows.Next() {
		r, err := scanRollout(rows)
		if err != nil {
			return nil, fmt.Errorf("scan account rollout: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateAccountRollout saves the rollout's own fields if nobody else changed it.
func (s *Store) UpdateAccountRollout(ctx context.Context, r *domain.AccountRollout) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, profileQ(
		`UPDATE account_rollouts SET state = ?, message = ?, finished_at = ?, updated_at = ?, version = version + 1
		 WHERE id = ? AND version = ?`),
		string(r.State), r.Message, replacementTS(r.FinishedAt), profileTS(now), r.ID, r.Version)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.ErrRolloutActive
		}
		return fmt.Errorf("update account rollout: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: rollout %s changed", domain.ErrRolloutConflict, r.ID)
	}
	r.Version++
	r.UpdatedAt = now
	return nil
}

// UpdateRolloutAgent saves one agent of a rollout.
func (s *Store) UpdateRolloutAgent(ctx context.Context, a *domain.RolloutAgent) error {
	prev, err := encodePrevProfile(a.PrevProfile)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, profileQ(
		`UPDATE account_rollout_agents SET status = ?, reason = ?, to_model = ?, prev_profile = ?, prev_saved = ?, replacement_id = ?, updated_at = ?, hold_check = ?, hold_id = ?, to_revision = ?, pending_since = ?
		 WHERE rollout_id = ? AND agent_id = ?`),
		string(a.Status), a.Reason, a.ToModel, prev, a.PrevSaved, a.ReplacementID, profileTS(now), a.HoldCheck, a.HoldID,
		a.ToRevision, replacementTS(a.PendingSince), a.RolloutID, a.AgentID)
	if err != nil {
		return fmt.Errorf("update account rollout agent: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: agent %q of rollout %s", domain.ErrNotFound, a.AgentID, a.RolloutID)
	}
	a.UpdatedAt = now
	return nil
}

// ListPendingRolloutAgents returns the agent's pending entries of every
// rollout, finished ones included, oldest first.
func (s *Store) ListPendingRolloutAgents(ctx context.Context, agentID string) ([]*domain.RolloutAgent, error) {
	rows, err := s.db.QueryContext(ctx, profileQ("SELECT "+rolloutAgentCols+" FROM account_rollout_agents WHERE agent_id = ? AND status = ? ORDER BY updated_at, rollout_id"),
		agentID, string(domain.RolloutAgentPending))
	if err != nil {
		return nil, fmt.Errorf("list pending account rollout agents: %w", err)
	}
	defer rows.Close()
	var out []*domain.RolloutAgent
	for rows.Next() {
		a, err := scanRolloutAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
