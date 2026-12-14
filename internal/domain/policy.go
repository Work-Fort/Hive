// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"time"
)

// PolicyGroup is a named set of principals used by DB-backed authorization
// rules (referenced as "group:<name>"). Protected groups may only be changed
// by policy:admin callers.
type PolicyGroup struct {
	Name        string
	Description string
	Protected   bool
	Members     []string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// PolicyRule grants Capabilities on teams matching Team to Principals.
type PolicyRule struct {
	ID           string
	Team         string
	Principals   []string
	Capabilities []string
	Description  string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// PolicySnapshot is a consistent view of the full DB-backed policy.
type PolicySnapshot struct {
	Revision int64
	Groups   []PolicyGroup
	Rules    []PolicyRule
}

// PolicyStore persists the runtime authorization policy (Decision 0047).
// Every mutating method runs in a single transaction and increments the
// policy revision.
type PolicyStore interface {
	GetPolicySnapshot(ctx context.Context) (*PolicySnapshot, error)
	GetPolicyRevision(ctx context.Context) (int64, error)

	ListPolicyGroups(ctx context.Context) ([]PolicyGroup, error)
	GetPolicyGroup(ctx context.Context, name string) (*PolicyGroup, error)
	CreatePolicyGroup(ctx context.Context, g *PolicyGroup) error
	// UpdatePolicyGroup updates description and protected flag of group g.Name.
	UpdatePolicyGroup(ctx context.Context, g *PolicyGroup) error
	DeletePolicyGroup(ctx context.Context, name string) error
	AddPolicyGroupMember(ctx context.Context, group, principal string) error
	RemovePolicyGroupMember(ctx context.Context, group, principal string) error

	ListPolicyRules(ctx context.Context) ([]PolicyRule, error)
	GetPolicyRule(ctx context.Context, id string) (*PolicyRule, error)
	CreatePolicyRule(ctx context.Context, r *PolicyRule) error
	UpdatePolicyRule(ctx context.Context, r *PolicyRule) error
	DeletePolicyRule(ctx context.Context, id string) error

	// ReplacePolicy atomically replaces every group, member, and rule with
	// the contents of snap (snap.Revision is ignored) and returns the new
	// revision.
	ReplacePolicy(ctx context.Context, snap *PolicySnapshot) (int64, error)
}
