// SPDX-License-Identifier: Apache-2.0

// Package auth provides generic OpenID Connect (OIDC) JWT verification and
// dedicated mutual-TLS (mTLS) client certificate authentication for Hive.
package auth

import (
	"context"
	"errors"
)

var (
	// ErrUnauthorized indicates missing or rejected credentials.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrInvalidToken indicates a malformed or unverified token.
	ErrInvalidToken = errors.New("invalid token")
)

type contextKey int

const (
	identityContextKey contextKey = iota
	reauthenticateContextKey
)

// Identity represents an authenticated human, agent, or service caller.
type Identity struct {
	Subject    string   `json:"subject"`
	Username   string   `json:"username,omitempty"`
	Name       string   `json:"name,omitempty"`
	Groups     []string `json:"groups,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
	AuthMethod string   `json:"auth_method"` // AuthMethodOIDC, AuthMethodOIDCAgent, "mtls", or "api_key"
}

// OIDC auth methods. A token from the trusted issuer is a human
// (AuthMethodOIDC) unless it carries the configured agent claim
// (OIDCConfig.AgentClaim), which makes it an agent (AuthMethodOIDCAgent).
// Only agent identities may resolve to an agent record or match an agent's
// policy grants by name.
const (
	AuthMethodOIDC      = "oidc"
	AuthMethodOIDCAgent = "oidc_agent"
)

// AuthMethodAPIKey is the auth method of a Hive API key.
const AuthMethodAPIKey = "api_key"

// IsHuman reports whether the caller is a person (an OIDC token without the
// agent claim). Humans never act as an agent, even one named like them.
func (id Identity) IsHuman() bool {
	return id.AuthMethod == AuthMethodOIDC
}

// AgentID returns the agent ID the caller may act as: its canonical name for
// agent callers (mTLS, API key, OIDC with the agent claim) and "" for humans.
func (id Identity) AgentID() string {
	if id.IsHuman() {
		return ""
	}
	return id.CanonicalName()
}

// CanonicalName returns the preferred canonical identifier for the caller
// (Username when set, falling back to Subject).
func (id Identity) CanonicalName() string {
	if id.Username != "" {
		return id.Username
	}
	return id.Subject
}

// ContextWithIdentity returns a copy of ctx with id attached.
func ContextWithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityContextKey, id)
}

// IdentityFromContext retrieves the authenticated Identity from ctx, if present.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityContextKey).(Identity)
	return id, ok
}

// Validator validates a bearer credential and returns its Identity.
type Validator interface {
	Validate(ctx context.Context, token string) (Identity, error)
}
