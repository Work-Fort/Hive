// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"fmt"
	"time"
)

// AgentPauseMode says what a pause does to a turn that is running.
type AgentPauseMode string

const (
	// PauseAfterTurn lets the running turn finish and blocks the next one.
	PauseAfterTurn AgentPauseMode = "after_turn"
	// PauseImmediate is an emergency stop: it cancels the running turn too.
	PauseImmediate AgentPauseMode = "immediate"
)

// PauseScopeKind says what a PauseScope covers.
type PauseScopeKind string

const (
	PauseScopeTeam  PauseScopeKind = "team"
	PauseScopeAgent PauseScopeKind = "agent"
)

// AgentPause is the pause of one scope or, from ResolveAgentPause, what holds
// for one agent.
type AgentPause struct {
	Paused bool
	// Mode is empty unless Paused.
	Mode AgentPauseMode
	// Revision is the Fort-wide revision or, for a team or an agent, the one of
	// its last change.
	Revision uint64
	// LastStopRevision is the revision of the last PauseImmediate (0: none). A
	// resume keeps it, so that a runner that missed the stop still cancels the
	// turns it started before.
	LastStopRevision uint64
	Reason           string
	// PausedAt is zero unless Paused.
	PausedAt time.Time
	// UpdatedBy made the last change.
	UpdatedBy string
}

// Describe says that and why the agent is paused, for people.
func (p AgentPause) Describe() string {
	s := "the agent is paused"
	if p.Reason != "" {
		s += fmt.Sprintf(" (%s)", p.Reason)
	}
	return s + "; resume it first"
}

// PauseScope is the pause of one team or agent.
type PauseScope struct {
	Kind PauseScopeKind
	ID   string
	AgentPause
}

// FleetPause has the pauses as they were set.
type FleetPause struct {
	// Revision goes up with every change of any scope.
	Revision uint64
	// Fort is the pause of the whole Fort.
	Fort AgentPause
	// Scopes are the paused teams and agents, by kind and ID.
	Scopes []PauseScope
}

// ResolveAgentPause combines the scopes that cover an agent, the broadest first.
// Reason, PausedAt and UpdatedBy are those of the first scope with the resolved
// mode.
func ResolveAgentPause(revision uint64, scopes ...AgentPause) AgentPause {
	var out AgentPause
	for _, s := range scopes {
		if s.Paused && (!out.Paused || (s.Mode == PauseImmediate && out.Mode != PauseImmediate)) {
			stop := out.LastStopRevision
			out = s
			out.LastStopRevision = max(stop, s.LastStopRevision)
		}
		out.LastStopRevision = max(out.LastStopRevision, s.LastStopRevision)
	}
	out.Revision = revision
	return out
}

// FleetPauseChange pauses or resumes the whole Fort (All), or the teams and
// agents that it names. Every other scope stays as it is.
type FleetPauseChange struct {
	// Resume clears the pauses; otherwise the scopes are paused with Mode.
	Resume bool
	Mode   AgentPauseMode
	Reason string
	Actor  string
	// ExpectedRevision fails the change with ErrRevisionConflict when it is not
	// the current revision. Nil: no check.
	ExpectedRevision *uint64
	All              bool
	TeamIDs          []string
	AgentIDs         []string
}

// FleetPauseStore keeps the pauses.
type FleetPauseStore interface {
	GetFleetPause(ctx context.Context) (*FleetPause, error)
	// GetAgentPause returns what holds for the agent (see ResolveAgentPause), or
	// ErrNotFound without the agent.
	GetAgentPause(ctx context.Context, agentID string) (AgentPause, error)
	// ChangeFleetPause: see GuardedWriter.
	ChangeFleetPause(ctx context.Context, c FleetPauseChange) (*FleetPause, error)
	// WatchFleetPause returns a channel that gets a value after a change;
	// several changes may give one value, and a value may come without a change.
	// cancel ends the watch.
	WatchFleetPause() (wake <-chan struct{}, cancel func())
}

// ProvisioningAgentPause is the JSON of a workfort.hive.v1 AgentPauseState. The
// revisions are strings, as in ProtoJSON.
type ProvisioningAgentPause struct {
	Paused           bool       `json:"paused,omitempty"`
	Mode             string     `json:"mode,omitempty" enum:"AGENT_PAUSE_MODE_AFTER_TURN,AGENT_PAUSE_MODE_IMMEDIATE"`
	Revision         string     `json:"revision,omitempty"`
	LastStopRevision string     `json:"last_stop_revision,omitempty"`
	Reason           string     `json:"reason,omitempty"`
	PausedAt         *time.Time `json:"paused_at,omitempty"`
	UpdatedBy        string     `json:"updated_by,omitempty"`
}
