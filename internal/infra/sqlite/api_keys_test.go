// SPDX-License-Identifier: GPL-3.0-or-later
package sqlite_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestAPIKeysCRUDAndLookup(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	exp := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	k1 := &domain.APIKey{
		ID:        "ak_001",
		Name:      "flow-prod",
		Principal: "agent-flow-antigravity",
		KeyPrefix: "hvk_00112233",
		KeyHash:   "hash_001",
		Scopes:    []string{"task:read", "memory:read"},
		ExpiresAt: &exp,
		CreatedAt: time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC),
	}
	k2 := &domain.APIKey{
		ID:        "ak_002",
		Name:      "adjutant-ci",
		Principal: "agent-adjutant-antigravity",
		KeyPrefix: "hvk_44556677",
		KeyHash:   "hash_002",
		Scopes:    nil,
		CreatedAt: time.Date(2026, 12, 12, 5, 1, 0, 0, time.UTC),
	}

	if err := store.CreateAPIKey(ctx, k1); err != nil {
		t.Fatalf("CreateAPIKey k1: %v", err)
	}
	if err := store.CreateAPIKey(ctx, k2); err != nil {
		t.Fatalf("CreateAPIKey k2: %v", err)
	}

	// Duplicate hash fails with ErrAlreadyExists.
	dup := *k1
	dup.ID = "ak_003"
	if err := store.CreateAPIKey(ctx, &dup); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate hash err = %v, want ErrAlreadyExists", err)
	}

	got, err := store.LookupAPIKeyByHash(ctx, "hash_001")
	if err != nil {
		t.Fatalf("LookupAPIKeyByHash: %v", err)
	}
	if got.ID != k1.ID || !slices.Equal(got.Scopes, k1.Scopes) || got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) {
		t.Errorf("got %+v, want %+v", got, k1)
	}

	gotByID, err := store.GetAPIKey(ctx, "ak_002")
	if err != nil {
		t.Fatalf("GetAPIKey: %v", err)
	}
	if len(gotByID.Scopes) != 0 {
		t.Errorf("gotByID.Scopes = %v, want empty", gotByID.Scopes)
	}

	listAll, err := store.ListAPIKeys(ctx, "")
	if err != nil || len(listAll) != 2 {
		t.Fatalf("ListAPIKeys all = %v (len=%d), want 2", err, len(listAll))
	}
	listFlow, err := store.ListAPIKeys(ctx, "agent-flow-antigravity")
	if err != nil || len(listFlow) != 1 || listFlow[0].ID != "ak_001" {
		t.Fatalf("ListAPIKeys filtered = %v, %+v", err, listFlow)
	}

	usedAt := time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC)
	if err := store.TouchAPIKeyLastUsed(ctx, "ak_001", usedAt); err != nil {
		t.Fatalf("TouchAPIKeyLastUsed: %v", err)
	}
	revokedAt := time.Date(2026, 12, 12, 6, 5, 0, 0, time.UTC)
	if err := store.RevokeAPIKey(ctx, "ak_001", revokedAt); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}

	after, err := store.GetAPIKey(ctx, "ak_001")
	if err != nil {
		t.Fatalf("GetAPIKey after touch+revoke: %v", err)
	}
	if after.LastUsedAt == nil || !after.LastUsedAt.Equal(usedAt) {
		t.Errorf("LastUsedAt = %v, want %v", after.LastUsedAt, usedAt)
	}
	if after.RevokedAt == nil || !after.RevokedAt.Equal(revokedAt) {
		t.Errorf("RevokedAt = %v, want %v", after.RevokedAt, revokedAt)
	}

	if err := store.RevokeAPIKey(ctx, "ak_missing", revokedAt); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoke missing err = %v, want ErrNotFound", err)
	}
}
