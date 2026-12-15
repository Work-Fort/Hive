// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"time"
)

// ErrSwitchConflict is returned when an agent's switch changed since it was
// read.
var ErrSwitchConflict = errors.New("agent switch conflict")

// SwitchStep is the persisted step of switching an agent on or off.
type SwitchStep string

const (
	// SwitchOn is final: the agent is in service. Error then says why it could
	// not be switched off.
	SwitchOn SwitchStep = "on"

	// SwitchQueued waits for the agent's replacement lock. Nothing was done yet.
	SwitchQueued   SwitchStep = "queued"
	SwitchDraining SwitchStep = "draining"
	SwitchStopping SwitchStep = "stopping"
	// SwitchOff is final: the VM is stopped and stays so.
	SwitchOff SwitchStep = "off"

	// SwitchResuming undoes a switch-off that was not finished.
	SwitchResuming  SwitchStep = "resuming"
	SwitchUpdating  SwitchStep = "updating"
	SwitchStarting  SwitchStep = "starting"
	SwitchVerifying SwitchStep = "verifying"
	// SwitchFailed is final: the agent is wanted on, but did not become ready.
	SwitchFailed SwitchStep = "failed"
)

// Settled reports whether nothing is left to do.
func (s SwitchStep) Settled() bool {
	return s == SwitchOn || s == SwitchOff || s == SwitchFailed
}

// AgentSwitch takes an agent out of service and brings it back.
type AgentSwitch struct {
	// Enabled is the wanted state.
	Enabled bool
	Step    SwitchStep
	// Now stops the VM without waiting for the current turn.
	Now bool
	// TargetRevision is the profile revision the started agent must report.
	TargetRevision int64 `json:"-"`
	// Error is safe to show: it never holds environment values.
	Error string
	// ChangedBy and ChangedAt tell who last changed the wanted state, or asked
	// to stop now. Empty for an agent that was never switched.
	ChangedBy string
	ChangedAt time.Time
	// Version guards updates against a concurrent writer.
	Version int64 `json:"-"`
}
