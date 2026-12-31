// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"time"
)

// GuardReader reads the state that decides whether a delegated write is
// allowed: the policy, the central bundle assignments, and the agents, humans,
// teams, roles and API keys they apply to.
type GuardReader interface {
	GetPolicySnapshot(ctx context.Context) (*PolicySnapshot, error)
	GetPolicyGroup(ctx context.Context, name string) (*PolicyGroup, error)
	GetPolicyRule(ctx context.Context, id string) (*PolicyRule, error)
	GetBundlesRevision(ctx context.Context) (int64, error)
	ListPolicyBundles(ctx context.Context) ([]PolicyBundle, error)
	ListBundleAssignments(ctx context.Context) ([]BundleAssignment, error)
	ListOIDCPrincipals(ctx context.Context) ([]OIDCPrincipal, error)
	GetTeamDirectory(ctx context.Context) (*TeamDirectory, error)
	GetTeam(ctx context.Context, id string) (*Team, error)
	ListTeamMembers(ctx context.Context, teamID string) ([]TeamMember, error)
	ListTeamMemberships(ctx context.Context, kind MemberKind, principal string) ([]TeamMember, error)
	GetAgent(ctx context.Context, id string) (*Agent, error)
	ListAgents(ctx context.Context, teamID string) ([]*Agent, error)
	IsRestrictedAgentID(ctx context.Context, id string) (bool, error)
	GetAgentRoles(ctx context.Context, agentID string) ([]AgentRole, error)
	GetRole(ctx context.Context, id string) (*Role, error)
	ListRoleHolders(ctx context.Context) (map[string][]string, error)
	GetAPIKey(ctx context.Context, id string) (*APIKey, error)
	ListAPIKeys(ctx context.Context, principal string) ([]*APIKey, error)
}

// GuardedWriter has the writes that a delegated caller may only make when the
// guard accepts them. See the ports that declare them for what they do.
type GuardedWriter interface {
	CreatePolicyGroup(ctx context.Context, g *PolicyGroup) error
	UpdatePolicyGroup(ctx context.Context, g *PolicyGroup) error
	DeletePolicyGroup(ctx context.Context, name string) error
	AddPolicyGroupMember(ctx context.Context, group, principal string) error
	RemovePolicyGroupMember(ctx context.Context, group, principal string) error
	CreatePolicyRule(ctx context.Context, r *PolicyRule) error
	UpdatePolicyRule(ctx context.Context, r *PolicyRule) error
	DeletePolicyRule(ctx context.Context, id string) error
	ReplacePolicy(ctx context.Context, snap *PolicySnapshot) (int64, error)

	UpdateTeam(ctx context.Context, id string, u TeamUpdate) error
	DeleteTeam(ctx context.Context, id string, actor Actor) error
	UpsertTeamMember(ctx context.Context, m *TeamMember) error
	RemoveTeamMember(ctx context.Context, teamID string, kind MemberKind, principal string) error
	CreateAgent(ctx context.Context, a *Agent) error
	UpdateAgent(ctx context.Context, a *Agent) error
	BeginAgentDelete(ctx context.Context, agentID, requestedBy string) (*AgentDeleteFence, error)
	DeleteAgent(ctx context.Context, id string, actor Actor) error
	SetAgentAccess(ctx context.Context, agentID string, access AgentAccess) error
	SetAgentRoles(ctx context.Context, agentID string, roles []AgentRole) error
	UpdateRole(ctx context.Context, id, name, parentID string) error
	DeleteRole(ctx context.Context, id string, actor Actor) error
	ProvisionTeam(ctx context.Context, call ProvisioningCall, t *Team, first *TeamMember, encode func() ([]byte, error)) (op *ProvisioningOperation, replayed bool, err error)
	ProvisionAgent(ctx context.Context, call ProvisioningCall, a *Agent, place ProjectPlacement, roles []AgentRole, encode func() ([]byte, error)) (op *ProvisioningOperation, replayed bool, err error)
	FenceAgentCleanup(ctx context.Context, call ProvisioningCall, target CleanupTarget, lease time.Duration) (op *ProvisioningOperation, drives []ProvisionedDrive, gone bool, err error)

	CreateAPIKey(ctx context.Context, k *APIKey) error
	CreateAPIKeyWithAgent(ctx context.Context, k *APIKey, a *Agent) error
	RevokeAPIKey(ctx context.Context, id string, revokedAt time.Time) error

	UpdatePolicyBundle(ctx context.Context, b *PolicyBundle, guard BundleGuard) (int64, error)
	CreateBundleAssignment(ctx context.Context, a *BundleAssignment, guard BundleGuard) (int64, error)
	UpdateBundleAssignment(ctx context.Context, a *BundleAssignment, guard BundleGuard) (int64, error)
	DeleteBundleAssignment(ctx context.Context, id string, guard BundleGuard) (int64, error)

	BeginAgentEnrollment(ctx context.Context, call ProvisioningCall, e *AgentEnrollment) (out *AgentEnrollment, replayed bool, err error)
	RevokeEnrollment(ctx context.Context, call ProvisioningCall, id string) (*AgentEnrollment, error)

	SetWorkerPoolEligible(ctx context.Context, agentID string, eligible bool) error
	BeginWorkerEnrollment(ctx context.Context, call ProvisioningCall, e *WorkerEnrollment) (out *WorkerEnrollment, replayed bool, err error)
	BeginWorkerSigning(ctx context.Context, c WorkerSigningClaim) (e *WorkerEnrollment, s *EnrollmentSigning, dispatch bool, err error)
	FinishWorkerSigning(ctx context.Context, operationID string, r WorkerSigningResult) (*WorkerEnrollment, error)

	MintHandoffContextRef(ctx context.Context, agentID string) (string, error)
	PutAgentHandoff(ctx context.Context, w HandoffWrite) (*AgentHandoff, error)
	DeleteAgentHandoff(ctx context.Context, agentID, noteVersion string) error

	// ChangeFleetPause applies c and raises the revision once, or not at all when
	// a resume finds nothing paused. It doesn't check that the targets exist.
	ChangeFleetPause(ctx context.Context, c FleetPauseChange) (*FleetPause, error)
}

// GuardedTx reads and writes in one transaction.
type GuardedTx interface {
	GuardReader
	GuardedWriter
}

// GuardedWriteStore runs guard checks and the writes they allow atomically.
type GuardedWriteStore interface {
	// GuardedWrite runs fn once in a transaction in which nothing that a
	// GuardReader returns can be changed by anyone else, from before fn starts
	// until the transaction ends. It commits when fn returns nil; otherwise it
	// changes nothing and returns fn's error as it is. The partial writes of a
	// method that failed are never committed, even if fn drops its error.
	//
	// fn must use only tx, not the store itself, which may block forever.
	GuardedWrite(ctx context.Context, fn func(tx GuardedTx) error) error
}
