// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"time"
)

// OIDCPrincipal records a human that authenticated with an OIDC token: its
// subject, username, display name, and the groups its token carried when last seen. The
// authorization guards use it to tell humans from agents and to recognize
// admins whose rights come only from token groups.
type OIDCPrincipal struct {
	Subject  string
	Username string
	// DisplayName is the token's "name" claim ('' when absent).
	DisplayName string
	Groups      []string // sorted, deduplicated
	LastSeenAt  time.Time
}

// OIDCPrincipalStore persists observed OIDC principals.
type OIDCPrincipalStore interface {
	// UpsertOIDCPrincipal inserts or replaces the row for p.Subject.
	UpsertOIDCPrincipal(ctx context.Context, p *OIDCPrincipal) error
	// ListOIDCPrincipals returns every observed principal, ordered by subject.
	ListOIDCPrincipals(ctx context.Context) ([]OIDCPrincipal, error)
}
