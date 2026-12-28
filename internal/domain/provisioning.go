// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Refusals of provisioning operations (workfort.common.v1
// ProvisioningErrorCode).
var (
	// ErrIdempotencyConflict: the key was used for another request.
	ErrIdempotencyConflict = errors.New("the idempotency key was used for another request")
	// ErrResourceChanged: another key created the resource, or it changed
	// since.
	ErrResourceChanged = errors.New("the resource was not created by this key, or it changed since")
	// ErrResourceInUse: the resource is or was used.
	ErrResourceInUse = errors.New("the resource is or was used")
	// ErrDelegationDenied: the call is not allowed. It doesn't say why.
	ErrDelegationDenied = errors.New("delegation denied")
)

// OperationInProgressError refuses a call because operation ID still runs.
type OperationInProgressError struct{ ID string }

func (e *OperationInProgressError) Error() string {
	return "another operation on this resource is still running"
}

// Operations of ProvisioningKey.
const (
	OpProvisionTeam    = "team.create"
	OpProvisionProject = "project.create"
	OpProvisionRole    = "role.create"
	OpProvisionAgent   = "agent.create"
	OpProvisionRuntime = "agent.runtime"
	OpCleanupAgent     = "agent.cleanup"
	OpCleanupProject   = "project.cleanup"
	OpEnrollAgent      = "agent.enroll"
	OpRevokeEnrollment = "enrollment.revoke"
	OpEnrollWorker     = "worker.enroll"
	OpRetireWorker     = "worker.retire"
)

// AgentFencedMessage is what the database triggers of migration 061 raise for
// a new use of an agent that a cleanup has fenced.
const AgentFencedMessage = "agent is being removed"

// MaxIdempotencyKey is the longest idempotency key in characters.
const MaxIdempotencyKey = 128

// ProvisioningKey is the replay key of a provisioning call. Everything but
// IdempotencyKey is derived by Hive.
type ProvisioningKey struct {
	Caller         string
	ActorIssuer    string
	ActorSubject   string
	TeamID         string
	Operation      string
	IdempotencyKey string
}

// ProvisioningCall is one call: its key, the hash of the normalized request
// and the run it belongs to.
type ProvisioningCall struct {
	ProvisioningKey
	// OperationID is the ID a new operation gets.
	OperationID string
	RequestHash string
	PlanID      string
	RunID       string
	StepID      string
}

// ProvisioningOperation is a recorded call.
type ProvisioningOperation struct {
	ProvisioningCall
	Done           bool
	ResourceID     string
	CreateRevision int64
	// Response is the original answer, set when Done.
	Response []byte
}

// ProvisionedDrive is a drive of an agent runtime operation. DriveID is
// empty while it isn't known whether Nexus created it.
type ProvisionedDrive struct {
	OperationID    string
	Role           string
	AgentID        string
	ChildKey       string
	NodeURL        string
	Name           string
	Size           string
	MountPath      string
	DriveID        string
	CreateRevision int64
	State          string
	// RetainedReason says why a cleanup kept it.
	RetainedReason string
}

// States of a ProvisionedDrive.
const (
	DriveReserved = "reserved"
	DriveCreated  = "created"
	DriveRemoved  = "removed"
	DriveRetained = "retained"
)

// ProjectPlacement is what a new agent is in its project. HoldsHandle and
// IsLead need ProjectID; the call's person is recorded as who assigned a Lead.
type ProjectPlacement struct {
	ProjectID   string
	HoldsHandle bool
	IsLead      bool
}

// CleanupTarget is what a conditional cleanup may remove.
type CleanupTarget struct {
	ResourceID string
	// ExpectedKey is the idempotency key of the call that created it.
	ExpectedKey      string
	ExpectedRevision int64
}

// ProvisioningStore persists provisioning operations. Each create stores the
// resource and the operation in one transaction. When call was recorded
// before, nothing runs and the recorded operation is returned with replayed
// set; ErrIdempotencyConflict when it was for another request.
//
// encode renders the answer that replays return.
type ProvisioningStore interface {
	// GetProvisioningOperation returns the operation of call, or ErrNotFound.
	GetProvisioningOperation(ctx context.Context, call ProvisioningCall) (*ProvisioningOperation, error)
	// ProvisionTeam creates t with first as its first member.
	ProvisionTeam(ctx context.Context, call ProvisioningCall, t *Team, first *TeamMember, encode func() ([]byte, error)) (op *ProvisioningOperation, replayed bool, err error)
	// ProvisionProject creates p with its eligible handle holders, which
	// must be agents of the team (ErrDelegationDenied).
	ProvisionProject(ctx context.Context, call ProvisioningCall, p *Project, encode func() ([]byte, error)) (op *ProvisioningOperation, replayed bool, err error)
	ProvisionRole(ctx context.Context, call ProvisioningCall, r *Role, encode func() ([]byte, error)) (op *ProvisioningOperation, replayed bool, err error)
	// ProvisionAgent creates a with roles. The project of place, when set,
	// must be of the agent's team (ErrDelegationDenied); it sets a.Project.
	ProvisionAgent(ctx context.Context, call ProvisioningCall, a *Agent, place ProjectPlacement, roles []AgentRole, encode func() ([]byte, error)) (op *ProvisioningOperation, replayed bool, err error)

	// ReserveAgentRuntime records the operation and its drives before any of
	// them is created, and takes the operation's lease. A running operation
	// whose lease ended is resumed, with the drives as recorded.
	ReserveAgentRuntime(ctx context.Context, call ProvisioningCall, agentID string, drives []ProvisionedDrive, lease time.Duration) (*ProvisioningOperation, []ProvisionedDrive, error)
	// RecordProvisionedDrive stores the ID, revision, state and reason of d.
	RecordProvisionedDrive(ctx context.Context, d ProvisionedDrive) error
	// FinishAgentRuntime stores the wake spec and ends the operation.
	FinishAgentRuntime(ctx context.Context, opID string, w *AgentWakeSpec, encode func() ([]byte, error)) (*ProvisioningOperation, error)
	// ReleaseProvisioning ends the lease of a running operation. With forget
	// the operation is removed unless one of its drives may exist.
	ReleaseProvisioning(ctx context.Context, opID string, forget bool) error

	// FenceAgentCleanup checks that the agent was created by target's key,
	// is unchanged and was never used, and fences it and its enrollments, all
	// in one transaction. A refusal changes nothing. gone is set when the
	// agent was removed already. It returns the drives to clean up.
	FenceAgentCleanup(ctx context.Context, call ProvisioningCall, target CleanupTarget, lease time.Duration) (op *ProvisioningOperation, drives []ProvisionedDrive, gone bool, err error)
	// FinishAgentCleanup removes the fenced agent and ends the operation.
	FinishAgentCleanup(ctx context.Context, opID string, actor Actor, response []byte) (*ProvisioningOperation, error)
	// CleanupProject makes the same checks for a project and removes it in
	// the same transaction.
	CleanupProject(ctx context.Context, call ProvisioningCall, target CleanupTarget, actor Actor, response []byte) (op *ProvisioningOperation, gone bool, err error)

	// MarkAgentUsed records that the agent is about to run. It fails when a
	// cleanup has fenced the agent.
	MarkAgentUsed(ctx context.Context, agentID string) error
	// HandleTaken reports whether a live team or a project has handle.
	HandleTaken(ctx context.Context, handle string) (bool, error)
}

// ValidateProjectHandle checks a project's sharkfin handle; empty is none.
func ValidateProjectHandle(h string) error {
	if h != "" && !teamHandleRe.MatchString(h) {
		return fmt.Errorf("%w: sharkfin handle %q must match %s", ErrInvalidProject, h, teamHandleRe)
	}
	return nil
}
