// SPDX-License-Identifier: Apache-2.0
package domain

import "time"

// AgentAccessState says whether an agent may act at all.
type AgentAccessState string

const (
	AgentAccessActive AgentAccessState = "active"
	// AgentAccessDisabled quarantines the agent: Hive refuses every request it
	// authenticates, by any method. Only SetAgentAccess ends it.
	AgentAccessDisabled AgentAccessState = "disabled"
)

// AgentAccess is separate from AgentSwitch, the lease and the scheduling: none
// of them changes it, and it changes none of them.
type AgentAccess struct {
	State AgentAccessState
	// Reason is what the operator gave for the last change; may be empty.
	Reason string
	// ChangedBy and ChangedAt tell who last set the state. Empty for an agent
	// whose access was never set.
	ChangedBy string
	ChangedAt time.Time
}

// Allowed reports whether the agent may act. Anything but an explicit active
// state denies.
func (a AgentAccess) Allowed() bool { return a.State == AgentAccessActive }
