// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between the sqlite and
// postgres stores. The triggers of migration 061 maintain revision, ever_used
// and provisioning_links.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// provisioningExecer is a *sql.DB or *sql.Tx.
type provisioningExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// requireFreeHandle fails when a row of table (teams or projects) has
// handle. A unique index covers handles within one table.
func requireFreeHandle(ctx context.Context, q policyQuerier, table, handle string) error {
	if handle == "" {
		return nil
	}
	taken, err := handleIn(ctx, q, table, handle)
	if err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("%w: sharkfin handle %q is taken", domain.ErrAlreadyExists, handle)
	}
	return nil
}

func handleIn(ctx context.Context, q policyQuerier, table, handle string) (bool, error) {
	query := "SELECT COUNT(*) FROM projects WHERE sharkfin_handle = ?"
	if table == "teams" {
		query = "SELECT COUNT(*) FROM teams WHERE sharkfin_handle = ? AND deleted_at IS NULL"
	}
	var n int
	if err := q.QueryRowContext(ctx, policySQL(query), handle).Scan(&n); err != nil {
		return false, fmt.Errorf("check sharkfin handle: %w", err)
	}
	return n > 0, nil
}

// HandleTaken: see domain.ProvisioningStore.
func (s *Store) HandleTaken(ctx context.Context, handle string) (bool, error) {
	for _, table := range []string{"teams", "projects"} {
		if taken, err := handleIn(ctx, s.db, table, handle); taken || err != nil {
			return taken, err
		}
	}
	return false, nil
}

// handleHolders returns the eligible handle holders by project ID.
func handleHolders(ctx context.Context, q policyQuerier) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT project_id, agent_id FROM project_handle_holders ORDER BY project_id, agent_id")
	if err != nil {
		return nil, fmt.Errorf("list handle holders: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var project, agent string
		if err := rows.Scan(&project, &agent); err != nil {
			return nil, fmt.Errorf("scan handle holder: %w", err)
		}
		out[project] = append(out[project], agent)
	}
	return out, rows.Err()
}

// withProvisioningTx runs fn under the directory lock, which serializes
// provisioning with itself and with changes of teams and agents.
func (s *Store) withProvisioningTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return s.withInvalidatingProvisioningTx(ctx, func(tx *sql.Tx) ([]domain.AuthzInvalidation, error) { return nil, fn(tx) })
}

// withInvalidatingProvisioningTx is withProvisioningTx for an fn that returns what
// to add to the authorization invalidation log.
func (s *Store) withInvalidatingProvisioningTx(ctx context.Context, fn func(tx *sql.Tx) ([]domain.AuthzInvalidation, error)) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if err := lockDirectory(ctx, tx); err != nil {
		return err
	}
	events, err := fn(tx)
	if err != nil {
		return err
	}
	if err := s.commitInvalidating(ctx, tx, end, events...); err != nil {
		return fmt.Errorf("commit provisioning: %w", err)
	}
	return nil
}

const provisioningOpCols = `id, caller, actor_issuer, actor_subject, team_id, operation, idempotency_key, request_hash,
	status, resource_id, create_revision, plan_id, run_id, step_id, response, lease_until`

type provisioningRow struct {
	domain.ProvisioningOperation
	leaseUntil int64
}

func (r *provisioningRow) leased() bool { return r.leaseUntil > time.Now().Unix() }

func queryProvisioningOp(ctx context.Context, q policyQuerier, where string, args ...any) (*provisioningRow, error) {
	var o provisioningRow
	var status, response string
	err := q.QueryRowContext(ctx, policySQL("SELECT "+provisioningOpCols+" FROM provisioning_operations WHERE "+where), args...).Scan(
		&o.OperationID, &o.Caller, &o.ActorIssuer, &o.ActorSubject, &o.TeamID, &o.Operation, &o.IdempotencyKey, &o.RequestHash,
		&status, &o.ResourceID, &o.CreateRevision, &o.PlanID, &o.RunID, &o.StepID, &response, &o.leaseUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: provisioning operation", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get provisioning operation: %w", err)
	}
	o.Done, o.Response = status == "done", []byte(response)
	return &o, nil
}

// findProvisioningOp returns the operation recorded for call, nil for none.
func findProvisioningOp(ctx context.Context, q policyQuerier, call domain.ProvisioningCall) (*provisioningRow, error) {
	o, err := queryProvisioningOp(ctx, q, `caller = ? AND actor_issuer = ? AND actor_subject = ? AND team_id = ?
		AND operation = ? AND idempotency_key = ?`,
		call.Caller, call.ActorIssuer, call.ActorSubject, call.TeamID, call.Operation, call.IdempotencyKey)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if o.RequestHash != call.RequestHash {
		return nil, domain.ErrIdempotencyConflict
	}
	return o, nil
}

// GetProvisioningOperation: see domain.ProvisioningStore.
func (s *Store) GetProvisioningOperation(ctx context.Context, call domain.ProvisioningCall) (*domain.ProvisioningOperation, error) {
	o, err := findProvisioningOp(ctx, s.db, call)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, fmt.Errorf("%w: provisioning operation", domain.ErrNotFound)
	}
	return &o.ProvisioningOperation, nil
}

func insertProvisioningOp(ctx context.Context, tx *sql.Tx, o *domain.ProvisioningOperation, leaseUntil int64) error {
	status := "running"
	if o.Done {
		status = "done"
	}
	now := profileTS(time.Now())
	if _, err := tx.ExecContext(ctx, policySQL("INSERT INTO provisioning_operations ("+provisioningOpCols+`, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		o.OperationID, o.Caller, o.ActorIssuer, o.ActorSubject, o.TeamID, o.Operation, o.IdempotencyKey, o.RequestHash,
		status, o.ResourceID, o.CreateRevision, o.PlanID, o.RunID, o.StepID, string(o.Response), leaseUntil, now, now); err != nil {
		return fmt.Errorf("record provisioning operation: %w", err)
	}
	return nil
}

func finishProvisioningOp(ctx context.Context, tx *sql.Tx, o *domain.ProvisioningOperation, response []byte) error {
	if _, err := tx.ExecContext(ctx, policySQL(
		"UPDATE provisioning_operations SET status = 'done', response = ?, lease_until = 0, updated_at = ? WHERE id = ?"),
		string(response), profileTS(time.Now()), o.OperationID); err != nil {
		return fmt.Errorf("finish provisioning operation: %w", err)
	}
	o.Done, o.Response = true, response
	return nil
}

// provisionOnce runs create, which returns the new resource's ID, unless call
// was recorded already, and records its answer in the same transaction.
func (s *Store) provisionOnce(ctx context.Context, call domain.ProvisioningCall, create func(tx *sql.Tx) (string, error), encode func() ([]byte, error), events ...domain.AuthzInvalidation) (op *domain.ProvisioningOperation, replayed bool, err error) {
	err = s.withInvalidatingProvisioningTx(ctx, func(tx *sql.Tx) ([]domain.AuthzInvalidation, error) {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil {
			return nil, err
		}
		if found != nil {
			op, replayed = &found.ProvisioningOperation, true
			return nil, nil
		}
		op = &domain.ProvisioningOperation{ProvisioningCall: call, Done: true, CreateRevision: 1}
		if op.ResourceID, err = create(tx); err != nil {
			return nil, err
		}
		if op.Response, err = encode(); err != nil {
			return nil, err
		}
		return events, insertProvisioningOp(ctx, tx, op, 0)
	})
	if err != nil {
		return nil, false, err
	}
	return op, replayed, nil
}

// ProvisionTeam: see domain.ProvisioningStore.
func (s *Store) ProvisionTeam(ctx context.Context, call domain.ProvisioningCall, t *domain.Team, first *domain.TeamMember, encode func() ([]byte, error)) (*domain.ProvisioningOperation, bool, error) {
	first.TeamID = t.ID
	if err := first.Normalize(); err != nil {
		return nil, false, err
	}
	return s.provisionOnce(ctx, call, func(tx *sql.Tx) (string, error) {
		if err := bumpDirectory(ctx, tx); err != nil {
			return "", err
		}
		if err := insertTeam(ctx, tx, t); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, policySQL(
			"INSERT INTO team_members (team_id, kind, principal, username, can_hold_handle, created_at) VALUES (?, ?, ?, ?, ?, ?)"),
			t.ID, string(first.Kind), first.Principal, first.Username, policyBool(first.CanHoldHandle), time.Now().UTC()); err != nil {
			return "", fmt.Errorf("insert first member: %w", err)
		}
		first.Explicit = true
		return t.ID, nil
	}, encode, teamMemberInvalidation(t.ID, first.Kind, first.Principal))
}

func insertHandleHolder(ctx context.Context, tx *sql.Tx, projectID, agentID string) error {
	if _, err := tx.ExecContext(ctx, policySQL("INSERT INTO project_handle_holders (project_id, agent_id) VALUES (?, ?)"),
		projectID, agentID); err != nil {
		return fmt.Errorf("insert handle holder: %w", err)
	}
	return nil
}

// ProvisionProject: see domain.ProvisioningStore.
func (s *Store) ProvisionProject(ctx context.Context, call domain.ProvisioningCall, p *domain.Project, encode func() ([]byte, error)) (*domain.ProvisioningOperation, bool, error) {
	return s.provisionOnce(ctx, call, func(tx *sql.Tx) (string, error) {
		if err := requireLiveTeam(ctx, tx, p.TeamID); err != nil {
			return "", err
		}
		if err := insertProject(ctx, tx, p); err != nil {
			return "", err
		}
		slices.Sort(p.HandleHolders)
		p.HandleHolders = slices.Compact(p.HandleHolders)
		for _, id := range p.HandleHolders {
			var n int
			if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agents WHERE id = ? AND team_id = ? AND cleanup_fence = ''"),
				id, p.TeamID).Scan(&n); err != nil {
				return "", fmt.Errorf("check handle holder: %w", err)
			}
			if n == 0 {
				return "", domain.ErrDelegationDenied
			}
			if err := insertHandleHolder(ctx, tx, p.ID, id); err != nil {
				return "", err
			}
		}
		return p.ID, markProvisioned(ctx, tx, "projects", p.ID, call.OperationID)
	}, encode)
}

// markProvisioned links a new row to its operation. Its revision is 1
// however many statements created it.
func markProvisioned(ctx context.Context, tx *sql.Tx, table, id, opID string) error {
	if _, err := tx.ExecContext(ctx, policySQL("UPDATE "+table+" SET provisioned_by = ?, revision = 1 WHERE id = ?"), opID, id); err != nil {
		return fmt.Errorf("mark provisioned: %w", err)
	}
	return nil
}

// ProvisionRole: see domain.ProvisioningStore.
func (s *Store) ProvisionRole(ctx context.Context, call domain.ProvisioningCall, r *domain.Role, encode func() ([]byte, error)) (*domain.ProvisioningOperation, bool, error) {
	// A replay must not fail on a parent or name that changed since.
	if found, err := findProvisioningOp(ctx, s.db, call); err != nil {
		return nil, false, err
	} else if found != nil {
		return &found.ProvisioningOperation, true, nil
	}
	if err := s.prepareRole(ctx, r); err != nil {
		return nil, false, err
	}
	return s.provisionOnce(ctx, call, func(tx *sql.Tx) (string, error) {
		if err := requireLiveTeam(ctx, tx, r.OwnerTeamID); err != nil {
			return "", err
		}
		return r.ID, insertRole(ctx, tx, r)
	}, encode)
}

// ProvisionAgent: see domain.ProvisioningStore.
func (s *Store) ProvisionAgent(ctx context.Context, call domain.ProvisioningCall, a *domain.Agent, place domain.ProjectPlacement, roles []domain.AgentRole, encode func() ([]byte, error)) (*domain.ProvisioningOperation, bool, error) {
	return s.provisionOnce(ctx, call, func(tx *sql.Tx) (string, error) {
		if err := bumpDirectory(ctx, tx); err != nil {
			return "", err
		}
		if place.ProjectID != "" {
			p, err := scanProject(tx.QueryRowContext(ctx, policySQL("SELECT "+projectCols+" FROM projects WHERE id = ?"+profileForUpdate), place.ProjectID))
			if errors.Is(err, sql.ErrNoRows) || (err == nil && p.TeamID != a.TeamID) {
				return "", domain.ErrDelegationDenied
			}
			if err != nil {
				return "", fmt.Errorf("get project: %w", err)
			}
			a.Project = p.Name
		}
		if err := insertAgent(ctx, tx, a); err != nil {
			return "", err
		}
		for _, r := range roles {
			_, err := tx.ExecContext(ctx, policySQL("INSERT INTO agent_roles (agent_id, role_id, priority) VALUES (?, ?, ?)"), a.ID, r.RoleID, r.Priority)
			if isForeignKeyViolation(err) {
				return "", fmt.Errorf("%w: role %q", domain.ErrNotFound, r.RoleID)
			}
			if err != nil {
				return "", fmt.Errorf("insert agent role: %w", err)
			}
		}
		if place.HoldsHandle {
			if err := insertHandleHolder(ctx, tx, place.ProjectID, a.ID); err != nil {
				return "", err
			}
		}
		if place.IsLead {
			if err := insertProjectLead(ctx, tx, place.ProjectID, a.ID, "user:"+call.ActorSubject); err != nil {
				return "", err
			}
			if err := leadsChanged(ctx, tx, place.ProjectID); err != nil {
				return "", err
			}
		}
		return a.ID, markProvisioned(ctx, tx, "agents", a.ID, call.OperationID)
	}, encode, memberInvalidation(a.TeamID, a.ID))
}

const provisioningDriveCols = `operation_id, role, agent_id, child_key, node_url, name, size, mount_path, drive_id,
	create_revision, state, retained_reason`

func listProvisionedDrives(ctx context.Context, q policyQuerier, col, id string) ([]domain.ProvisionedDrive, error) {
	rows, err := q.QueryContext(ctx, policySQL("SELECT "+provisioningDriveCols+" FROM provisioning_drives WHERE "+col+" = ? ORDER BY operation_id, role"), id)
	if err != nil {
		return nil, fmt.Errorf("list provisioned drives: %w", err)
	}
	defer rows.Close()
	var out []domain.ProvisionedDrive
	for rows.Next() {
		var d domain.ProvisionedDrive
		if err := rows.Scan(&d.OperationID, &d.Role, &d.AgentID, &d.ChildKey, &d.NodeURL, &d.Name, &d.Size, &d.MountPath,
			&d.DriveID, &d.CreateRevision, &d.State, &d.RetainedReason); err != nil {
			return nil, fmt.Errorf("scan provisioned drive: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// provisioningAgent is the state of an agent that provisioning checks.
type provisioningAgent struct {
	revision, wakeSpecs    int64
	used                   bool
	provisionedBy, fence   string
	teamID, vmID, workflow string
}

// lockProvisioningAgent locks the agent's row; nil when there is none.
func lockProvisioningAgent(ctx context.Context, tx *sql.Tx, id, lock string) (*provisioningAgent, error) {
	var a provisioningAgent
	var vm, workflow sql.NullString
	err := tx.QueryRowContext(ctx, policySQL(`SELECT revision, ever_used, provisioned_by, cleanup_fence, team_id, nexus_vm_id, current_workflow_id,
		(SELECT COUNT(*) FROM agent_wake_specs w WHERE w.agent_id = agents.id) FROM agents WHERE id = ?`+lock), id).
		Scan(&a.revision, &a.used, &a.provisionedBy, &a.fence, &a.teamID, &vm, &workflow, &a.wakeSpecs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock agent: %w", err)
	}
	a.vmID, a.workflow = vm.String, workflow.String
	return &a, nil
}

func setProvisioningLease(ctx context.Context, tx *sql.Tx, opID string, lease time.Duration) error {
	if _, err := tx.ExecContext(ctx, policySQL("UPDATE provisioning_operations SET lease_until = ?, updated_at = ? WHERE id = ?"),
		time.Now().Add(lease).Unix(), profileTS(time.Now()), opID); err != nil {
		return fmt.Errorf("lease provisioning operation: %w", err)
	}
	return nil
}

// runningRuntimeOp returns the unfinished runtime operation of an agent, nil
// for none.
func runningRuntimeOp(ctx context.Context, tx *sql.Tx, agentID string) (*provisioningRow, error) {
	o, err := queryProvisioningOp(ctx, tx, "resource_id = ? AND operation = ? AND status = 'running' ORDER BY created_at LIMIT 1",
		agentID, domain.OpProvisionRuntime)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return o, err
}

// ReserveAgentRuntime: see domain.ProvisioningStore.
func (s *Store) ReserveAgentRuntime(ctx context.Context, call domain.ProvisioningCall, agentID string, drives []domain.ProvisionedDrive, lease time.Duration) (op *domain.ProvisioningOperation, out []domain.ProvisionedDrive, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil {
			return err
		}
		if found != nil && found.Done {
			op = &found.ProvisioningOperation
			return nil
		}
		agent, err := lockProvisioningAgent(ctx, tx, agentID, profileForUpdate)
		switch {
		case err != nil:
			return err
		case agent == nil || agent.teamID != call.TeamID:
			return domain.ErrDelegationDenied
		case agent.fence != "":
			return &domain.OperationInProgressError{ID: agent.fence}
		}
		if found != nil {
			if found.leased() {
				return &domain.OperationInProgressError{ID: found.OperationID}
			}
			op = &found.ProvisioningOperation
			if err := setProvisioningLease(ctx, tx, op.OperationID, lease); err != nil {
				return err
			}
			out, err = listProvisionedDrives(ctx, tx, "operation_id", op.OperationID)
			return err
		}
		if other, err := runningRuntimeOp(ctx, tx, agentID); err != nil {
			return err
		} else if other != nil {
			return &domain.OperationInProgressError{ID: other.OperationID}
		}
		// The agent must be asleep and must not lose a runtime it has.
		if agent.vmID != "" || agent.workflow != "" {
			return domain.ErrResourceInUse
		}
		if agent.wakeSpecs > 0 {
			return domain.ErrResourceChanged
		}
		op = &domain.ProvisioningOperation{ProvisioningCall: call, ResourceID: agentID, CreateRevision: 1}
		if err := insertProvisioningOp(ctx, tx, op, time.Now().Add(lease).Unix()); err != nil {
			return err
		}
		for _, d := range drives {
			d.OperationID, d.AgentID, d.State = op.OperationID, agentID, domain.DriveReserved
			if _, err := tx.ExecContext(ctx, policySQL("INSERT INTO provisioning_drives ("+provisioningDriveCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
				d.OperationID, d.Role, d.AgentID, d.ChildKey, d.NodeURL, d.Name, d.Size, d.MountPath, "", 0, d.State, ""); err != nil {
				return fmt.Errorf("reserve drive: %w", err)
			}
			out = append(out, d)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return op, out, nil
}

// RecordProvisionedDrive: see domain.ProvisioningStore.
func (s *Store) RecordProvisionedDrive(ctx context.Context, d domain.ProvisionedDrive) error {
	if _, err := s.db.ExecContext(ctx, policySQL(
		"UPDATE provisioning_drives SET drive_id = ?, create_revision = ?, state = ?, retained_reason = ? WHERE operation_id = ? AND role = ?"),
		d.DriveID, d.CreateRevision, d.State, d.RetainedReason, d.OperationID, d.Role); err != nil {
		return fmt.Errorf("record provisioned drive: %w", err)
	}
	return nil
}

// FinishAgentRuntime: see domain.ProvisioningStore.
func (s *Store) FinishAgentRuntime(ctx context.Context, opID string, w *domain.AgentWakeSpec, encode func() ([]byte, error)) (op *domain.ProvisioningOperation, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := queryProvisioningOp(ctx, tx, "id = ?", opID)
		if err != nil {
			return err
		}
		op = &found.ProvisioningOperation
		if op.Done {
			return nil
		}
		agent, err := lockProvisioningAgent(ctx, tx, w.AgentID, profileForUpdate)
		switch {
		case err != nil:
			return err
		case agent == nil || agent.wakeSpecs > 0:
			return domain.ErrResourceChanged
		case agent.fence != "":
			return &domain.OperationInProgressError{ID: agent.fence}
		}
		if err := putWakeSpec(ctx, tx, w); err != nil {
			return err
		}
		// The run's own wake spec is no change of the agent it created.
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE agents SET revision = ? WHERE id = ?"), agent.revision, w.AgentID); err != nil {
			return fmt.Errorf("keep agent revision: %w", err)
		}
		response, err := encode()
		if err != nil {
			return err
		}
		return finishProvisioningOp(ctx, tx, op, response)
	})
	if err != nil {
		return nil, err
	}
	return op, nil
}

// ReleaseProvisioning: see domain.ProvisioningStore.
func (s *Store) ReleaseProvisioning(ctx context.Context, opID string, forget bool) error {
	return s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		if forget {
			// Reserved drives that Nexus refused were never created; the caller
			// says so with forget.
			var n int
			if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM provisioning_drives WHERE operation_id = ? AND drive_id <> ''"), opID).Scan(&n); err != nil {
				return fmt.Errorf("count drives: %w", err)
			}
			if n == 0 {
				if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM provisioning_operations WHERE id = ? AND status = 'running'"), opID); err != nil {
					return fmt.Errorf("forget provisioning operation: %w", err)
				}
				return nil
			}
		}
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE provisioning_operations SET lease_until = 0 WHERE id = ?"), opID); err != nil {
			return fmt.Errorf("release provisioning operation: %w", err)
		}
		return nil
	})
}

// creationOp returns the operation of call's caller and team that created
// the target with its expected key, or ErrResourceChanged.
func creationOp(ctx context.Context, tx *sql.Tx, call domain.ProvisioningCall, operation string, target domain.CleanupTarget) (*provisioningRow, error) {
	o, err := queryProvisioningOp(ctx, tx, `resource_id = ? AND operation = ? AND idempotency_key = ? AND caller = ? AND team_id = ?
		AND status = 'done' ORDER BY created_at DESC LIMIT 1`,
		target.ResourceID, operation, target.ExpectedKey, call.Caller, call.TeamID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.ErrResourceChanged
	}
	return o, err
}

func countLinks(ctx context.Context, tx *sql.Tx, kind, id string) (int, error) {
	var n int
	if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM provisioning_links WHERE target_kind = ? AND target_id = ?"), kind, id).Scan(&n); err != nil {
		return 0, fmt.Errorf("count provisioning links: %w", err)
	}
	return n, nil
}

// FenceAgentCleanup: see domain.ProvisioningStore.
func (s *Store) FenceAgentCleanup(ctx context.Context, call domain.ProvisioningCall, target domain.CleanupTarget, lease time.Duration) (op *domain.ProvisioningOperation, drives []domain.ProvisionedDrive, gone bool, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil {
			return err
		}
		if found != nil {
			op = &found.ProvisioningOperation
			if op.Done {
				return nil
			}
			if found.leased() {
				return &domain.OperationInProgressError{ID: op.OperationID}
			}
			if err := setProvisioningLease(ctx, tx, op.OperationID, lease); err != nil {
				return err
			}
			drives, err = listProvisionedDrives(ctx, tx, "agent_id", target.ResourceID)
			return err
		}
		// Lock the agent before any check, so that nothing changes it between
		// the checks and the fence. FOR UPDATE also waits for rows being added
		// that refer to it, such as a replacement lock.
		agent, err := lockProvisioningAgent(ctx, tx, target.ResourceID, profileForUpdate)
		if err != nil {
			return err
		}
		created, err := creationOp(ctx, tx, call, domain.OpProvisionAgent, target)
		if err != nil {
			return err
		}
		if agent == nil || agent.provisionedBy != created.OperationID {
			gone = true
			return nil
		}
		if agent.fence != "" {
			return &domain.OperationInProgressError{ID: agent.fence}
		}
		if agent.teamID != call.TeamID {
			return domain.ErrResourceChanged
		}
		if err := checkAgentUnused(ctx, tx, target.ResourceID, agent); err != nil {
			return err
		}
		if agent.revision != target.ExpectedRevision || created.CreateRevision != target.ExpectedRevision {
			return domain.ErrResourceChanged
		}
		runtime, err := runningRuntimeOp(ctx, tx, target.ResourceID)
		if err != nil {
			return err
		}
		if runtime != nil && runtime.leased() {
			return &domain.OperationInProgressError{ID: runtime.OperationID}
		}
		op = &domain.ProvisioningOperation{ProvisioningCall: call, ResourceID: target.ResourceID}
		if err := insertProvisioningOp(ctx, tx, op, time.Now().Add(lease).Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE agents SET cleanup_fence = ? WHERE id = ?"), op.OperationID, target.ResourceID); err != nil {
			return fmt.Errorf("fence agent: %w", err)
		}
		if err := fenceAgentEnrollments(ctx, tx, target.ResourceID); err != nil {
			return err
		}
		if err := endIneligibleLeads(ctx, tx, target.ResourceID); err != nil {
			return err
		}
		drives, err = listProvisionedDrives(ctx, tx, "agent_id", target.ResourceID)
		return err
	})
	if err != nil {
		return nil, nil, false, err
	}
	return op, drives, gone, nil
}

// checkAgentUnused returns ErrResourceInUse when the agent is or was used.
func checkAgentUnused(ctx context.Context, tx *sql.Tx, id string, agent *provisioningAgent) error {
	if agent.used {
		return domain.ErrResourceInUse
	}
	led, err := countLinks(ctx, tx, "agent", id)
	if err != nil {
		return err
	}
	// A wake or replacement that holds the lock may be about to start a VM.
	var locks int
	if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agent_replacement_locks WHERE agent_id = ? AND expires_at > ?"),
		id, profileTS(time.Now().Truncate(time.Second))).Scan(&locks); err != nil {
		return fmt.Errorf("check replacement lock: %w", err)
	}
	if led > 0 || locks > 0 {
		return domain.ErrResourceInUse
	}
	return nil
}

// FinishAgentCleanup: see domain.ProvisioningStore.
func (s *Store) FinishAgentCleanup(ctx context.Context, opID string, actor domain.Actor, response []byte) (op *domain.ProvisioningOperation, err error) {
	err = s.withInvalidatingProvisioningTx(ctx, func(tx *sql.Tx) (events []domain.AuthzInvalidation, err error) {
		found, err := queryProvisioningOp(ctx, tx, "id = ?", opID)
		if err != nil {
			return nil, err
		}
		op = &found.ProvisioningOperation
		if op.Done {
			return nil, nil
		}
		agent, err := lockProvisioningAgent(ctx, tx, op.ResourceID, profileForUpdate)
		if err != nil {
			return nil, err
		}
		if agent != nil && agent.fence == opID {
			created, err := queryProvisioningOp(ctx, tx, "id = ?", agent.provisionedBy)
			if err != nil {
				return nil, err
			}
			if err := deleteAgentTx(ctx, tx, op.ResourceID, actor); err != nil {
				return nil, err
			}
			events = append(events, agentInvalidation(op.ResourceID))
			// What the same run created in a resource and removed again is no
			// use of it; belonging to anything else stays recorded.
			if _, err := tx.ExecContext(ctx, policySQL(`DELETE FROM provisioning_links WHERE agent_id = ? AND target_id IN (
				SELECT o.resource_id FROM provisioning_operations o
				WHERE o.caller = ? AND o.team_id = ? AND o.run_id = ? AND o.status = 'done'
				  AND o.operation = CASE provisioning_links.target_kind WHEN 'agent' THEN 'agent.create' ELSE 'project.create' END)`),
				op.ResourceID, created.Caller, created.TeamID, created.RunID); err != nil {
				return nil, fmt.Errorf("unlink agent: %w", err)
			}
		}
		return events, finishProvisioningOp(ctx, tx, op, response)
	})
	if err != nil {
		return nil, err
	}
	return op, nil
}

// CleanupProject: see domain.ProvisioningStore.
func (s *Store) CleanupProject(ctx context.Context, call domain.ProvisioningCall, target domain.CleanupTarget, actor domain.Actor, response []byte) (op *domain.ProvisioningOperation, gone bool, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil {
			return err
		}
		if found != nil {
			op = &found.ProvisioningOperation
			return nil
		}
		created, err := creationOp(ctx, tx, call, domain.OpProvisionProject, target)
		if err != nil {
			return err
		}
		var revision int64
		var used bool
		var by, teamID string
		err = tx.QueryRowContext(ctx, policySQL("SELECT revision, ever_used, provisioned_by, team_id FROM projects WHERE id = ?"+profileForUpdate), target.ResourceID).
			Scan(&revision, &used, &by, &teamID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && by != created.OperationID) {
			gone = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock project: %w", err)
		}
		agents, err := countLinks(ctx, tx, "project", target.ResourceID)
		if err != nil {
			return err
		}
		var leads int
		if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM project_leads WHERE project_id = ?"), target.ResourceID).Scan(&leads); err != nil {
			return fmt.Errorf("count project leads: %w", err)
		}
		if used || agents > 0 || leads > 0 {
			return domain.ErrResourceInUse
		}
		if teamID != call.TeamID || revision != target.ExpectedRevision || created.CreateRevision != target.ExpectedRevision {
			return domain.ErrResourceChanged
		}
		if err := deleteProjectTx(ctx, tx, target.ResourceID, actor); err != nil {
			return err
		}
		op = &domain.ProvisioningOperation{ProvisioningCall: call, Done: true, ResourceID: target.ResourceID, Response: response}
		return insertProvisioningOp(ctx, tx, op, 0)
	})
	if err != nil {
		return nil, false, err
	}
	return op, gone, nil
}

// MarkAgentUsed: see domain.ProvisioningStore.
func (s *Store) MarkAgentUsed(ctx context.Context, agentID string) error {
	res, err := s.db.ExecContext(ctx, policySQL(`UPDATE agents SET ever_used = TRUE WHERE id = ? AND cleanup_fence = ''
		AND NOT EXISTS (SELECT 1 FROM agent_enrollments e WHERE e.agent_id = agents.id AND e.status = 'revocation_pending')`), agentID)
	if err != nil {
		return fmt.Errorf("mark agent used: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: agent %q is gone, being removed, or its old credential may still be accepted", domain.ErrHasDependencies, agentID)
	}
	return nil
}
