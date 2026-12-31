// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"time"
)

// AgentDeleteFence is an agent whose deletion has begun. Nothing wakes,
// replaces, switches or enrolls it any more. It keeps what the deletion has to
// tear down outside Hive, as it was when the deletion began, and goes with the
// agent.
type AgentDeleteFence struct {
	AgentID string
	// NodeURL is the Nexus node of the agent's wake spec; empty without one.
	NodeURL string
	// NexusVMID is the VM to delete; empty for an agent without a VM.
	NexusVMID string
	// EnrollmentIDs are the enrollments whose credential the node has to
	// retire, and DriveIDs the drives that hold them. The drives are kept.
	EnrollmentIDs []string
	DriveIDs      []string
	RequestedBy   string
	CreatedAt     time.Time
}

// AgentDeleteStore persists the fences of agents being deleted.
type AgentDeleteStore interface {
	// BeginAgentDelete returns the agent's fence, or sets one in the same
	// transaction that fences its enrollments, ends its lease and drops its
	// pending replacements. ErrHasDependencies, and nothing is changed, while
	// the agent has tasks or is being woken, replaced or switched.
	BeginAgentDelete(ctx context.Context, agentID, requestedBy string) (*AgentDeleteFence, error)
	// GetAgentDeleteFence returns ErrNotFound when the agent isn't being
	// deleted.
	GetAgentDeleteFence(ctx context.Context, agentID string) (*AgentDeleteFence, error)
}
