// SPDX-License-Identifier: Apache-2.0
package postgres

// This file is identical in the sqlite and postgres stores but for its package.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// GetAgentDeleteFence: see domain.AgentDeleteStore.
func (s *Store) GetAgentDeleteFence(ctx context.Context, agentID string) (*domain.AgentDeleteFence, error) {
	return getDeleteFence(ctx, s.db, agentID)
}

func getDeleteFence(ctx context.Context, q policyQuerier, agentID string) (*domain.AgentDeleteFence, error) {
	f := &domain.AgentDeleteFence{AgentID: agentID}
	var enrollments, drives string
	err := q.QueryRowContext(ctx, policySQL(`SELECT node_url, nexus_vm_id, enrollment_ids, drive_ids, requested_by, created_at
		FROM agent_delete_fences WHERE agent_id = ?`), agentID).
		Scan(&f.NodeURL, &f.NexusVMID, &enrollments, &drives, &f.RequestedBy, profileTime{&f.CreatedAt})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: deletion of agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get delete fence: %w", err)
	}
	if err := errors.Join(json.Unmarshal([]byte(enrollments), &f.EnrollmentIDs), json.Unmarshal([]byte(drives), &f.DriveIDs)); err != nil {
		return nil, fmt.Errorf("decode delete fence: %w", err)
	}
	return f, nil
}

// BeginAgentDelete: see domain.AgentDeleteStore.
func (s *Store) BeginAgentDelete(ctx context.Context, agentID, requestedBy string) (*domain.AgentDeleteFence, error) {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	// A write first, so that SQLite takes its write lock before any read.
	if err := bumpDirectory(ctx, tx); err != nil {
		return nil, err
	}
	// FOR UPDATE also waits for rows being added that refer to the agent, such
	// as a task or a replacement lock.
	agent, err := lockProvisioningAgent(ctx, tx, agentID, profileForUpdate)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
	}
	f, err := getDeleteFence(ctx, tx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		f, err = fenceAgentDelete(ctx, tx, agentID, requestedBy, agent)
	}
	if err != nil {
		return nil, err
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("commit delete fence: %w", err)
	}
	return f, nil
}

func fenceAgentDelete(ctx context.Context, tx *sql.Tx, agentID, requestedBy string, agent *provisioningAgent) (*domain.AgentDeleteFence, error) {
	now := time.Now().UTC().Truncate(time.Second)
	if err := checkAgentDeletable(ctx, tx, agentID); err != nil {
		return nil, err
	}
	// A wake holds the lock while it starts or creates a VM.
	var locks int
	if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agent_replacement_locks WHERE agent_id = ? AND expires_at > ?"),
		agentID, profileTS(now)).Scan(&locks); err != nil {
		return nil, fmt.Errorf("check replacement lock: %w", err)
	}
	if locks > 0 {
		return nil, fmt.Errorf("%w: agent is being woken or replaced", domain.ErrHasDependencies)
	}

	f := &domain.AgentDeleteFence{AgentID: agentID, NexusVMID: agent.vmID, EnrollmentIDs: []string{}, DriveIDs: []string{}, RequestedBy: requestedBy, CreatedAt: now}
	err := tx.QueryRowContext(ctx, policySQL("SELECT node_url FROM agent_wake_specs WHERE agent_id = ?"), agentID).Scan(&f.NodeURL)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the agent's node: %w", err)
	}
	if err := fenceAgentEnrollments(ctx, tx, agentID); err != nil {
		return nil, err
	}
	enrollments, err := listEnrollments(ctx, tx, "agent_id = ? AND status = 'revocation_pending'", agentID)
	if err != nil {
		return nil, err
	}
	for _, e := range enrollments {
		if e.Mode != domain.EnrollmentHostCSR || e.NodeRetired {
			continue
		}
		f.EnrollmentIDs = append(f.EnrollmentIDs, e.ID)
		if !slices.Contains(f.DriveIDs, e.DriveID) {
			f.DriveIDs = append(f.DriveIDs, e.DriveID)
		}
	}
	enrollmentIDs, err := json.Marshal(f.EnrollmentIDs)
	if err != nil {
		return nil, fmt.Errorf("encode delete fence: %w", err)
	}
	driveIDs, err := json.Marshal(f.DriveIDs)
	if err != nil {
		return nil, fmt.Errorf("encode delete fence: %w", err)
	}

	for _, step := range []struct {
		what, q string
		args    []any
	}{
		// The triggers of cleanup_fence refuse every change of a lease, also
		// the sweep of expired ones, so none may be left.
		{"end lease", "UPDATE agents SET assigned_role = NULL, current_project = NULL, current_workflow_id = NULL, lease_expires_at = NULL WHERE id = ?", []any{agentID}},
		{"drop pending replacements", "UPDATE agent_replacements SET state = 'failed', error = 'The agent is being deleted.', updated_at = ?, version = version + 1 WHERE agent_id = ? AND state = 'pending'", []any{profileTS(now), agentID}},
		// An expired lock can't be renewed any more either.
		{"drop expired lock", "DELETE FROM agent_replacement_locks WHERE agent_id = ?", []any{agentID}},
		{"fence agent", "INSERT INTO agent_delete_fences (agent_id, node_url, nexus_vm_id, enrollment_ids, drive_ids, requested_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{agentID, f.NodeURL, f.NexusVMID, string(enrollmentIDs), string(driveIDs), requestedBy, profileTS(now)}},
		// A conditional cleanup that has fenced the agent keeps its fence.
		{"fence agent", "UPDATE agents SET cleanup_fence = ? WHERE id = ? AND cleanup_fence = ''", []any{"delete:" + agentID, agentID}},
	} {
		if _, err := tx.ExecContext(ctx, policySQL(step.q), step.args...); err != nil {
			return nil, fmt.Errorf("%s: %w", step.what, err)
		}
	}
	return f, endIneligibleLeads(ctx, tx, agentID)
}
