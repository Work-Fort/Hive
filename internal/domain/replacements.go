// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

var (
	// ErrReplacementLocked is returned when another holder has an unexpired
	// replacement lock on the agent.
	ErrReplacementLocked = errors.New("agent replacement lock is held")

	// ErrReplacementConflict is returned when a replacement changed since it
	// was read, or when another replacement is already in progress.
	ErrReplacementConflict = errors.New("agent replacement conflict")

	// ErrInvalidAgent is returned when an agent field is malformed.
	ErrInvalidAgent = errors.New("invalid agent")
)

// ReplacementState is the persisted step of an agent replacement.
type ReplacementState string

const (
	ReplacementPending     ReplacementState = "pending"
	ReplacementDraining    ReplacementState = "draining"
	ReplacementStopping    ReplacementState = "stopping"
	ReplacementUpdating    ReplacementState = "updating"
	ReplacementStarting    ReplacementState = "starting"
	ReplacementVerifying   ReplacementState = "verifying"
	ReplacementRollingBack ReplacementState = "rolling_back"
	ReplacementApplied     ReplacementState = "applied"
	ReplacementFailed      ReplacementState = "failed"
)

// Terminal reports whether the replacement is finished.
func (s ReplacementState) Terminal() bool {
	return s == ReplacementApplied || s == ReplacementFailed
}

// What asked for a replacement.
const (
	// ReplacementSourceProfile is a profile change with apply_immediately.
	ReplacementSourceProfile = "profile"
	// ReplacementSourceManual is an explicit replace request.
	ReplacementSourceManual = "manual"
	// ReplacementSourceToolSet is a newly reported image of the agent's tool
	// set. It only changes the image: it ends without a restart when the agent
	// runs the image already.
	ReplacementSourceToolSet = "tool_set"
)

// AgentReplacement is one graceful replacement of an agent's VM contents.
type AgentReplacement struct {
	ID        string
	AgentID   string
	NexusVMID string
	// NodeID is the VM's Nexus node once the VM was stopped. It is not stored.
	NodeID string `json:"-"`
	// TargetRevision is the profile revision the restarted agent must report.
	// It is 0 when no profile resolves.
	TargetRevision int64
	TargetRuntime  string
	State          ReplacementState
	PrevImage      string
	// PrevEnv holds the previous values of only the changed VM environment
	// keys (nil = the key was not set). The values may be secrets: they never
	// leave the store and the replacement worker, and the store clears them in
	// every terminal state.
	PrevEnv map[string]*string `json:"-"`
	// PrevProfile is the agent's own profile from before the profile change
	// that queued the replacement (nil: it had none). It is only meaningful
	// when PrevProfileSaved is set; a rollback then restores it together with
	// the VM image and environment. It holds no keys.
	PrevProfile      *ProfileSpec `json:"-"`
	PrevProfileSaved bool         `json:"-"`
	// TargetImage is empty when the image does not change. While a tool_set
	// replacement is pending, it is the image it was queued for.
	TargetImage string
	// TargetShare is the Nexus share <parent>/<account> that must be the VM's
	// only login share. When it is empty and PrevShares is not nil, the VM must
	// have none.
	TargetShare string `json:"-"`
	// PrevShares are the VM's login shares (<parent> and <parent>/<account>)
	// from before the change. A rollback does not restore them as such, but
	// only the folder of the agent's profile. When it is nil and TargetShare is
	// empty, the replacement leaves the shares alone.
	PrevShares []string `json:"-"`
	// Error is safe to show: it never holds environment values.
	Error string
	// HoldCheck is set when a hold ended the replacement without changing
	// the agent further (see HoldCheck*); HoldID names the hold when known.
	HoldCheck string
	HoldID    string
	// Resize is set when the replacement resized the stopped VM to its wake
	// spec's size, or tried to (see VMResize.Failed).
	Resize         *VMResize
	Actor          string
	Source         string
	DrainStartedAt time.Time
	DrainedAt      time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// Version guards updates against a concurrent writer.
	Version int64
}

// ReplacementLock is an expiring per-agent lease. Whoever replaces an agent,
// Hive or a rollout tool, holds it meanwhile.
type ReplacementLock struct {
	AgentID   string
	Holder    string
	Reason    string
	ExpiresAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

var nexusVMIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// ValidateNexusVMID checks an optional Nexus VM ID.
func ValidateNexusVMID(id string) error {
	if id != "" && !nexusVMIDPattern.MatchString(id) {
		return fmt.Errorf("%w: nexus_vm_id must match %s", ErrInvalidAgent, nexusVMIDPattern)
	}
	return nil
}
