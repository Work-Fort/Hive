// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestBundleRevisions_SavedAndRolledBack(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	author := domain.BundleGuard{Author: "mia"}

	r1, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Grants: ordinaryGrants()}, author)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "a1", Bundle: "reader", Target: "team:core"}, author); err != nil {
		t.Fatal(err)
	}
	target, err := s.GetBundlesRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	orig, err := s.GetPolicyBundle(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteBundleAssignment(ctx, "a1", author); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "writer", Grants: []domain.BundleGrant{{Permission: "*:*:write"}}}, author); err != nil {
		t.Fatal(err)
	}

	revs, err := s.ListBundlesRevisions(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	// Baseline, create, assign, unassign, create.
	if len(revs) != 5 || revs[0].Revision != target+2 || revs[4].Revision != r1-1 || revs[4].Note != "baseline" {
		t.Fatalf("revisions = %+v", revs)
	}
	if revs[0].CreatedBy != "mia" || len(revs[0].Sha256) != 64 || revs[0].CreatedAt.IsZero() {
		t.Errorf("newest = %+v", revs[0])
	}
	if page, _ := s.ListBundlesRevisions(ctx, revs[1].Revision, 2); len(page) != 2 || page[0].Revision != revs[2].Revision {
		t.Errorf("page = %+v", page)
	}

	meta, snap, err := s.GetBundlesRevisionSnapshot(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Bundles) != 1 || len(snap.Assignments) != 1 || snap.Assignments[0].Target != "team:core" {
		t.Errorf("snapshot = %+v", snap)
	}

	validated := false
	rb, err := s.RollbackBundles(ctx, target, target+2, "undo", func(*domain.BundlesSnapshot) error { validated = true; return nil }, author)
	if err != nil {
		t.Fatal(err)
	}
	if !validated || rb.Revision != target+3 || rb.RolledBackFrom == nil || *rb.RolledBackFrom != target || rb.Sha256 != meta.Sha256 || rb.Note != "undo" {
		t.Errorf("rollback = %+v", rb)
	}
	got, err := s.ListPolicyBundles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "reader" || !got[0].CreatedAt.Equal(orig.CreatedAt) {
		t.Errorf("bundles after rollback = %+v (created %v)", got, orig.CreatedAt)
	}
	if as, _ := s.ListBundleAssignments(ctx); len(as) != 1 || as[0].ID != "a1" {
		t.Errorf("assignments after rollback = %+v", as)
	}

	// Refusals leave everything as it was.
	refused := errors.New("refused")
	if _, err := s.RollbackBundles(ctx, r1-1, 0, "", func(*domain.BundlesSnapshot) error { return refused }, author); !errors.Is(err, refused) {
		t.Errorf("validate error = %v", err)
	}
	if _, err := s.RollbackBundles(ctx, r1-1, target, "", nil, author); !errors.Is(err, domain.ErrRevisionConflict) {
		t.Errorf("stale base = %v", err)
	}
	if _, err := s.RollbackBundles(ctx, 9999, 0, "", nil, author); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown revision = %v", err)
	}
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "padmin", Grants: privilegedGrants()}, guardTestRules(false)); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("privileged create without admin = %v", err)
	}
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "padmin", Grants: privilegedGrants()}, guardTestRules(true)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollbackBundles(ctx, target, 0, "", nil, guardTestRules(false)); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("privileged rollback without admin = %v", err)
	}
	if rev, _ := s.GetBundlesRevision(ctx); rev != target+4 {
		t.Errorf("revision = %d, want %d", rev, target+4)
	}
	if _, err := s.RollbackBundles(ctx, target, 0, "", nil, guardTestRules(true)); err != nil {
		t.Errorf("privileged rollback as admin = %v", err)
	}
}
