// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// Per-user preference limits (#workfort#1729).
const (
	// MaxPreferenceValueBytes caps the encoded value of one namespace.
	MaxPreferenceValueBytes = 16 * 1024
	// MaxPreferenceNamespaces caps the namespaces one principal may hold.
	MaxPreferenceNamespaces = 64
)

var (
	// ErrInvalidPreference is returned for a malformed namespace or a value
	// that is not a JSON object.
	ErrInvalidPreference = errors.New("invalid preference")
	// ErrPreferenceTooLarge is returned when a value would exceed
	// MaxPreferenceValueBytes.
	ErrPreferenceTooLarge = errors.New("preference value too large")
	// ErrPreferenceLimit is returned when a new namespace would exceed
	// MaxPreferenceNamespaces.
	ErrPreferenceLimit = errors.New("too many preference namespaces")
	// ErrPreconditionFailed is returned when an expected revision (If-Match)
	// does not match the stored one.
	ErrPreconditionFailed = errors.New("precondition failed")
)

var preferenceNamespaceRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// UserPreference is one namespace of one principal's settings. Principal is
// the OIDC subject for OIDC callers and the canonical name (username, else
// subject) for API-key and mTLS callers.
type UserPreference struct {
	Principal string
	Namespace string
	// Value is always a JSON object (never nil once loaded).
	Value     map[string]any
	Revision  int64
	UpdatedAt time.Time
}

// ValidatePreferenceNamespace checks ns against ^[a-z][a-z0-9-]{0,62}$.
func ValidatePreferenceNamespace(ns string) error {
	if !preferenceNamespaceRe.MatchString(ns) {
		return fmt.Errorf("%w: namespace must match ^[a-z][a-z0-9-]{0,62}$", ErrInvalidPreference)
	}
	return nil
}

// DecodePreferenceObject decodes raw as a JSON object, keeping numbers
// exact. Anything else (arrays, scalars, null, trailing data) returns
// ErrInvalidPreference.
func DecodePreferenceObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("%w: body is not valid JSON", ErrInvalidPreference)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected data after the JSON value", ErrInvalidPreference)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: value must be a JSON object", ErrInvalidPreference)
	}
	return obj, nil
}

// EncodePreferenceValue encodes v (nil as {}) and enforces
// MaxPreferenceValueBytes.
func EncodePreferenceValue(v map[string]any) ([]byte, error) {
	if v == nil {
		v = map[string]any{}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: value cannot be encoded", ErrInvalidPreference)
	}
	if len(b) > MaxPreferenceValueBytes {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", ErrPreferenceTooLarge, len(b), MaxPreferenceValueBytes)
	}
	return b, nil
}

// MergePatch applies an RFC 7396 JSON merge patch to target and returns the
// result: null members delete keys, object members merge recursively and
// everything else replaces. target is not modified.
func MergePatch(target, patch map[string]any) map[string]any {
	out := make(map[string]any, len(target)+len(patch))
	for k, v := range target {
		out[k] = v
	}
	for k, pv := range patch {
		if pv == nil {
			delete(out, k)
			continue
		}
		if pobj, ok := pv.(map[string]any); ok {
			tobj, _ := out[k].(map[string]any)
			out[k] = MergePatch(tobj, pobj)
			continue
		}
		out[k] = pv
	}
	return out
}

// NoPreferenceRevision means "no If-Match": write whatever the stored revision.
const NoPreferenceRevision int64 = -1

// UserPreferenceStore persists per-user namespaced preferences.
type UserPreferenceStore interface {
	// ListUserPreferences returns the principal's namespaces ordered by name,
	// without reset ones.
	ListUserPreferences(ctx context.Context, principal string) ([]UserPreference, error)
	// GetUserPreference returns ErrNotFound when the namespace was never
	// written. A reset namespace returns {} with its current revision.
	GetUserPreference(ctx context.Context, principal, namespace string) (*UserPreference, error)
	// UpdateUserPreference computes the new value with fn from the stored one
	// ({} when absent) and stores it with the next revision, atomically: a
	// concurrent write in between makes it re-read and call fn again. When
	// ifMatch is not NoPreferenceRevision and differs from the stored
	// revision (0 when absent) it returns ErrPreconditionFailed. It returns
	// ErrPreferenceTooLarge when the result exceeds MaxPreferenceValueBytes
	// and ErrPreferenceLimit when a new namespace would exceed
	// MaxPreferenceNamespaces.
	UpdateUserPreference(ctx context.Context, principal, namespace string, ifMatch int64,
		fn func(current map[string]any) (map[string]any, error)) (*UserPreference, error)
	// DeleteUserPreference resets the namespace to {} with the next revision
	// (so ETags never repeat) and frees its slot; absent or already reset
	// namespaces are not an error. ifMatch as for UpdateUserPreference.
	DeleteUserPreference(ctx context.Context, principal, namespace string, ifMatch int64) error
}
