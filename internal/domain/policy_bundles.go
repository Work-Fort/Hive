// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrPrivilegedBundle is returned when a bundle write touches a
	// privileged bundle without BundleGuard.AllowPrivileged.
	ErrPrivilegedBundle = errors.New("privileged bundle")

	// ErrPrivilegedScoped is returned when a write would leave a privileged
	// bundle with a scoped assignment.
	ErrPrivilegedScoped = errors.New("privileged bundle with a scoped assignment")
)

// BundleGuard carries the privileged-bundle rules a store write checks in
// the same transaction as the write, so concurrent writes can't get past
// them. The store doesn't know which permissions are privileged; the
// caller passes that decision in.
type BundleGuard struct {
	// Privileged reports whether grants make a bundle privileged. Nil means
	// no bundle is privileged.
	Privileged func(grants []BundleGrant) bool
	// UnscopedOnly reports whether grants make a bundle one that can't have
	// scoped assignments. Nil means every privileged bundle.
	UnscopedOnly func(grants []BundleGrant) bool
	// ProtectedTarget reports whether an assignment target applies to an
	// admin, so that only AllowPrivileged writes may assign to it, change its
	// assignments or change the bundles assigned to it. Nil means no target is.
	ProtectedTarget func(target string) bool
	// AllowPrivileged lets the write create, change or remove privileged
	// bundles, their assignments and assignments to protected targets (the
	// caller holds policy:admin).
	AllowPrivileged bool
	// Author is the principal recorded on the revision the write saves.
	Author string
	// BaseRevision, when non-zero, is the bundles revision the caller's
	// change is based on (optimistic concurrency). The write fails with a
	// *RevisionConflictError, saving nothing, unless it is still the
	// current revision when the write's transaction holds the revision.
	BaseRevision int64
}

// IsPrivileged reports whether grants are privileged under g.
func (g BundleGuard) IsPrivileged(grants []BundleGrant) bool {
	return g.Privileged != nil && g.Privileged(grants)
}

// IsUnscopedOnly reports whether a bundle with grants can't have scoped
// assignments under g.
func (g BundleGuard) IsUnscopedOnly(grants []BundleGrant) bool {
	if g.UnscopedOnly == nil {
		return g.IsPrivileged(grants)
	}
	return g.UnscopedOnly(grants)
}

// CheckTarget returns ErrPrivilegedBundle when g doesn't allow assignments to
// target, or the bundles they give it, to be created, changed or removed.
func (g BundleGuard) CheckTarget(target string) error {
	if g.AllowPrivileged || g.ProtectedTarget == nil || !g.ProtectedTarget(target) {
		return nil
	}
	return fmt.Errorf("%w: assignment target %q applies to an admin", ErrPrivilegedBundle, target)
}

// IsUnscoped reports whether scope counts as unscoped for privileged
// permissions (workfort.policy.v1): it is empty, or every value is "*"
// ({team: "*"} matches every resource). Any other value, including "self"
// and the pattern "team:*", is scoped.
func IsUnscoped(scope map[string]string) bool {
	for _, v := range scope {
		if v != "*" {
			return false
		}
	}
	return true
}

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
// mutating method runs in a single transaction, increments the bundles
// revision and saves an immutable BundlesRevision of the result. Methods taking a BundleGuard enforce it in that transaction:
// ErrPrivilegedBundle when a privileged bundle (before or after the write)
// or an assignment to a protected target is touched without AllowPrivileged,
// ErrPrivilegedScoped when an unscoped-only bundle would end up with a scoped
// assignment, and ErrRevisionConflict when
// a non-zero BaseRevision is not the current revision.
type BundleStore interface {
	GetBundlesRevision(ctx context.Context) (int64, error)

	ListPolicyBundles(ctx context.Context) ([]PolicyBundle, error)
	GetPolicyBundle(ctx context.Context, name string) (*PolicyBundle, error)
	CreatePolicyBundle(ctx context.Context, b *PolicyBundle, guard BundleGuard) (int64, error)
	// UpdatePolicyBundle replaces label, description and grants of b.Name
	// and sets b.CreatedAt and b.UpdatedAt. The guard also covers the targets
	// the bundle is assigned to.
	UpdatePolicyBundle(ctx context.Context, b *PolicyBundle, guard BundleGuard) (int64, error)
	// DeletePolicyBundle returns ErrHasDependencies while assignments of
	// the bundle exist.
	DeletePolicyBundle(ctx context.Context, name string, guard BundleGuard) (int64, error)

	ListBundleAssignments(ctx context.Context) ([]BundleAssignment, error)
	GetBundleAssignment(ctx context.Context, id string) (*BundleAssignment, error)
	// CreateBundleAssignment returns ErrNotFound when a.Bundle does not exist.
	CreateBundleAssignment(ctx context.Context, a *BundleAssignment, guard BundleGuard) (int64, error)
	// UpdateBundleAssignment also checks the guard against the bundle the
	// assignment had before.
	UpdateBundleAssignment(ctx context.Context, a *BundleAssignment, guard BundleGuard) (int64, error)
	DeleteBundleAssignment(ctx context.Context, id string, guard BundleGuard) (int64, error)

	// ListBundlesRevisions returns up to limit saved revisions older than
	// before (0 = newest), newest first.
	ListBundlesRevisions(ctx context.Context, before int64, limit int) ([]BundlesRevision, error)
	// GetBundlesRevisionSnapshot returns a saved revision and its snapshot,
	// or ErrNotFound.
	GetBundlesRevisionSnapshot(ctx context.Context, revision int64) (*BundlesRevision, *BundlesSnapshot, error)
	// RollbackBundles replaces every bundle and assignment with the snapshot
	// of revision and saves the result as a new revision with
	// RolledBackFrom set. validate runs on the snapshot in the transaction;
	// its error aborts the rollback unchanged. The guard applies to every
	// bundle or assignment the rollback changes. A non-zero baseRevision
	// (or, when it is zero, guard.BaseRevision) that is not the current
	// revision returns ErrRevisionConflict.
	RollbackBundles(ctx context.Context, revision, baseRevision int64, note string, validate func(*BundlesSnapshot) error, guard BundleGuard) (*BundlesRevision, error)
}

// ErrRevisionConflict is returned when a write names a base revision that
// is no longer the current one. Stores return it as *RevisionConflictError.
var ErrRevisionConflict = errors.New("revision conflict")

// RevisionConflictError is the ErrRevisionConflict of a bundle write: the
// base revision the caller sent and the current revision it lost to.
type RevisionConflictError struct {
	Base    int64
	Current int64
}

func (e *RevisionConflictError) Error() string {
	return fmt.Sprintf("%s: base revision %d is not the current revision %d", ErrRevisionConflict, e.Base, e.Current)
}

func (e *RevisionConflictError) Is(target error) bool { return target == ErrRevisionConflict }

// BundlesSnapshot is the full content of the shared bundles and central
// assignments at one revision, bundles ordered by name and assignments by
// ID. Timestamps are not part of it.
type BundlesSnapshot struct {
	Bundles     []PolicyBundle
	Assignments []BundleAssignment
}

// BundlesRevision is the metadata of one immutable saved revision of the
// shared bundles (workfort.policy.v1 PolicyRevision).
type BundlesRevision struct {
	Revision int64
	// Sha256 is the hex SHA-256 of the stored canonical snapshot.
	Sha256    string
	CreatedBy string
	Note      string
	CreatedAt time.Time
	// RolledBackFrom is set when a rollback to that revision saved this one.
	RolledBackFrom *int64
}
