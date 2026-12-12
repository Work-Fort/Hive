// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

type memoryAPIKeyStore struct {
	keys       map[string]*domain.APIKey
	touchCount int
	lastTouch  time.Time
}

func (m *memoryAPIKeyStore) LookupAPIKeyByHash(_ context.Context, keyHash string) (*domain.APIKey, error) {
	k, ok := m.keys[keyHash]
	if !ok {
		return nil, domain.ErrNotFound
	}
	cp := *k
	cp.Scopes = slices.Clone(k.Scopes)
	return &cp, nil
}

func (m *memoryAPIKeyStore) TouchAPIKeyLastUsed(_ context.Context, id string, usedAt time.Time) error {
	m.touchCount++
	m.lastTouch = usedAt
	for _, k := range m.keys {
		if k.ID == id {
			t := usedAt
			k.LastUsedAt = &t
		}
	}
	return nil
}

func TestGenerateAndHashAPIKey(t *testing.T) {
	raw, prefix, hash, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	if !strings.HasPrefix(raw, "hvk_") {
		t.Fatalf("raw key %q missing hvk_ prefix", raw)
	}
	if len(raw) != 68 {
		t.Fatalf("len(raw) = %d, want 68", len(raw))
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(raw, "hvk_")); err != nil {
		t.Fatalf("hex tail invalid: %v", err)
	}
	if prefix != raw[:12] {
		t.Errorf("prefix = %q, want %q", prefix, raw[:12])
	}
	if len(hash) != 64 || hash != HashAPIKey(raw) {
		t.Errorf("unexpected hash %q", hash)
	}
}

func TestAPIKeyValidator(t *testing.T) {
	raw, prefix, hash, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}

	now := time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	store := &memoryAPIKeyStore{
		keys: map[string]*domain.APIKey{
			hash: {
				ID:        "ak_1",
				Name:      "flow-ci",
				Principal: "agent-flow-antigravity",
				KeyPrefix: prefix,
				KeyHash:   hash,
				Scopes:    []string{"task:read", "memory:read"},
				ExpiresAt: &future,
				CreatedAt: now.Add(-time.Hour),
			},
		},
	}

	v := NewAPIKeyValidatorWithClock(store, func() time.Time { return now })

	id, err := v.Validate(context.Background(), raw)
	if err != nil {
		t.Fatalf("Validate valid key: %v", err)
	}
	if id.CanonicalName() != "agent-flow-antigravity" || id.AuthMethod != "api_key" {
		t.Errorf("unexpected identity: %+v", id)
	}
	if !slices.Equal(id.Scopes, []string{"task:read", "memory:read"}) {
		t.Errorf("scopes = %v, want [task:read memory:read]", id.Scopes)
	}
	if store.touchCount != 1 {
		t.Errorf("touchCount = %d, want 1", store.touchCount)
	}

	// Second call within 1 minute does not spam TouchAPIKeyLastUsed.
	now = now.Add(30 * time.Second)
	if _, err := v.Validate(context.Background(), raw); err != nil {
		t.Fatalf("Validate repeat within throttle: %v", err)
	}
	if store.touchCount != 1 {
		t.Errorf("touchCount after 30s = %d, want 1", store.touchCount)
	}

	// Malformed keys fail before DB lookup.
	for _, bad := range []string{"", "jwt.header.sig", "hvk_short", "hvk_" + strings.Repeat("z", 64)} {
		if _, err := v.Validate(context.Background(), bad); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("Validate(%q) err = %v, want ErrInvalidToken", bad, err)
		}
	}

	// Expiry check.
	now = future
	if _, err := v.Validate(context.Background(), raw); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("expected expired key error, got %v", err)
	}

	// Revocation check.
	now = future.Add(-time.Minute)
	rev := now.Add(-time.Second)
	store.keys[hash].RevokedAt = &rev
	if _, err := v.Validate(context.Background(), raw); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("expected revoked key error, got %v", err)
	}
}
