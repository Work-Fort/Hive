// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores.

func wantRevisionConflict(t *testing.T, what string, err error, current int64) {
	t.Helper()
	var c *domain.RevisionConflictError
	if !errors.As(err, &c) || !errors.Is(err, domain.ErrRevisionConflict) {
		t.Fatalf("%s: err = %v, want a revision conflict", what, err)
	}
	if c.Current != current {
		t.Fatalf("%s: conflict current = %d, want %d", what, c.Current, current)
	}
}

func TestBundleBaseRevision_EveryWriteChecksIt(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "a1", Bundle: "reader", Target: "team:core"}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	cur, err := s.GetBundlesRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stale := domain.BundleGuard{Author: "mia", BaseRevision: cur - 1}
	writes := map[string]func() error{
		"create bundle": func() error {
			_, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "writer", Grants: ordinaryGrants()}, stale)
			return err
		},
		"update bundle": func() error {
			_, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Label: "x", Grants: ordinaryGrants()}, stale)
			return err
		},
		"delete bundle": func() error {
			_, err := s.DeletePolicyBundle(ctx, "reader", stale)
			return err
		},
		"create assignment": func() error {
			_, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "a2", Bundle: "reader", Target: "team:web"}, stale)
			return err
		},
		"update assignment": func() error {
			_, err := s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "a1", Bundle: "reader", Target: "team:web"}, stale)
			return err
		},
		"delete assignment": func() error {
			_, err := s.DeleteBundleAssignment(ctx, "a1", stale)
			return err
		},
		"rollback (argument)": func() error {
			_, err := s.RollbackBundles(ctx, cur-1, cur-1, "", nil, domain.BundleGuard{})
			return err
		},
		"rollback (guard)": func() error {
			_, err := s.RollbackBundles(ctx, cur-1, 0, "", nil, stale)
			return err
		},
	}
	for what, write := range writes {
		wantRevisionConflict(t, what, write(), cur)
	}
	if got, _ := s.GetBundlesRevision(ctx); got != cur {
		t.Fatalf("revision = %d after refused writes, want %d", got, cur)
	}
	if revs, _ := s.ListBundlesRevisions(ctx, 0, 1); len(revs) != 1 || revs[0].Revision != cur {
		t.Fatalf("newest saved revision = %+v, want %d", revs, cur)
	}
	if b, _ := s.GetPolicyBundle(ctx, "reader"); b.Label != "" {
		t.Fatalf("refused update changed the bundle: %+v", b)
	}

	// The current revision saves; so does no base revision at all.
	next, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Label: "Reader", Grants: ordinaryGrants()},
		domain.BundleGuard{BaseRevision: cur})
	if err != nil || next != cur+1 {
		t.Fatalf("update at the current revision = %d, %v", next, err)
	}
	if _, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Label: "Any", Grants: ordinaryGrants()},
		domain.BundleGuard{}); err != nil {
		t.Fatalf("update without a base revision: %v", err)
	}
	if _, err := s.RollbackBundles(ctx, cur, cur+2, "", nil, domain.BundleGuard{}); err != nil {
		t.Fatalf("rollback at the current revision: %v", err)
	}
}

// TestBundleBaseRevision_RacingSaves races saves based on the same revision:
// exactly one wins and the others get a conflict naming its revision.
func TestBundleBaseRevision_RacingSaves(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	for round := range 10 {
		base, err := s.GetBundlesRevision(ctx)
		if err != nil {
			t.Fatal(err)
		}
		const writers = 4
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, writers)
		for i := range writers {
			wg.Go(func() {
				<-start
				label := string(rune('a' + i))
				_, errs[i] = s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "reader", Label: label, Grants: ordinaryGrants()},
					domain.BundleGuard{BaseRevision: base})
			})
		}
		close(start)
		wg.Wait()
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
				continue
			}
			wantRevisionConflict(t, "losing save", err, base+1)
		}
		if won != 1 {
			t.Fatalf("round %d: %d saves won, want exactly 1: %v", round, won, errs)
		}
		if got, _ := s.GetBundlesRevision(ctx); got != base+1 {
			t.Fatalf("round %d: revision = %d, want %d", round, got, base+1)
		}
	}
}
