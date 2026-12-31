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

// Without AllowPrivileged, a rollback may change ordinary bundles and their
// assignments, but no privileged bundle nor an assignment of one.
func TestBundleGuard_Rollback(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	admin, manager := guardTestRules(true), guardTestRules(false)
	must := func(rev int64, err error) int64 {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	rollback := func(rev int64, g domain.BundleGuard) error {
		_, err := s.RollbackBundles(ctx, rev, 0, "", nil, g)
		return err
	}
	bundle := func(name, label string, grants []domain.BundleGrant) *domain.PolicyBundle {
		return &domain.PolicyBundle{Name: name, Label: label, Grants: grants}
	}
	must(s.CreatePolicyBundle(ctx, bundle("boss", "", privilegedGrants()), admin))
	held := must(s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_boss", Bundle: "boss", Target: "team:board"}, admin))

	// Ordinary changes, on the same team, while the privileged ones stay.
	must(s.CreatePolicyBundle(ctx, bundle("reader", "new", ordinaryGrants()), manager))
	added := must(s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba_reader", Bundle: "reader", Target: "team:board"}, manager))
	if err := rollback(held, manager); err != nil {
		t.Errorf("rollback that removes ordinary rows: %v", err)
	}
	if err := rollback(added, manager); err != nil {
		t.Errorf("rollback that adds ordinary rows: %v", err)
	}
	if got, err := s.GetBundleAssignment(ctx, "ba_reader"); err != nil || got.Target != "team:board" {
		t.Errorf("assignment after the rollback = %+v, %v", got, err)
	}

	// Any change of a privileged one is refused, in both directions.
	unassigned := must(s.DeleteBundleAssignment(ctx, "ba_boss", admin))
	if err := rollback(added, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("rollback that assigns a privileged bundle: %v", err)
	}
	gone := must(s.DeletePolicyBundle(ctx, "boss", admin))
	if err := rollback(unassigned, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("rollback that adds a privileged bundle: %v", err)
	}
	if err := rollback(unassigned, admin); err != nil {
		t.Fatal(err)
	}
	if err := rollback(gone, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("rollback that removes a privileged bundle: %v", err)
	}
	must(s.UpdatePolicyBundle(ctx, bundle("boss", "renamed", privilegedGrants()), admin))
	if err := rollback(unassigned, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("rollback that changes a privileged bundle: %v", err)
	}
	must(s.UpdatePolicyBundle(ctx, bundle("boss", "", ordinaryGrants()), admin))
	if err := rollback(unassigned, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("rollback that makes a bundle privileged: %v", err)
	}
	if err := rollback(added, admin); err != nil {
		t.Fatal(err)
	}
	if err := rollback(gone, manager); !errors.Is(err, domain.ErrPrivilegedBundle) {
		t.Errorf("rollback that unassigns a privileged bundle: %v", err)
	}
}

// ReplacePolicy joins a guarded write: it is undone with it.
func TestReplacePolicy_InGuardedWrite(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	next := func(name string) *domain.PolicySnapshot {
		return &domain.PolicySnapshot{Groups: []domain.PolicyGroup{{Name: name, Members: []string{"bot"}}}}
	}
	refused := errors.New("refused")
	if err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		if _, err := tx.ReplacePolicy(ctx, next("undone")); err != nil {
			return err
		}
		return refused
	}); !errors.Is(err, refused) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.GetPolicyGroup(ctx, "undone"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a refused replace was kept: %v", err)
	}
	if err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		_, err := tx.ReplacePolicy(ctx, next("kept"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPolicyGroup(ctx, "kept"); err != nil {
		t.Errorf("replace: %v", err)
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
