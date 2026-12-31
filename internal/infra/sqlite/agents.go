// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const agentBaseCols = "id, name, team_id, model, runtime, assigned_role, current_project, current_workflow_id, lease_expires_at, created_at, updated_at, lead_id, nexus_vm_id, tool_set, project"

const agentCols = agentBaseCols + ", enabled, switch_step, switch_now, switch_revision, switch_error, switch_changed_by, switch_changed_at, switch_version, access_state, access_reason, access_changed_by, access_changed_at"

func scanAgent(row interface {
	Scan(dest ...any) error
}) (*domain.Agent, error) {
	var a domain.Agent
	var role, project, workflowID sql.NullString
	var leaseExpires sql.NullTime
	var leadID, nexusVMID, toolSet, agentProject sql.NullString
	if err := row.Scan(
		&a.ID, &a.Name, &a.TeamID, &a.Model, &a.Runtime,
		&role, &project, &workflowID, &leaseExpires,
		&a.CreatedAt, &a.UpdatedAt, &leadID, &nexusVMID, &toolSet, &agentProject,
		&a.Switch.Enabled, &a.Switch.Step, &a.Switch.Now, &a.Switch.TargetRevision, &a.Switch.Error, &a.Switch.ChangedBy, replacementTime{&a.Switch.ChangedAt}, &a.Switch.Version,
		&a.Access.State, &a.Access.Reason, &a.Access.ChangedBy, replacementTime{&a.Access.ChangedAt},
	); err != nil {
		return nil, err
	}
	a.NexusVMID, a.ToolSet, a.Project = nexusVMID.String, toolSet.String, agentProject.String
	if leadID.Valid {
		a.LeadID = leadID.String
	}
	if role.Valid {
		a.AssignedRole = role.String
	}
	if project.Valid {
		a.CurrentProject = project.String
	}
	if workflowID.Valid {
		a.CurrentWorkflowID = workflowID.String
	}
	if leaseExpires.Valid {
		a.LeaseExpiresAt = leaseExpires.Time.UTC()
	}
	return &a, nil
}

func toNullable(a *domain.Agent) (any, any, any, any) {
	var role, project, workflowID any
	var leaseExpires any
	if a.AssignedRole != "" {
		role = a.AssignedRole
	}
	if a.CurrentProject != "" {
		project = a.CurrentProject
	}
	if a.CurrentWorkflowID != "" {
		workflowID = a.CurrentWorkflowID
	}
	if !a.LeaseExpiresAt.IsZero() {
		leaseExpires = a.LeaseExpiresAt.UTC()
	}
	return role, project, workflowID, leaseExpires
}

func (s *Store) CreateAgent(ctx context.Context, a *domain.Agent) error {
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error { return insertAgent(ctx, tx, a) }, memberInvalidation(a.TeamID, a.ID))
}

// insertAgent requires a transaction that bumps the directory revision, as the
// new agent is an effective member of its primary team.
func insertAgent(ctx context.Context, tx *sql.Tx, a *domain.Agent) error {
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = now
	}
	a.Switch = domain.AgentSwitch{Enabled: true, Step: domain.SwitchOn}
	a.Access = domain.AgentAccess{State: domain.AgentAccessActive}
	role, project, workflowID, leaseExpires := toNullable(a)

	if err := requireLiveTeam(ctx, tx, a.TeamID); err != nil {
		return err
	}
	if err := validateLead(ctx, tx, a.ID, a.LeadID); err != nil {
		return err
	}
	if err := requireProject(ctx, tx, a.Project); err != nil {
		return err
	}
	if err := requireNoOldCredential(ctx, tx, a.ID); err != nil {
		return err
	}
	if err := requireNoWorkerCertificate(ctx, tx, a.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		"INSERT INTO agents ("+agentBaseCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		a.ID, a.Name, a.TeamID, a.Model, a.Runtime, role, project, workflowID, leaseExpires, a.CreatedAt.UTC(), a.UpdatedAt.UTC(), nullableString(a.LeadID), nullableString(a.NexusVMID), nullableString(a.ToolSet), nullableString(a.Project))
	if err != nil {
		if isUniqueViolation(err) {
			if strings.Contains(err.Error(), "nexus_vm_id") {
				return fmt.Errorf("%w: another agent has nexus_vm_id %q", domain.ErrAlreadyExists, a.NexusVMID)
			}
			return fmt.Errorf("%w: agent %q", domain.ErrAlreadyExists, a.Name)
		}
		if a.ToolSet != "" && isForeignKeyViolation(err) {
			return fmt.Errorf("%w: tool set %q", domain.ErrNotFound, a.ToolSet)
		}
		return fmt.Errorf("insert agent: %w", err)
	}
	return forgetRestrictedAgent(ctx, tx, a.ID)
}

func (s *Store) GetAgent(ctx context.Context, id string) (*domain.Agent, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+agentCols+" FROM agents WHERE id = ?", id)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get agent: %w", err)
	}
	return a, nil
}

func (s *Store) ListAgents(ctx context.Context, teamID string) ([]*domain.Agent, error) {
	var rows *sql.Rows
	var err error

	if teamID != "" {
		rows, err = s.db.QueryContext(ctx,
			"SELECT "+agentCols+" FROM agents WHERE team_id = ? ORDER BY name", teamID)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT "+agentCols+" FROM agents ORDER BY name")
	}
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	defer rows.Close()

	var agents []*domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent: %w", err)
		}
		agents = append(agents, a)
	}
	return agents, rows.Err()
}

func (s *Store) UpdateAgent(ctx context.Context, a *domain.Agent) error {
	role, project, workflowID, leaseExpires := toNullable(a)

	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback()
	if err := lockDirectory(ctx, tx); err != nil {
		return err
	}
	var oldTeam, oldName string
	err = tx.QueryRowContext(ctx, "SELECT team_id, name FROM agents WHERE id = ?", a.ID).Scan(&oldTeam, &oldName)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: agent %q", domain.ErrNotFound, a.ID)
	}
	if err != nil {
		return fmt.Errorf("get agent: %w", err)
	}
	if a.TeamID != oldTeam {
		if err := bumpDirectory(ctx, tx); err != nil {
			return err
		}
		if err := requireLiveTeam(ctx, tx, a.TeamID); err != nil {
			return err
		}
	}
	if err := validateLead(ctx, tx, a.ID, a.LeadID); err != nil {
		return err
	}
	if err := requireProject(ctx, tx, a.Project); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		"UPDATE agents SET name = ?, team_id = ?, model = ?, runtime = ?, assigned_role = ?, current_project = ?, current_workflow_id = ?, lease_expires_at = ?, lead_id = ?, nexus_vm_id = ?, tool_set = ?, project = ?, updated_at = datetime('now') WHERE id = ?",
		a.Name, a.TeamID, a.Model, a.Runtime, role, project, workflowID, leaseExpires, nullableString(a.LeadID), nullableString(a.NexusVMID), nullableString(a.ToolSet), nullableString(a.Project), a.ID)
	if err != nil {
		if isUniqueViolation(err) {
			if strings.Contains(err.Error(), "nexus_vm_id") {
				return fmt.Errorf("%w: another agent has nexus_vm_id %q", domain.ErrAlreadyExists, a.NexusVMID)
			}
			return fmt.Errorf("%w: agent %q", domain.ErrAlreadyExists, a.Name)
		}
		if a.ToolSet != "" && isForeignKeyViolation(err) {
			return fmt.Errorf("%w: tool set %q", domain.ErrNotFound, a.ToolSet)
		}
		return fmt.Errorf("update agent: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: agent %q", domain.ErrNotFound, a.ID)
	}
	var events []domain.AuthzInvalidation
	if a.Name != oldName {
		// Bundle assignments go by agent name too.
		events = append(events, policyInvalidation())
	}
	if a.TeamID != oldTeam {
		events = append(events, memberInvalidation(oldTeam, a.ID), memberInvalidation(a.TeamID, a.ID))
		if err := endIneligibleLeads(ctx, tx, a.ID); err != nil {
			return err
		}
	}
	return s.commitInvalidating(ctx, tx, end, events...)
}

// requireProject returns ErrNotFound when name is set but names no project.
// Checked up front because SQLite does not say which foreign key failed.
func requireProject(ctx context.Context, tx *sql.Tx, name string) error {
	if name == "" {
		return nil
	}
	var id string
	err := tx.QueryRowContext(ctx, policySQL("SELECT id FROM projects WHERE name = ?"), name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: project %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return fmt.Errorf("get project: %w", err)
	}
	return nil
}

// nullableString maps "" to SQL NULL.
func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// maxLeadDepth bounds the ancestor walk in validateLead as a defensive guard
// against pre-existing corrupt data; real org charts are far shallower.
const maxLeadDepth = 1024

// validateLead checks that leadID (when set) names an existing agent, is not
// agentID itself, and that making agentID report to leadID would not create
// a cycle in the lead_id hierarchy. Cross-team leads are allowed.
func validateLead(ctx context.Context, tx *sql.Tx, agentID, leadID string) error {
	if leadID == "" {
		return nil
	}
	if leadID == agentID {
		return fmt.Errorf("%w: agent %q cannot be its own lead", domain.ErrCycleDetected, agentID)
	}
	visited := map[string]struct{}{}
	cur := leadID
	for depth := 0; cur != ""; depth++ {
		if cur == agentID {
			return fmt.Errorf("%w: agent %q is an ancestor of lead %q", domain.ErrCycleDetected, agentID, leadID)
		}
		if _, seen := visited[cur]; seen || depth > maxLeadDepth {
			return fmt.Errorf("%w: lead chain above %q contains a cycle", domain.ErrCycleDetected, leadID)
		}
		visited[cur] = struct{}{}
		var next sql.NullString
		err := tx.QueryRowContext(ctx, "SELECT lead_id FROM agents WHERE id = ?", cur).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			if cur == leadID {
				return fmt.Errorf("%w: lead agent %q", domain.ErrNotFound, leadID)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("walk lead chain: %w", err)
		}
		cur = next.String
	}
	return nil
}

func (s *Store) DeleteAgent(ctx context.Context, id string, actor domain.Actor) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback()
	if err := deleteAgentTx(ctx, tx, id, actor); err != nil {
		return err
	}
	return s.commitInvalidating(ctx, tx, end, agentInvalidation(id))
}

// checkAgentDeletable returns ErrHasDependencies while the agent has tasks or is
// being replaced or switched.
func checkAgentDeletable(ctx context.Context, tx *sql.Tx, id string) error {
	// Check for assigned tasks
	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM tasks WHERE agent_id = ?", id,
	).Scan(&count); err != nil {
		return fmt.Errorf("count tasks for agent: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: agent has %d tasks", domain.ErrHasDependencies, count)
	}

	// Deleting the record mid-replacement would orphan a stopped VM.
	if err := tx.QueryRowContext(ctx, profileQ(
		"SELECT COUNT(*) FROM agent_replacements WHERE agent_id = ? AND state NOT IN ('pending', 'applied', 'failed')"), id,
	).Scan(&count); err != nil {
		return fmt.Errorf("count replacements for agent: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: agent is being replaced", domain.ErrHasDependencies)
	}
	// So would deleting it while Hive is stopping or starting the VM.
	if err := tx.QueryRowContext(ctx, profileQ(
		"SELECT COUNT(*) FROM agents WHERE id = ? AND switch_step NOT IN ('on', 'off', 'failed')"), id,
	).Scan(&count); err != nil {
		return fmt.Errorf("read agent switch: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: agent is being switched on or off", domain.ErrHasDependencies)
	}
	return nil
}

func deleteAgentTx(ctx context.Context, tx *sql.Tx, id string, actor domain.Actor) error {
	if err := bumpDirectory(ctx, tx); err != nil {
		return err
	}

	if err := checkAgentDeletable(ctx, tx, id); err != nil {
		return err
	}

	// Lock the agent and its direct reports before the deletes below lock its
	// agent_authz row (see lockAgent). The lock also keeps out new references to
	// the agent, such as documents.
	if _, err := tx.ExecContext(ctx, policySQL("SELECT id FROM agents WHERE id = ? OR lead_id = ? ORDER BY id"+policyForUpdate), id, id); err != nil {
		return fmt.Errorf("lock agent and direct reports: %w", err)
	}

	// Detach direct reports explicitly (rather than relying on the FK's
	// ON DELETE SET NULL) so updated_at is bumped consistently.
	if _, err := tx.ExecContext(ctx,
		"UPDATE agents SET lead_id = NULL, updated_at = datetime('now') WHERE lead_id = ?", id); err != nil {
		return fmt.Errorf("clear direct reports: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		"DELETE FROM team_members WHERE kind = 'agent' AND principal = ?", id); err != nil {
		return fmt.Errorf("remove team memberships: %w", err)
	}

	// The cascade alone wouldn't raise the revisions of the Leads.
	if err := endLeads(ctx, tx, id, ""); err != nil {
		return err
	}
	if err := fenceAgentEnrollments(ctx, tx, id); err != nil {
		return err
	}
	if _, err := deleteDocuments(ctx, tx, actor, "d.agent_id = ?", id); err != nil {
		return err
	}
	if err := recordRestrictedAgent(ctx, tx, id); err != nil {
		return err
	}
	// agent_roles and agent_permissions cascade on delete
	res, err := tx.ExecContext(ctx, "DELETE FROM agents WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete agent: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: agent %q", domain.ErrNotFound, id)
	}
	return nil
}

// SetAgentRoles replaces the agent's roles. It deletes only roles that the agent
// loses, because each delete invalidates its handoff (migration 066).
func (s *Store) SetAgentRoles(ctx context.Context, agentID string, roles []domain.AgentRole) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck

	if err := lockAgent(ctx, tx, agentID); err != nil {
		return err
	}
	current, err := agentRolePriorities(ctx, tx, agentID)
	if err != nil {
		return err
	}
	kept, reordered := map[string]bool{}, false
	for _, r := range roles {
		if p, ok := current[r.RoleID]; ok {
			kept[r.RoleID] = true
			reordered = reordered || p != r.Priority
		}
	}
	var events []domain.AuthzInvalidation
	if len(kept) != len(current) || len(kept) != len(roles) {
		// Bundle assignments go by role.
		events = append(events, policyInvalidation())
	}
	for id := range current {
		if kept[id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM agent_roles WHERE agent_id = ? AND role_id = ?"), agentID, id); err != nil {
			return fmt.Errorf("remove agent role: %w", err)
		}
	}
	if reordered {
		// Priorities are unique, so first move the kept ones out of the way.
		lo, hi := 0, 0
		for _, p := range current {
			lo, hi = min(lo, p), max(hi, p)
		}
		for _, r := range roles {
			hi = max(hi, r.Priority)
		}
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE agent_roles SET priority = priority + ? WHERE agent_id = ?"), hi-lo+1, agentID); err != nil {
			return fmt.Errorf("reorder agent roles: %w", err)
		}
	}
	for _, r := range roles {
		if kept[r.RoleID] {
			kept[r.RoleID] = false // a role listed twice fails to insert
			if !reordered {
				continue
			}
			_, err = tx.ExecContext(ctx, policySQL("UPDATE agent_roles SET priority = ? WHERE agent_id = ? AND role_id = ?"), r.Priority, agentID, r.RoleID)
		} else {
			_, err = tx.ExecContext(ctx, policySQL("INSERT INTO agent_roles (agent_id, role_id, priority) VALUES (?, ?, ?)"), agentID, r.RoleID, r.Priority)
		}
		if err != nil {
			return fmt.Errorf("set agent role: %w", err)
		}
	}
	return s.commitInvalidating(ctx, tx, end, events...)
}

// agentRolePriorities returns the priorities of the agent's roles by role ID.
func agentRolePriorities(ctx context.Context, tx *sql.Tx, agentID string) (map[string]int, error) {
	rows, err := tx.QueryContext(ctx, policySQL("SELECT role_id, priority FROM agent_roles WHERE agent_id = ?"+policyForUpdate), agentID)
	if err != nil {
		return nil, fmt.Errorf("get agent roles: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var priority int
		if err := rows.Scan(&id, &priority); err != nil {
			return nil, fmt.Errorf("scan agent role: %w", err)
		}
		out[id] = priority
	}
	return out, rows.Err()
}

func (s *Store) GetAgentRoles(ctx context.Context, agentID string) ([]domain.AgentRole, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT agent_id, role_id, priority FROM agent_roles WHERE agent_id = ? ORDER BY priority",
		agentID)
	if err != nil {
		return nil, fmt.Errorf("get agent roles: %w", err)
	}
	defer rows.Close()

	var roles []domain.AgentRole
	for rows.Next() {
		var r domain.AgentRole
		if err := rows.Scan(&r.AgentID, &r.RoleID, &r.Priority); err != nil {
			return nil, fmt.Errorf("scan agent role: %w", err)
		}
		roles = append(roles, r)
	}
	return roles, rows.Err()
}

func (s *Store) LookupAgentByName(ctx context.Context, name string) (*domain.Agent, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+agentCols+" FROM agents WHERE name = ?", name)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: agent named %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup agent by name: %w", err)
	}
	return a, nil
}

func (s *Store) ClaimAgent(ctx context.Context, role, project, workflowID string, leaseExpiresAt time.Time) (*domain.Agent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	for range 3 {
		var candidateID string
		row := tx.QueryRowContext(ctx, "SELECT id FROM agents WHERE current_workflow_id IS NULL AND switch_step = 'on' AND cleanup_fence = '' ORDER BY id LIMIT 1")
		if err := row.Scan(&candidateID); errors.Is(err, sql.ErrNoRows) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("select free agent: %w", err)
		}

		res, err := tx.ExecContext(ctx,
			"UPDATE agents SET assigned_role = ?, current_project = ?, current_workflow_id = ?, lease_expires_at = ?, updated_at = datetime('now') WHERE id = ? AND current_workflow_id IS NULL",
			role, project, workflowID, leaseExpiresAt.UTC(), candidateID)
		if err != nil {
			return nil, fmt.Errorf("claim agent: %w", err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}

		row2 := tx.QueryRowContext(ctx, "SELECT "+agentCols+" FROM agents WHERE id = ?", candidateID)
		agent, err := scanAgent(row2)
		if err != nil {
			return nil, fmt.Errorf("read claimed agent: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit claim: %w", err)
		}
		return agent, nil
	}

	return nil, domain.ErrPoolExhausted
}

func (s *Store) ReleaseAgent(ctx context.Context, agentID, workflowID string) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE agents SET assigned_role = NULL, current_project = NULL, current_workflow_id = NULL, lease_expires_at = NULL, updated_at = datetime('now') WHERE id = ? AND current_workflow_id = ?",
		agentID, workflowID)
	if err != nil {
		return fmt.Errorf("release agent: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := s.GetAgent(ctx, agentID); errors.Is(err, domain.ErrNotFound) {
			return domain.ErrNotFound
		}
		return domain.ErrWorkflowMismatch
	}
	return nil
}

func (s *Store) RenewAgentLease(ctx context.Context, agentID, workflowID string, leaseExpiresAt time.Time) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE agents SET lease_expires_at = ?, updated_at = datetime('now') WHERE id = ? AND current_workflow_id = ?",
		leaseExpiresAt.UTC(), agentID, workflowID)
	if err != nil {
		return fmt.Errorf("renew agent lease: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := s.GetAgent(ctx, agentID); errors.Is(err, domain.ErrNotFound) {
			return domain.ErrNotFound
		}
		return domain.ErrWorkflowMismatch
	}
	return nil
}

func (s *Store) SweepExpiredLeases(ctx context.Context, now time.Time) ([]*domain.Agent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx,
		"SELECT "+agentCols+" FROM agents WHERE lease_expires_at IS NOT NULL AND lease_expires_at < ?",
		now.UTC())
	if err != nil {
		return nil, fmt.Errorf("select expired agents: %w", err)
	}
	var released []*domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan expired agent: %w", err)
		}
		released = append(released, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate expired agents: %w", err)
	}

	if len(released) > 0 {
		_, err = tx.ExecContext(ctx,
			"UPDATE agents SET assigned_role = NULL, current_project = NULL, current_workflow_id = NULL, lease_expires_at = NULL, updated_at = datetime('now') WHERE lease_expires_at IS NOT NULL AND lease_expires_at < ?",
			now.UTC())
		if err != nil {
			return nil, fmt.Errorf("clear expired leases: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit sweep: %w", err)
	}
	return released, nil
}

// CountAgents counts all agents, also disabled ones and ones without a team.
func (s *Store) CountAgents(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agents").Scan(&n); err != nil {
		return 0, fmt.Errorf("count agents: %w", err)
	}
	return n, nil
}

// CountActiveLeases counts the agents whose lease has not expired at now.
func (s *Store) CountActiveLeases(ctx context.Context, now time.Time) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM agents WHERE lease_expires_at >= ?", now.UTC()).Scan(&n); err != nil {
		return 0, fmt.Errorf("count active leases: %w", err)
	}
	return n, nil
}

func (s *Store) ListAgentsByAssignment(ctx context.Context, f domain.AgentAssignmentFilter) ([]*domain.Agent, error) {
	var where []string
	var args []any
	if f.TeamID != "" {
		where = append(where, "team_id = ?")
		args = append(args, f.TeamID)
	}
	if f.Assigned != nil {
		if *f.Assigned {
			where = append(where, "current_workflow_id IS NOT NULL")
		} else {
			where = append(where, "current_workflow_id IS NULL")
		}
	}
	if f.WorkflowID != "" {
		where = append(where, "current_workflow_id = ?")
		args = append(args, f.WorkflowID)
	}
	if f.Role != "" {
		where = append(where, "assigned_role = ?")
		args = append(args, f.Role)
	}
	if f.Project != "" {
		where = append(where, "current_project = ?")
		args = append(args, f.Project)
	}
	if f.LeadID != "" {
		where = append(where, "lead_id = ?")
		args = append(args, f.LeadID)
	}

	q := "SELECT " + agentCols + " FROM agents"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY name"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list agents by assignment: %w", err)
	}
	defer rows.Close()

	var agents []*domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent: %w", err)
		}
		agents = append(agents, a)
	}
	return agents, rows.Err()
}

// SetAgentNexusVMID registers the VM the agent runs in now.
func (s *Store) SetAgentNexusVMID(ctx context.Context, agentID, vmID string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE agents SET nexus_vm_id = ?, updated_at = datetime('now') WHERE id = ?", nullableString(vmID), agentID)
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: another agent has nexus_vm_id %q", domain.ErrAlreadyExists, vmID)
		}
		return fmt.Errorf("set agent nexus_vm_id: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
	}
	return nil
}
