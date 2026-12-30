// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/charmbracelet/log"
)

// MiddlewareOptions configures authentication dispatch for an HTTP listener.
type MiddlewareOptions struct {
	MTLSOnly      bool
	MTLSSANSuffix string
	// CheckCertificate, when set, refuses a verified client certificate that
	// authenticates nobody (any more).
	CheckCertificate func(ctx context.Context, state *tls.ConnectionState) error
	JWTValidator     Validator
	APIKeyValidator  Validator
	// ReservedSubject is an OIDC sub that only OIDC tokens issued for it may
	// carry. Policy rules match subjects and usernames alike, so any other
	// identity with this name would get its rights.
	ReservedSubject string
	// OnOIDCAuthenticated, when set, is called with every identity that a
	// bearer JWT authenticated (after the reserved-name check), before the
	// request is served. It must not block for long; errors are its own.
	OnOIDCAuthenticated func(ctx context.Context, id Identity)
	// AgentExists, when set, reports whether name is a registered agent ID.
	// Human OIDC identities (Identity.IsHuman) never carry an agent's name:
	// a username that names an agent is dropped, so the caller is known by
	// its sub alone, and a sub that names an agent is refused. Policy rules
	// and agent lookups go by name, so the human would otherwise act as, and
	// get the grants of, that agent.
	AgentExists func(ctx context.Context, name string) (bool, error)
	// AgentAccessDenied, when set, reports whether id is an agent whose access
	// is disabled. Every caller but a human is refused with 403 if its subject
	// or username is one, and with 503 if that can't be read. orName is set for
	// API keys, whose principal may be an agent's name instead of its ID;
	// certificates and tokens have IDs, and a service may be named like an agent.
	AgentAccessDenied func(ctx context.Context, id string, orName bool) (bool, error)
}

// errAgentAccess refuses an agent whose access is disabled.
var errAgentAccess = errors.New("agent access is disabled")

// checkAgentAccess applies MiddlewareOptions.AgentAccessDenied to an
// authenticated identity. It returns an error status and message, or 0 and nil.
func (o MiddlewareOptions) checkAgentAccess(ctx context.Context, id Identity) (int, error) {
	if o.AgentAccessDenied == nil || id.IsHuman() {
		return 0, nil
	}
	names := []string{id.Subject}
	if id.Username != id.Subject {
		names = append(names, id.Username)
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		denied, err := o.AgentAccessDenied(ctx, name, id.AuthMethod == AuthMethodAPIKey)
		if err != nil {
			log.Error("read agent access; refusing the request", "agent", name, "err", err)
			return http.StatusServiceUnavailable, errors.New("agent access check unavailable")
		}
		if denied {
			log.Warn("refused an agent whose access is disabled", "agent", name, "auth_method", id.AuthMethod)
			return http.StatusForbidden, errAgentAccess
		}
	}
	return 0, nil
}

// errAgentName refuses a human whose sub names an agent.
var errAgentName = errors.New("identity name belongs to an agent")

// keepHumanOffAgentNames applies MiddlewareOptions.AgentExists to a human
// identity. It returns the identity to serve, or an error status and message.
func (o MiddlewareOptions) keepHumanOffAgentNames(ctx context.Context, id Identity) (Identity, int, error) {
	if o.AgentExists == nil || !id.IsHuman() {
		return id, 0, nil
	}
	isAgent, err := o.AgentExists(ctx, id.Subject)
	if err != nil {
		return id, http.StatusServiceUnavailable, errors.New("identity check unavailable")
	}
	if isAgent {
		return id, http.StatusUnauthorized, errAgentName
	}
	if id.Username == "" || id.Username == id.Subject {
		return id, 0, nil
	}
	if isAgent, err = o.AgentExists(ctx, id.Username); err != nil {
		return id, http.StatusServiceUnavailable, errors.New("identity check unavailable")
	}
	if isAgent {
		log.Warn("oidc username names an agent; serving the human by sub only", "subject", id.Subject, "username", id.Username)
		id.Username = ""
	}
	return id, 0, nil
}

func (o MiddlewareOptions) impersonatesReserved(id Identity) bool {
	if o.ReservedSubject == "" || (id.AuthMethod == "oidc" && id.Subject == o.ReservedSubject) {
		return false
	}
	return id.Subject == o.ReservedSubject || id.Username == o.ReservedSubject
}

// NewMiddleware creates HTTP authentication middleware.
// When MTLSOnly is true, every request must carry a verified client certificate.
// Otherwise, Bearer credentials are strictly dispatched by prefix: hvk_ tokens
// go exclusively to APIKeyValidator and all other Bearer tokens go exclusively
// to JWTValidator (zero cross-fallthrough).
func NewMiddleware(opts MiddlewareOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, status, err := opts.authenticate(r)
			if err != nil {
				writeAuthError(w, status, err.Error())
				return
			}
			if opts.OnOIDCAuthenticated != nil && !opts.MTLSOnly && !IsAPIKey(bearerToken(r)) {
				opts.OnOIDCAuthenticated(r.Context(), id)
			}
			ctx := ContextWithIdentity(r.Context(), id)
			ctx = context.WithValue(ctx, reauthenticateContextKey, func() error { return opts.reauthenticate(r, id) })
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Reauthenticate checks the credentials of the request that ctx belongs to
// again, for a request that stays open for long. It returns an error once they
// are expired or revoked, or the caller may no longer use Hive, and does nothing
// without authentication middleware.
func Reauthenticate(ctx context.Context) error {
	if check, ok := ctx.Value(reauthenticateContextKey).(func() error); ok {
		return check()
	}
	return nil
}

func (o MiddlewareOptions) reauthenticate(r *http.Request, was Identity) error {
	// TLS checked the validity of the certificate only at the handshake.
	if o.MTLSOnly && r.TLS != nil && len(r.TLS.PeerCertificates) > 0 && time.Now().After(r.TLS.PeerCertificates[0].NotAfter) {
		return errors.New("the client certificate has expired")
	}
	id, _, err := o.authenticate(r)
	if err != nil {
		return err
	}
	if id.Subject != was.Subject || id.AuthMethod != was.AuthMethod {
		return errors.New("the credentials are now someone else's")
	}
	return nil
}

func bearerToken(r *http.Request) string {
	scheme, token, ok := parseAuthScheme(strings.TrimSpace(r.Header.Get("Authorization")))
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// authenticate returns the caller of r, or an error status and message.
func (o MiddlewareOptions) authenticate(r *http.Request) (Identity, int, error) {
	id, err := o.identify(r)
	if err != nil {
		return id, http.StatusUnauthorized, err
	}
	if o.impersonatesReserved(id) {
		return id, http.StatusUnauthorized, errors.New("identity name is reserved")
	}
	if !o.MTLSOnly && !IsAPIKey(bearerToken(r)) {
		var status int
		if id, status, err = o.keepHumanOffAgentNames(r.Context(), id); err != nil {
			return id, status, err
		}
	}
	status, err := o.checkAgentAccess(r.Context(), id)
	return id, status, err
}

// identify validates the credentials of r.
func (o MiddlewareOptions) identify(r *http.Request) (Identity, error) {
	if o.MTLSOnly {
		id, err := ExtractMTLSIdentity(r.TLS, o.MTLSSANSuffix)
		if err == nil && o.CheckCertificate != nil {
			err = o.CheckCertificate(r.Context(), r.TLS)
		}
		return id, err
	}
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		return Identity{}, errors.New("missing credentials")
	}
	tok := bearerToken(r)
	validator, disabled, invalid := o.JWTValidator, "bearer JWT auth disabled", "invalid token"
	switch {
	case tok == "":
		return Identity{}, errors.New("bearer token required")
	case IsAPIKey(tok):
		validator, disabled, invalid = o.APIKeyValidator, "api key auth disabled", "invalid api key"
	}
	if validator == nil {
		return Identity{}, errors.New(disabled)
	}
	id, err := validator.Validate(r.Context(), tok)
	if err != nil {
		return Identity{}, errors.New(invalid)
	}
	return id, nil
}

func parseAuthScheme(h string) (scheme, token string, ok bool) {
	idx := strings.IndexByte(h, ' ')
	if idx <= 0 || idx == len(h)-1 {
		return "", "", false
	}
	return h[:idx], h[idx+1:], true
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
