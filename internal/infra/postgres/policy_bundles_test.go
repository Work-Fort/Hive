// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestBundleStore_CRUDAndRevision(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	rev0, err := s.GetBundlesRevision(ctx)
	if err != nil {
		t.Fatalf("GetBundlesRevision: %v", err)
	}
	policyRev0, err := s.GetPolicyRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bump := func(step string, rev int64, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		got, err := s.GetBundlesRevision(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rev != got || rev <= rev0 {
			t.Errorf("%s: revision %d (stored %d) did not increase past %d", step, rev, got, rev0)
		}
		rev0 = rev
	}

	if list, err := s.ListPolicyBundles(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty list = %v, %v", list, err)
	}
	b := &domain.PolicyBundle{Name: "reader", Label: "Reader", Description: "read everything",
		Grants: []domain.BundleGrant{{Permission: "*:*:read"}, {Permission: "combine:repo:write", Scope: map[string]string{"repo": "proto"}}}}
	rev, err := s.CreatePolicyBundle(ctx, b, domain.BundleGuard{})
	bump("create bundle", rev, err)
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader"}, domain.BundleGuard{}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate bundle err = %v", err)
	}
	got, err := s.GetPolicyBundle(ctx, "reader")
	if err != nil || got.Label != "Reader" || len(got.Grants) != 2 || got.Grants[1].Scope["repo"] != "proto" || got.CreatedAt.IsZero() {
		t.Fatalf("GetPolicyBundle = %+v, %v", got, err)
	}
	if _, err := s.GetPolicyBundle(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get missing bundle err = %v", err)
	}
	got.Grants = got.Grants[:1]
	got.Description = "reads"
	rev, err = s.UpdatePolicyBundle(ctx, got, domain.BundleGuard{})
	bump("update bundle", rev, err)
	if got, _ = s.GetPolicyBundle(ctx, "reader"); len(got.Grants) != 1 || got.Description != "reads" {
		t.Errorf("after update = %+v", got)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "missing"}, domain.BundleGuard{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update missing bundle err = %v", err)
	}

	a := &domain.BundleAssignment{ID: "ba_1", Bundle: "reader", Target: "team:core", Scope: map[string]string{"repo": "hive"}, Description: "core reads"}
	rev, err = s.CreateBundleAssignment(ctx, a, domain.BundleGuard{})
	bump("create assignment", rev, err)
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_1", Bundle: "reader", Target: "x"}, domain.BundleGuard{}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate assignment err = %v", err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_2", Bundle: "missing", Target: "x"}, domain.BundleGuard{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("assignment of missing bundle err = %v", err)
	}
	ga, err := s.GetBundleAssignment(ctx, "ba_1")
	if err != nil || ga.Target != "team:core" || ga.Scope["repo"] != "hive" || ga.Description != "core reads" {
		t.Fatalf("GetBundleAssignment = %+v, %v", ga, err)
	}
	ga.Target = "role:lead"
	ga.Scope = nil
	rev, err = s.UpdateBundleAssignment(ctx, ga, domain.BundleGuard{})
	bump("update assignment", rev, err)
	if list, err := s.ListBundleAssignments(ctx); err != nil || len(list) != 1 || list[0].Target != "role:lead" || len(list[0].Scope) != 0 {
		t.Errorf("list assignments = %+v, %v", list, err)
	}
	if _, err := s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "nope", Bundle: "reader", Target: "x"}, domain.BundleGuard{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update missing assignment err = %v", err)
	}

	if _, err := s.DeletePolicyBundle(ctx, "reader", domain.BundleGuard{}); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("delete assigned bundle err = %v", err)
	}
	rev, err = s.DeleteBundleAssignment(ctx, "ba_1", domain.BundleGuard{})
	bump("delete assignment", rev, err)
	if _, err := s.DeleteBundleAssignment(ctx, "ba_1", domain.BundleGuard{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete missing assignment err = %v", err)
	}
	rev, err = s.DeletePolicyBundle(ctx, "reader", domain.BundleGuard{})
	bump("delete bundle", rev, err)
	if _, err := s.DeletePolicyBundle(ctx, "reader", domain.BundleGuard{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete missing bundle err = %v", err)
	}

	if after, _ := s.GetPolicyRevision(ctx); after != policyRev0 {
		t.Errorf("policy revision changed %d -> %d; bundles have their own revision", policyRev0, after)
	}
}
