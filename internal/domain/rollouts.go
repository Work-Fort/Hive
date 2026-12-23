// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"time"
)

var (
	// ErrRolloutActive is returned when a rollout is created while another one
	// is running, paused or being cancelled (only one may be active).
	ErrRolloutActive = errors.New("another account rollout is active")

	// ErrRolloutConflict is returned when a rollout changed since it was read,
	// or when a request does not fit its current state.
	ErrRolloutConflict = errors.New("account rollout conflict")
)

// RolloutState is the state of an account rollout.
type RolloutState string

const (
	// RolloutRunning switches one agent after the other.
	RolloutRunning RolloutState = "running"
	// RolloutPaused starts no further agent. A rollout pauses by itself when
	// an agent fails; an agent that is switching when it is paused finishes.
	RolloutPaused RolloutState = "paused"
	// RolloutCancelling waits for the agent that is switching, then cancels.
	RolloutCancelling RolloutState = "cancelling"
	// RolloutDone is final: every agent was handled.
	RolloutDone RolloutState = "done"
	// RolloutCancelled is final: the agents that were not switched yet were
	// left unchanged.
	RolloutCancelled RolloutState = "cancelled"
	// RolloutFailed is final: the rollout could not go on at all (for example
	// its account was deleted).
	RolloutFailed RolloutState = "failed"
)

// Active reports whether the rollout is unfinished. At most one rollout is
// active at a time.
func (s RolloutState) Active() bool {
	return s == RolloutRunning || s == RolloutPaused || s == RolloutCancelling
}

// RolloutAgentStatus is the status of one agent in a rollout.
type RolloutAgentStatus string

const (
	// RolloutAgentWaiting has not been started.
	RolloutAgentWaiting RolloutAgentStatus = "waiting"
	// RolloutAgentDraining has its new profile and finishes its current turn.
	RolloutAgentDraining RolloutAgentStatus = "draining"
	// RolloutAgentRestarting is being restarted and verified.
	RolloutAgentRestarting RolloutAgentStatus = "restarting"
	// RolloutAgentSwitched runs on the new account (verified).
	RolloutAgentSwitched RolloutAgentStatus = "switched"
	// RolloutAgentUpdated has the new profile, but there was nothing to
	// restart: it applies to the next worker or the next start (not verified).
	RolloutAgentUpdated RolloutAgentStatus = "updated"
	// RolloutAgentPending has the new profile and is waiting for its next
	// turn: a switched-on agent without a Nexus VM, which applies the new
	// revision in place at a turn boundary. Its applied-profile report makes
	// it switched (it reached ToRevision) or failed (a report after the switch
	// still names an older revision). The rollout does not wait for it.
	RolloutAgentPending RolloutAgentStatus = "pending"
	// RolloutAgentFailed was returned to its previous profile; Reason says why.
	RolloutAgentFailed RolloutAgentStatus = "failed"
	// RolloutAgentSkipped was not changed; Reason says why.
	RolloutAgentSkipped RolloutAgentStatus = "skipped"
	// RolloutAgentCancelled was not changed because the rollout was cancelled.
	RolloutAgentCancelled RolloutAgentStatus = "cancelled"
)

// InProgress reports whether the agent is being switched right now.
func (s RolloutAgentStatus) InProgress() bool {
	return s == RolloutAgentDraining || s == RolloutAgentRestarting
}

// Settled reports whether nothing is left for the rollout to do for the agent.
// A pending agent is settled: only its own report moves it on.
func (s RolloutAgentStatus) Settled() bool {
	switch s {
	case RolloutAgentSwitched, RolloutAgentUpdated, RolloutAgentPending, RolloutAgentSkipped, RolloutAgentCancelled:
		return true
	}
	return false
}

// Done reports whether the agent ended up on the new account.
func (s RolloutAgentStatus) Done() bool {
	return s == RolloutAgentSwitched || s == RolloutAgentUpdated
}

// RolloutAction is what a rollout plans for an agent.
type RolloutAction string

const (
	// RolloutActionSwitch saves the profile and replaces the agent's VM.
	RolloutActionSwitch RolloutAction = "switch"
	// RolloutActionUpdate only saves the profile: the agent has no VM of its
	// own, is switched off, or Hive cannot replace agents. A switched-on agent
	// without a VM then waits as pending for its next turn (see
	// RolloutAgentPending).
	RolloutActionUpdate RolloutAction = "update"
	// RolloutActionSkip leaves the agent unchanged.
	RolloutActionSkip RolloutAction = "skip"
)

// RolloutScope is how the agents of a rollout were chosen.
type RolloutScope string

const (
	RolloutScopeAll    RolloutScope = "all"
	RolloutScopeTeam   RolloutScope = "team"
	RolloutScopeAgents RolloutScope = "agents"
)

// AccountRollout switches many agents to another account, one at a time.
type AccountRollout struct {
	ID      string
	State   RolloutState
	Account string
	// Model is the model asked for; empty keeps each agent's model where the
	// account offers it.
	Model  string
	Preset string
	Scope  RolloutScope
	// Auto marks a rollout started by the auto switch call (scope agents):
	// it never pauses at a failed agent, and only the auto switch
	// permission may read it.
	Auto    bool
	TeamID  string
	Actor   string
	Message string // why it paused or failed; safe to show
	// Confirmed records that the caller accepted the warning that no agent
	// would be left on another account.
	Confirmed  bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
	FinishedAt time.Time
	// Version guards updates against a concurrent writer.
	Version int64
	Agents  []*RolloutAgent
}

// Counts returns how many agents ended up on the new account and how many the
// rollout covers in total (skipped agents excluded). Pending agents count in
// total but not in done.
func (r *AccountRollout) Counts() (done, total int) {
	for _, a := range r.Agents {
		if a.Action == RolloutActionSkip {
			continue
		}
		total++
		if a.Status.Done() {
			done++
		}
	}
	return done, total
}

// RolloutAgent is one agent of a rollout.
type RolloutAgent struct {
	RolloutID string
	AgentID   string
	// Position orders the agents; they are switched in this order.
	Position  int
	AgentName string
	TeamID    string
	Action    RolloutAction
	Status    RolloutAgentStatus
	// Reason says why the agent is skipped or failed, or how an update
	// applies. It is safe to show.
	Reason      string
	FromAccount string
	FromModel   string
	ToModel     string
	// PrevProfile is the agent's own profile before the switch, nil when it
	// had none. PrevSaved tells whether PrevProfile was recorded yet.
	PrevProfile   *ProfileSpec
	PrevSaved     bool
	ReplacementID string
	// HoldCheck is set when the agent was skipped because of a hold (see
	// HoldCheck*); HoldID names the hold when known.
	HoldCheck string
	HoldID    string
	// ToRevision is the profile revision a pending agent must report applied;
	// PendingSince is when it began waiting (zero when it never was pending).
	ToRevision   int64
	PendingSince time.Time
	UpdatedAt    time.Time
}

// Pending returns how many agents wait for their next turn.
func (r *AccountRollout) Pending() int {
	n := 0
	for _, a := range r.Agents {
		if a.Status == RolloutAgentPending {
			n++
		}
	}
	return n
}
