// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"time"
)

// AuthzInvalidationKind says what an AuthzInvalidation is about.
type AuthzInvalidationKind string

const (
	// InvalidateDeviceGrant: the allow-list of a device changed (Device).
	InvalidateDeviceGrant AuthzInvalidationKind = "device_grant"
	// InvalidateAgentAccess: the access state of an agent changed, or the agent
	// was deleted (AgentID).
	InvalidateAgentAccess AuthzInvalidationKind = "agent_access"
	// InvalidateTeamMembership: somebody joined or left a team (TeamID, and
	// AgentID for an agent), or the team was deleted (TeamID alone).
	InvalidateTeamMembership AuthzInvalidationKind = "team_membership"
	// InvalidatePolicy: the policy, or a name or role that it goes by, changed.
	InvalidatePolicy AuthzInvalidationKind = "policy"
)

// MaxAuthzInvalidations is how many of the latest invalidations are kept.
const MaxAuthzInvalidations = 10_000

// AuthzInvalidation says that answers of an authorization check may no longer
// hold. It has only the IDs of what changed, never a rule or a grant.
type AuthzInvalidation struct {
	// Seq is the position in the log, in commit order. The store sets it and
	// OccurredAt.
	Seq        uint64
	OccurredAt time.Time
	Kind       AuthzInvalidationKind
	Device     DeviceRef
	AgentID    string
	TeamID     string
}

// AuthzInvalidationPage is part of the log, with the state of the whole log at
// the same moment.
type AuthzInvalidationPage struct {
	// Epoch names the history that the sequence numbers belong to.
	Epoch string
	// LastSeq is the latest number given out, and DroppedThrough the latest one
	// whose invalidation is no longer kept (0: none).
	LastSeq, DroppedThrough uint64
	// Events are in ascending order of Seq.
	Events []AuthzInvalidation
}

// AuthzInvalidationStore is the log of authorization changes. Every write that
// can change the answer of a check adds to it in its own transaction.
type AuthzInvalidationStore interface {
	// ReadAuthzInvalidations returns up to limit invalidations after seq after.
	ReadAuthzInvalidations(ctx context.Context, after uint64, limit int) (*AuthzInvalidationPage, error)
	// RecordPolicyChange adds an InvalidatePolicy for a policy that is not in
	// the store (a policy file).
	RecordPolicyChange(ctx context.Context) error
	// WatchAuthzInvalidations returns a channel that gets a value after the log
	// grew; several changes may give one value, and a value may come without a
	// change. Changes made by another process can go unannounced, so also read
	// now and then without one. cancel ends the watch.
	WatchAuthzInvalidations() (wake <-chan struct{}, cancel func())
}
