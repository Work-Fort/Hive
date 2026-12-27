// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
)

// Refusals of SetProjectLeads.
var (
	// ErrLeadsChanged: the edit is based on another revision or team.
	ErrLeadsChanged = errors.New("the Leads of this project changed; read them again")
	// ErrIneligibleLead: a named agent doesn't exist, is off or being
	// removed, or isn't in the project's team.
	ErrIneligibleLead = errors.New("only an active agent of the team can lead this project")
	// ErrLeadSelfAssignment: the calling agent adds itself.
	ErrLeadSelfAssignment = fmt.Errorf("%w: an agent can't assign itself as a Lead", ErrPermissionDenied)
)

// ProjectLeads are the agents explicitly assigned as Leads of a project.
// Nothing else (names, roles, handles, lead_id) makes an agent one.
type ProjectLeads struct {
	ProjectID string
	// AgentIDs are sorted.
	AgentIDs []string
	// Revision starts at 1. Every change of the Leads raises it, and so does
	// every move of the project to another team.
	Revision int64
}

// ProjectLeadsChange replaces the Leads of a project.
type ProjectLeadsChange struct {
	ProjectID string
	// TeamID is the project's team that the caller was authorized for.
	TeamID           string
	AgentIDs         []string
	ExpectedRevision int64
	AssignedBy       string
	// CallerAgentID is the calling agent, empty for a person. It can't add
	// itself.
	CallerAgentID string
}
