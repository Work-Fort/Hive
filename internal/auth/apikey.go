// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// APIKeyPrefix identifies scoped Hive API keys.
	APIKeyPrefix   = "hvk_"
	apiKeyRawBytes = 32
	apiKeyTotalLen = len(APIKeyPrefix) + apiKeyRawBytes*2 // 68
	apiKeyTouchGap = time.Minute
)

// APIKeyLookup provides read/touch access to hashed API keys.
type APIKeyLookup interface {
	LookupAPIKeyByHash(ctx context.Context, keyHash string) (*domain.APIKey, error)
	TouchAPIKeyLastUsed(ctx context.Context, id string, usedAt time.Time) error
}

// GenerateAPIKey creates a new cryptographic hvk_<64-hex> API key, returning
// the one-time plaintext token, display prefix, and SHA-256 hex digest.
func GenerateAPIKey() (plaintext, prefix, hash string, err error) {
	raw := make([]byte, apiKeyRawBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", fmt.Errorf("read random bytes: %w", err)
	}
	plaintext = APIKeyPrefix + hex.EncodeToString(raw)
	prefix, hash, err = ParseAPIKey(plaintext)
	return plaintext, prefix, hash, err
}

// ParseAPIKey checks the format of a plaintext key and returns its display
// prefix and SHA-256 hex digest. Errors never contain the key.
func ParseAPIKey(plaintext string) (prefix, hash string, err error) {
	if !IsAPIKey(plaintext) || len(plaintext) != apiKeyTotalLen {
		return "", "", errors.New("malformed api key")
	}
	if _, err := hex.DecodeString(plaintext[len(APIKeyPrefix):]); err != nil {
		return "", "", errors.New("malformed api key encoding")
	}
	return plaintext[:12], HashAPIKey(plaintext), nil
}

// HashAPIKey returns the lowercase hex SHA-256 digest of plaintext.
func HashAPIKey(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// IsAPIKey reports whether token carries the Hive scoped API key prefix.
func IsAPIKey(token string) bool {
	return strings.HasPrefix(token, APIKeyPrefix)
}

// APIKeyValidator verifies Authorization: Bearer hvk_<64-hex> credentials.
type APIKeyValidator struct {
	store APIKeyLookup
	now   func() time.Time
}

// NewAPIKeyValidator constructs an APIKeyValidator backed by store.
func NewAPIKeyValidator(store APIKeyLookup) *APIKeyValidator {
	return &APIKeyValidator{
		store: store,
		now:   time.Now,
	}
}

// NewAPIKeyValidatorWithClock constructs an APIKeyValidator using a custom clock.
func NewAPIKeyValidatorWithClock(store APIKeyLookup, now func() time.Time) *APIKeyValidator {
	if now == nil {
		now = time.Now
	}
	return &APIKeyValidator{
		store: store,
		now:   now,
	}
}

// Validate checks a raw hvk_ API key and returns its Identity on success.
func (v *APIKeyValidator) Validate(ctx context.Context, token string) (Identity, error) {
	if v == nil || v.store == nil {
		return Identity{}, fmt.Errorf("%w: api key validator unavailable", ErrInvalidToken)
	}
	_, hash, err := ParseAPIKey(token)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	key, err := v.store.LookupAPIKeyByHash(ctx, hash)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: unknown api key", ErrInvalidToken)
	}
	if subtle.ConstantTimeCompare([]byte(key.KeyHash), []byte(hash)) != 1 {
		return Identity{}, fmt.Errorf("%w: api key hash mismatch", ErrInvalidToken)
	}
	if key.RevokedAt != nil {
		return Identity{}, fmt.Errorf("%w: api key revoked", ErrInvalidToken)
	}
	now := v.now().UTC()
	if key.ExpiresAt != nil && !now.Before(*key.ExpiresAt) {
		return Identity{}, fmt.Errorf("%w: api key expired", ErrInvalidToken)
	}

	if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) >= apiKeyTouchGap {
		_ = v.store.TouchAPIKeyLastUsed(ctx, key.ID, now)
	}

	return Identity{
		Subject:    key.Principal,
		Username:   key.Principal,
		Name:       key.Principal,
		Scopes:     slices.Clone(key.Scopes),
		AuthMethod: AuthMethodAPIKey,
	}, nil
}
