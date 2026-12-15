// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/credential_inventory_test.go.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestCredentialInventoryStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seen := time.Date(2026, 12, 15, 5, 0, 0, 123456789, time.UTC)

	check := func(source string, want ...string) {
		t.Helper()
		all, err := s.ListCredentialInventory(ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, e := range all {
			got = append(got, e.Source+"/"+e.Ref)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("list %q = %v, want %v", source, got, want)
		}
	}
	replace := func(source string, at time.Time, refs ...string) []*domain.CredentialRefEntry {
		t.Helper()
		out, err := s.ReplaceCredentialInventory(ctx, source, refs, at)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	check("")
	out := replace("secret", seen, "gemini-api-key", "a_b", "a.b", "a-b", "gemini-api-key")
	if len(out) != 4 || out[0].Ref != "a-b" || out[3].Ref != "gemini-api-key" {
		t.Fatalf("replace = %+v", out)
	}
	listed, err := s.ListCredentialInventory(ctx, "secret")
	if err != nil || !listed[0].LastSeenAt.Equal(out[0].LastSeenAt) || !out[0].LastSeenAt.Equal(seen.Truncate(time.Microsecond)) {
		t.Fatalf("last_seen_at: listed %+v, replaced %+v, %v", listed[0], out[0], err)
	}
	replace("auth_share", seen, "claude-work")
	check("", "auth_share/claude-work", "secret/a-b", "secret/a.b", "secret/a_b", "secret/gemini-api-key")

	// Replacing one source drops its stale refs and leaves the other alone.
	later := seen.Add(time.Hour)
	if out := replace("secret", later, "openai"); !out[0].LastSeenAt.Equal(later.Truncate(time.Microsecond)) {
		t.Fatalf("refreshed last_seen_at = %v", out[0].LastSeenAt)
	}
	check("secret", "secret/openai")
	check("auth_share", "auth_share/claude-work")

	// Invalid input writes nothing.
	for _, tc := range []struct {
		source string
		refs   []string
	}{
		{"vault", []string{"x"}},
		{"", nil},
		{"secret", []string{"ok", "../etc/passwd"}},
		{"secret", make([]string, domain.MaxCredentialRefsPerSource+1)},
	} {
		if _, err := s.ReplaceCredentialInventory(ctx, tc.source, tc.refs, seen); !errors.Is(err, domain.ErrInvalidProfile) {
			t.Errorf("replace %q: err = %v", tc.source, err)
		}
	}
	if _, err := s.ListCredentialInventory(ctx, "vault"); !errors.Is(err, domain.ErrInvalidProfile) {
		t.Errorf("list unknown source err = %v", err)
	}
	check("", "auth_share/claude-work", "secret/openai")

	// Empty clears only that source.
	if out := replace("secret", seen); out == nil || len(out) != 0 {
		t.Fatalf("clear = %#v", out)
	}
	check("", "auth_share/claude-work")
}

// Concurrent replacements of a source must leave one writer's refs, never a
// mix of several.
func TestCredentialInventoryStore_ConcurrentReplace(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			refs := []string{"shared", fmt.Sprintf("only-%d", w)}
			if _, err := s.ReplaceCredentialInventory(ctx, "secret", refs, time.Now()); err != nil {
				t.Errorf("writer %d: %v", w, err)
			}
		})
	}
	wg.Wait()
	all, err := s.ListCredentialInventory(ctx, "secret")
	if err != nil || len(all) != 2 || all[1].Ref != "shared" {
		t.Fatalf("after concurrent replace = %d entries, %v", len(all), err)
	}
}
