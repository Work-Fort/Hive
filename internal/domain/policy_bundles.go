// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"time"
)

// BundleGrant is one permission of a shared bundle, optionally narrowed by
// scope (scope key to value pattern; empty means everything).
type BundleGrant struct {
	Permission string            `json:"permission"`
	Scope      map[string]string `json:"scope,omitempty"`
}

// PolicyBundle is a named, shared set of grants owned by Hive
// (workfort.policy.v1 Bundle). Privileged is computed from the grants, never
// stored.
type PolicyBundle struct {
	Name        string
	Label       string
	Description string
	Grants      []BundleGrant
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// BundleAssignment is one of Hive's central assignments of a bundle to a
// target: "team:<slug>", "role:<name>" or an agent name.
type BundleAssignment struct {
	ID          string
	Bundle      string
	Target      string
	Scope       map[string]string
	Description string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// BundleStore persists shared bundles and their central assignments. Every
// mutating method runs in a single transaction and increments the bundles
// revision.
type BundleStore interface {
	GetBundlesRevision(ctx context.Context) (int64, error)

	ListPolicyBundles(ctx context.Context) ([]PolicyBundle, error)
	GetPolicyBundle(ctx context.Context, name string) (*PolicyBundle, error)
	CreatePolicyBundle(ctx context.Context, b *PolicyBundle) (int64, error)
	// UpdatePolicyBundle replaces label, description and grants of b.Name.
	UpdatePolicyBundle(ctx context.Context, b *PolicyBundle) (int64, error)
	// DeletePolicyBundle returns ErrHasDependencies while assignments of
	// the bundle exist.
	DeletePolicyBundle(ctx context.Context, name string) (int64, error)

	ListBundleAssignments(ctx context.Context) ([]BundleAssignment, error)
	GetBundleAssignment(ctx context.Context, id string) (*BundleAssignment, error)
	// CreateBundleAssignment returns ErrNotFound when a.Bundle does not exist.
	CreateBundleAssignment(ctx context.Context, a *BundleAssignment) (int64, error)
	UpdateBundleAssignment(ctx context.Context, a *BundleAssignment) (int64, error)
	DeleteBundleAssignment(ctx context.Context, id string) (int64, error)
}
