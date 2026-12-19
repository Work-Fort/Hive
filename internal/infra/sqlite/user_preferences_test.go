// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/user_preferences_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func prefMerge(patch string) func(map[string]any) (map[string]any, error) {
	return func(cur map[string]any) (map[string]any, error) {
		p, err := domain.DecodePreferenceObject([]byte(patch))
		if err != nil {
			return nil, err
		}
		return domain.MergePatch(cur, p), nil
	}
}

func prefJSON(t *testing.T, v map[string]any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUserPreferenceStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	none := domain.NoPreferenceRevision

	if _, err := s.GetUserPreference(ctx, "sub-a", "scope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("never written err = %v", err)
	}
	list, err := s.ListUserPreferences(ctx, "sub-a")
	if err != nil || len(list) != 0 {
		t.Fatalf("empty list = %v, %v", list, err)
	}

	// First write creates revision 1; If-Match 0 means "never written".
	p, err := s.UpdateUserPreference(ctx, "sub-a", "scope", 0, prefMerge(`{"theme":"dark","n":12345678901234567890}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Revision != 1 || p.UpdatedAt.IsZero() {
		t.Fatalf("created = %+v", p)
	}
	// Merge keeps other keys; null deletes; nested objects merge.
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "scope", 1, prefMerge(`{"nav":{"open":true,"w":3}}`)); err != nil {
		t.Fatal(err)
	}
	p, err = s.UpdateUserPreference(ctx, "sub-a", "scope", none, prefMerge(`{"theme":null,"nav":{"w":null,"h":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := prefJSON(t, p.Value); p.Revision != 3 || got != `{"n":12345678901234567890,"nav":{"h":1,"open":true}}` {
		t.Fatalf("merged = %d %s", p.Revision, got)
	}
	got, err := s.GetUserPreference(ctx, "sub-a", "scope")
	if err != nil || got.Revision != 3 || prefJSON(t, got.Value) != prefJSON(t, p.Value) {
		t.Fatalf("get = %+v, %v", got, err)
	}

	// Stale If-Match.
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "scope", 2, prefMerge(`{"x":1}`)); !errors.Is(err, domain.ErrPreconditionFailed) {
		t.Fatalf("stale If-Match err = %v", err)
	}
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "other", 4, prefMerge(`{"x":1}`)); !errors.Is(err, domain.ErrPreconditionFailed) {
		t.Fatalf("If-Match on never written err = %v", err)
	}

	// Too large.
	big := `{"blob":"` + strings.Repeat("x", domain.MaxPreferenceValueBytes) + `"}`
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "scope", none, prefMerge(big)); !errors.Is(err, domain.ErrPreferenceTooLarge) {
		t.Fatalf("too large err = %v", err)
	}
	if got, _ := s.GetUserPreference(ctx, "sub-a", "scope"); got.Revision != 3 {
		t.Fatalf("failed write changed revision to %d", got.Revision)
	}

	// Other principals are isolated.
	if _, err := s.GetUserPreference(ctx, "sub-b", "scope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other principal err = %v", err)
	}

	// Reset keeps the revision growing and drops the namespace from the list.
	if err := s.DeleteUserPreference(ctx, "sub-a", "scope", 2); !errors.Is(err, domain.ErrPreconditionFailed) {
		t.Fatalf("stale delete err = %v", err)
	}
	if err := s.DeleteUserPreference(ctx, "sub-a", "scope", 3); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetUserPreference(ctx, "sub-a", "scope")
	if err != nil || got.Revision != 4 || len(got.Value) != 0 {
		t.Fatalf("after reset = %+v, %v", got, err)
	}
	if err := s.DeleteUserPreference(ctx, "sub-a", "scope", none); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserPreference(ctx, "sub-a", "never", none); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserPreference(ctx, "sub-a", "never", 1); !errors.Is(err, domain.ErrPreconditionFailed) {
		t.Fatalf("delete never written with If-Match 1 err = %v", err)
	}
	if list, _ := s.ListUserPreferences(ctx, "sub-a"); len(list) != 0 {
		t.Fatalf("reset namespace listed: %+v", list)
	}
	p, err = s.UpdateUserPreference(ctx, "sub-a", "scope", 4, prefMerge(`{"a":1}`))
	if err != nil || p.Revision != 5 || prefJSON(t, p.Value) != `{"a":1}` {
		t.Fatalf("revive = %+v, %v", p, err)
	}
}

func TestUserPreferenceNamespaceLimit(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	none := domain.NoPreferenceRevision
	for i := range domain.MaxPreferenceNamespaces {
		if _, err := s.UpdateUserPreference(ctx, "sub-a", fmt.Sprintf("ns-%d", i), none, prefMerge(`{"i":1}`)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "one-more", none, prefMerge(`{}`)); !errors.Is(err, domain.ErrPreferenceLimit) {
		t.Fatalf("over limit err = %v", err)
	}
	// Existing namespaces still update; other principals are unaffected.
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "ns-0", none, prefMerge(`{"i":2}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateUserPreference(ctx, "sub-b", "one-more", none, prefMerge(`{}`)); err != nil {
		t.Fatal(err)
	}
	// A reset frees a slot.
	if err := s.DeleteUserPreference(ctx, "sub-a", "ns-1", none); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "one-more", none, prefMerge(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateUserPreference(ctx, "sub-a", "ns-1", none, prefMerge(`{}`)); !errors.Is(err, domain.ErrPreferenceLimit) {
		t.Fatalf("reviving over limit err = %v", err)
	}
	list, err := s.ListUserPreferences(ctx, "sub-a")
	if err != nil || len(list) != domain.MaxPreferenceNamespaces || list[0].Namespace != "ns-0" {
		t.Fatalf("list = %d, %v", len(list), err)
	}
}

func TestUserPreferenceConcurrentMerges(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	const writers = 6
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			_, err := s.UpdateUserPreference(ctx, "sub-a", "scope", domain.NoPreferenceRevision, prefMerge(fmt.Sprintf(`{"k%d":%d}`, i, i)))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetUserPreference(ctx, "sub-a", "scope")
	if err != nil || got.Revision != writers || len(got.Value) != writers {
		t.Fatalf("after concurrent merges = %+v, %v", got, err)
	}
}
