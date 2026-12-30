// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/wake_specs.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// GetAgentWakeSpec returns the agent's wake spec.
func (s *Store) GetAgentWakeSpec(ctx context.Context, agentID string) (*domain.AgentWakeSpec, error) {
	w := &domain.AgentWakeSpec{AgentID: agentID}
	var shares, drives, tags, env string
	err := s.db.QueryRowContext(ctx, profileQ(
		`SELECT node_url, node_id, vm_name, state_drive, secrets_drive, secrets_drive_read_only, shares, drives, network_id,
		   cores, memory_gib, root_size, tags, runs_as, env, restart_policy, max_idle_minutes, max_duration_minutes,
		   stopped_ttl_sec, allow_root, allow_root_reason, updated_by, created_at, updated_at
		 FROM agent_wake_specs WHERE agent_id = ?`), agentID).
		Scan(&w.NodeURL, &w.NodeID, &w.VMName, &w.StateDrive, &w.SecretsDrive, &w.SecretsDriveReadOnly, &shares, &drives, &w.NetworkID,
			&w.Cores, &w.MemoryGiB, &w.RootSize, &tags, &w.RunsAs, &env, &w.RestartPolicy, &w.MaxIdleMinutes, &w.MaxDurationMinutes,
			&w.StoppedTTLSec, &w.AllowRoot, &w.AllowRootReason, &w.UpdatedBy, profileTime{&w.CreatedAt}, profileTime{&w.UpdatedAt})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: wake spec of agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get agent wake spec: %w", err)
	}
	// Never wrap the decoder's errors: they can quote the input.
	if json.Unmarshal([]byte(shares), &w.Shares) != nil || json.Unmarshal([]byte(drives), &w.Drives) != nil ||
		json.Unmarshal([]byte(tags), &w.Tags) != nil ||
		json.Unmarshal([]byte(env), &w.Env) != nil {
		return nil, fmt.Errorf("wake spec of agent %s is corrupt", agentID)
	}
	return w, nil
}

// PutAgentWakeSpec creates or replaces the agent's wake spec.
func (s *Store) PutAgentWakeSpec(ctx context.Context, w *domain.AgentWakeSpec) error {
	if err := putWakeSpec(ctx, s.referringTo(w.AgentID), w); err != nil {
		return err
	}
	got, err := s.GetAgentWakeSpec(ctx, w.AgentID)
	if err != nil {
		return err
	}
	w.CreatedAt, w.UpdatedAt = got.CreatedAt, got.UpdatedAt
	return nil
}

// putWakeSpec sets w's times as for a new spec.
func putWakeSpec(ctx context.Context, q provisioningExecer, w *domain.AgentWakeSpec) error {
	enc := func(v any) (string, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return "", errors.New("encode wake spec")
		}
		return string(b), nil
	}
	if w.Shares == nil {
		w.Shares = []string{}
	}
	if w.Drives == nil {
		w.Drives = []domain.WakeDrive{}
	}
	if w.Tags == nil {
		w.Tags = []string{}
	}
	if w.Env == nil {
		w.Env = map[string]string{}
	}
	shares, err := enc(w.Shares)
	if err != nil {
		return err
	}
	drives, err := enc(w.Drives)
	if err != nil {
		return err
	}
	tags, err := enc(w.Tags)
	if err != nil {
		return err
	}
	env, err := enc(w.Env)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = q.ExecContext(ctx, profileQ(
		`INSERT INTO agent_wake_specs (agent_id, node_url, node_id, vm_name, state_drive, secrets_drive, secrets_drive_read_only,
		   shares, drives, network_id, cores, memory_gib, root_size, tags, runs_as, env, restart_policy, max_idle_minutes,
		   max_duration_minutes, stopped_ttl_sec, allow_root, allow_root_reason, updated_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (agent_id) DO UPDATE SET node_url = excluded.node_url, node_id = excluded.node_id,
		   vm_name = excluded.vm_name, state_drive = excluded.state_drive, secrets_drive = excluded.secrets_drive,
		   secrets_drive_read_only = excluded.secrets_drive_read_only, shares = excluded.shares, drives = excluded.drives,
		   network_id = excluded.network_id, cores = excluded.cores, memory_gib = excluded.memory_gib,
		   root_size = excluded.root_size, tags = excluded.tags, runs_as = excluded.runs_as, env = excluded.env,
		   restart_policy = excluded.restart_policy, max_idle_minutes = excluded.max_idle_minutes,
		   max_duration_minutes = excluded.max_duration_minutes, stopped_ttl_sec = excluded.stopped_ttl_sec,
		   allow_root = excluded.allow_root, allow_root_reason = excluded.allow_root_reason,
		   updated_by = excluded.updated_by, updated_at = excluded.updated_at`),
		w.AgentID, w.NodeURL, w.NodeID, w.VMName, w.StateDrive, w.SecretsDrive, w.SecretsDriveReadOnly,
		shares, drives, w.NetworkID, w.Cores, w.MemoryGiB, w.RootSize, tags, w.RunsAs, env, w.RestartPolicy, w.MaxIdleMinutes,
		w.MaxDurationMinutes, w.StoppedTTLSec, w.AllowRoot, w.AllowRootReason, w.UpdatedBy, profileTS(now), profileTS(now))
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: agent %q", domain.ErrNotFound, w.AgentID)
		}
		// Never wrap the driver's error: it can quote the environment.
		return errors.New("put agent wake spec failed")
	}
	w.CreatedAt, w.UpdatedAt = now, now
	return nil
}

// SetAgentWakeSpecShares changes only the shares of the agent's wake spec.
func (s *Store) SetAgentWakeSpecShares(ctx context.Context, agentID string, shares []string, actor string) error {
	if shares == nil {
		shares = []string{}
	}
	b, err := json.Marshal(shares)
	if err != nil {
		return errors.New("encode wake spec")
	}
	res, err := s.db.ExecContext(ctx, profileQ("UPDATE agent_wake_specs SET shares = ?, updated_by = ?, updated_at = ? WHERE agent_id = ?"),
		string(b), actor, profileTS(time.Now()), agentID)
	if err != nil {
		return fmt.Errorf("set agent wake spec shares: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: wake spec of agent %q", domain.ErrNotFound, agentID)
	}
	return nil
}

// DeleteAgentWakeSpec deletes the agent's wake spec.
func (s *Store) DeleteAgentWakeSpec(ctx context.Context, agentID string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM agent_wake_specs WHERE agent_id = ?"), agentID)
	if err != nil {
		return fmt.Errorf("delete agent wake spec: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: wake spec of agent %q", domain.ErrNotFound, agentID)
	}
	return nil
}
