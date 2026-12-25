// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// The privileged-bundle rules run inside the store transactions, so both
// orders of "make the bundle privileged" and "assign it with a scope" are
// refused by whichever write comes second (wi_d76439f7).

const guardTestPrivileged = "hive:policy:admin"

func guardTestRules(admin bool) domain.BundleGuard {
	return domain.BundleGuard{AllowPrivileged: admin, Privileged: func(grants []domain.BundleGrant) bool {
		for _, g := range grants {
			if g.Permission == guardTestPrivileged {
				return true
			}
		}
		return false
	}}
}

func ordinaryGrants() []domain.BundleGrant { return []domain.BundleGrant{{Permission: "*:*:read"}} }

func privilegedGrants() []domain.BundleGrant {
	return []domain.BundleGrant{{Permission: "*:*:read"}, {Permission: guardTestPrivileged}}
}

func TestBundleGuard_ScopedAssignmentThenPrivileged(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin, manager := guardTestRules(true), guardTestRules(false)

	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_plain", Bundle: "ops", Target: "team:core"}, manager); err != nil {
		t.Fatalf("unscoped assignment: %v", err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_scoped", Bundle: "ops", Target: "team:core",
		Scope: map[string]string{"repo": "hive"}}, manager); err != nil {
		t.Fatalf("scoped assignment of an ordinary bundle: %v", err)
	}
	rev, _ := s.GetBundlesRevision(ctx)

	_, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}, admin)
	if !errors.Is(err, domain.ErrPrivilegedScoped) {
		t.Fatalf("privileged update with a scoped assignment err = %v, want ErrPrivilegedScoped", err)
	}
	if got, _ := s.GetPolicyBundle(ctx, "ops"); len(got.Grants) != 1 {
		t.Errorf("refused update changed the bundle: %+v", got.Grants)
	}
	if after, _ := s.GetBundlesRevision(ctx); after != rev {
		t.Errorf("refused update bumped the revision %d -> %d", rev, after)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("non-admin privileged update err = %v, want ErrPrivilegedBundle", err)
	}

	if _, err := s.DeleteBundleAssignment(ctx, "ba_scoped", manager); err != nil {
		t.Fatal(err)
	}
	b := &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}
	if _, err := s.UpdatePolicyBundle(ctx, b, admin); err != nil {
		t.Fatalf("privileged update with only unscoped assignments: %v", err)
	}
	if b.CreatedAt.IsZero() || b.UpdatedAt.IsZero() {
		t.Errorf("update did not set timestamps: %+v", b)
	}
}

func TestBundleGuard_PrivilegedThenScopedAssignment(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin, manager := guardTestRules(true), guardTestRules(false)

	for _, name := range []string{"ops", "plain"} {
		if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_1", Bundle: "plain", Target: "team:core",
		Scope: map[string]string{"repo": "hive"}}, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}, admin); err != nil {
		t.Fatal(err)
	}
	scoped := map[string]string{"repo": "hive"}

	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_2", Bundle: "ops", Target: "team:core", Scope: scoped}, admin); !errors.Is(err, domain.ErrPrivilegedScoped) {
		t.Errorf("admin scoped assignment of a privileged bundle err = %v, want ErrPrivilegedScoped", err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_2", Bundle: "ops", Target: "team:core"}, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("non-admin assignment of a privileged bundle err = %v, want ErrPrivilegedBundle", err)
	}
	// Moving the scoped assignment onto the privileged bundle is refused too.
	if _, err := s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_1", Bundle: "ops", Target: "team:core", Scope: scoped}, admin); !errors.Is(err, domain.ErrPrivilegedScoped) {
		t.Errorf("move scoped assignment onto privileged bundle err = %v, want ErrPrivilegedScoped", err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_2", Bundle: "ops", Target: "team:core"}, admin); err != nil {
		t.Fatalf("admin unscoped assignment of a privileged bundle: %v", err)
	}
	if _, err := s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_2", Bundle: "ops", Target: "team:core", Scope: scoped}, admin); !errors.Is(err, domain.ErrPrivilegedScoped) {
		t.Errorf("adding a scope to a privileged assignment err = %v, want ErrPrivilegedScoped", err)
	}
	// A non-admin can't take the privileged bundle away from its holder.
	if _, err := s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_2", Bundle: "plain", Target: "team:core"}, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("non-admin move away from privileged bundle err = %v, want ErrPrivilegedBundle", err)
	}
	if _, err := s.DeleteBundleAssignment(ctx, "ba_2", manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("non-admin delete of privileged assignment err = %v, want ErrPrivilegedBundle", err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: ordinaryGrants()}, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("non-admin update of privileged bundle err = %v, want ErrPrivilegedBundle", err)
	}
	if _, err := s.DeleteBundleAssignment(ctx, "ba_2", admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeletePolicyBundle(ctx, "ops", manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("non-admin delete of privileged bundle err = %v, want ErrPrivilegedBundle", err)
	}
	if _, err := s.DeletePolicyBundle(ctx, "ops", admin); err != nil {
		t.Errorf("admin delete of privileged bundle: %v", err)
	}
}

// TestBundleGuard_ConcurrentPrivilegeAndScope races "make the bundle
// privileged" against "assign it with a scope" and checks that at most one
// of them wins and that no privileged bundle ends up with a scoped
// assignment.
func TestBundleGuard_ConcurrentPrivilegeAndScope(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin, manager := guardTestRules(true), guardTestRules(false)

	for i := range 20 {
		name := fmt.Sprintf("race-%d", i)
		if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var updErr, asgErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, updErr = s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: privilegedGrants()}, admin)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, asgErr = s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_" + name, Bundle: name, Target: "team:core",
				Scope: map[string]string{"repo": "hive"}}, manager)
		}()
		close(start)
		wg.Wait()

		if (updErr == nil) == (asgErr == nil) {
			t.Fatalf("%s: exactly one write must win: update err = %v, assignment err = %v", name, updErr, asgErr)
		}
		if updErr != nil && !errors.Is(updErr, domain.ErrPrivilegedScoped) {
			t.Fatalf("%s: update err = %v, want ErrPrivilegedScoped", name, updErr)
		}
		if asgErr != nil && !errors.Is(asgErr, domain.ErrPrivilegedBundle) {
			t.Fatalf("%s: assignment err = %v, want ErrPrivilegedBundle", name, asgErr)
		}
		b, err := s.GetPolicyBundle(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if admin.IsPrivileged(b.Grants) {
			list, err := s.ListBundleAssignments(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range list {
				if a.Bundle == name && len(a.Scope) > 0 {
					t.Fatalf("%s: privileged bundle has scoped assignment %q", name, a.ID)
				}
			}
		}
	}
}

// A scope whose every value is "*" counts as unscoped (policy v1), so the
// store accepts it on a privileged bundle in both orders; "self" and
// "team:*" stay scoped.
func TestBundleGuard_StarScopeCountsAsUnscoped(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin := guardTestRules(true)
	star := map[string]string{"team": "*"}

	for _, name := range []string{"ops", "later"} {
		if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}, admin); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"self", "team:*", "team:core"} {
		if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_x", Bundle: "ops", Target: "team:core",
			Scope: map[string]string{"team": v}}, admin); !errors.Is(err, domain.ErrPrivilegedScoped) {
			t.Errorf("scope team=%q on a privileged bundle err = %v, want ErrPrivilegedScoped", v, err)
		}
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_star", Bundle: "ops", Target: "team:core", Scope: star}, admin); err != nil {
		t.Fatalf("scope team=* on a privileged bundle: %v", err)
	}

	// The other order: a team=* assignment doesn't stop the bundle becoming
	// privileged, a self one does.
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_later", Bundle: "later", Target: "team:core", Scope: star}, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_self", Bundle: "later", Target: "team:core",
		Scope: map[string]string{"team": "self"}}, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "later", Grants: privilegedGrants()}, admin); !errors.Is(err, domain.ErrPrivilegedScoped) {
		t.Fatalf("privileged update with a self assignment err = %v, want ErrPrivilegedScoped", err)
	}
	if _, err := s.DeleteBundleAssignment(ctx, "ba_self", admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "later", Grants: privilegedGrants()}, admin); err != nil {
		t.Fatalf("privileged update with only a team=* assignment: %v", err)
	}
}

// Without AllowPrivileged, an assignment of an ordinary bundle can't be
// created for, moved to or from, or deleted from a protected target.
func TestBundleGuard_ProtectedTarget(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin, manager := guardTestRules(true), guardTestRules(false)
	for _, g := range []*domain.BundleGuard{&admin, &manager} {
		g.ProtectedTarget = func(target string) bool { return target == "team:board" }
	}
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Grants: ordinaryGrants()}, manager); err != nil {
		t.Fatal(err)
	}
	board := func(id string) *domain.BundleAssignment {
		return &domain.BundleAssignment{ID: id, Bundle: "reader", Target: "team:board"}
	}
	core := func(id string) *domain.BundleAssignment {
		return &domain.BundleAssignment{ID: id, Bundle: "reader", Target: "team:core"}
	}
	if _, err := s.CreateBundleAssignment(ctx, board("ba_board"), admin); err != nil {
		t.Fatalf("admin: %v", err)
	}
	if _, err := s.CreateBundleAssignment(ctx, core("ba_core"), manager); err != nil {
		t.Fatalf("ordinary target: %v", err)
	}
	_, create := s.CreateBundleAssignment(ctx, board("ba_new"), manager)
	_, moveTo := s.UpdateBundleAssignment(ctx, board("ba_core"), manager)
	_, moveFrom := s.UpdateBundleAssignment(ctx, core("ba_board"), manager)
	_, del := s.DeleteBundleAssignment(ctx, "ba_board", manager)
	for name, err := range map[string]error{"create": create, "move to": moveTo, "move from": moveFrom, "delete": del} {
		if !errors.Is(err, domain.ErrPrivilegedBundle) {
			t.Errorf("%s err = %v, want ErrPrivilegedBundle", name, err)
		}
	}
	if _, err := s.DeleteBundleAssignment(ctx, "ba_core", manager); err != nil {
		t.Errorf("delete an ordinary assignment: %v", err)
	}
	// Nor can the bundle itself change while a protected target has it.
	reader := func() *domain.PolicyBundle {
		return &domain.PolicyBundle{Name: "reader", Label: "x", Grants: ordinaryGrants()}
	}
	if _, err := s.UpdatePolicyBundle(ctx, reader(), manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("update a bundle of a protected target err = %v, want ErrPrivilegedBundle", err)
	}
	if got, _ := s.GetPolicyBundle(ctx, "reader"); got.Label != "" {
		t.Errorf("refused update changed the bundle: %+v", got)
	}
	if _, err := s.UpdatePolicyBundle(ctx, reader(), admin); err != nil {
		t.Errorf("admin update: %v", err)
	}
	if _, err := s.DeleteBundleAssignment(ctx, "ba_board", admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, reader(), manager); err != nil {
		t.Errorf("update after the protected assignment is gone: %v", err)
	}
}

// A privileged bundle that isn't unscoped-only may have scoped assignments.
func TestBundleGuard_ScopablePrivileged(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin, manager := guardTestRules(true), guardTestRules(false)
	never := func([]domain.BundleGrant) bool { return false }
	admin.UnscopedOnly, manager.UnscopedOnly = never, never
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}, admin); err != nil {
		t.Fatal(err)
	}
	a := &domain.BundleAssignment{ID: "ba_1", Bundle: "ops", Target: "team:core", Scope: map[string]string{"team": "self"}}
	if _, err := s.CreateBundleAssignment(ctx, a, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("manager err = %v, want ErrPrivilegedBundle", err)
	}
	if _, err := s.CreateBundleAssignment(ctx, a, admin); err != nil {
		t.Errorf("admin: %v", err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "ops", Grants: privilegedGrants()}, admin); err != nil {
		t.Errorf("update with a scoped assignment: %v", err)
	}
}
