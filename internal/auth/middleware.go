// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// MiddlewareOptions configures authentication dispatch for an HTTP listener.
type MiddlewareOptions struct {
	MTLSOnly        bool
	MTLSSANSuffix   string
	JWTValidator    Validator
	APIKeyValidator Validator
	// ReservedSubject is an OIDC sub that only OIDC tokens issued for it may
	// carry. Policy rules match subjects and usernames alike, so any other
	// identity with this name would get its rights.
	ReservedSubject string
	// OnOIDCAuthenticated, when set, is called with every identity that a
	// bearer JWT authenticated (after the reserved-name check), before the
	// request is served. It must not block for long; errors are its own.
	OnOIDCAuthenticated func(ctx context.Context, id Identity)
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
			if opts.MTLSOnly {
				id, err := ExtractMTLSIdentity(r.TLS, opts.MTLSSANSuffix)
				if err != nil {
					writeAuthError(w, http.StatusUnauthorized, err.Error())
					return
				}
				if opts.impersonatesReserved(id) {
					writeAuthError(w, http.StatusUnauthorized, "identity name is reserved")
					return
				}
				next.ServeHTTP(w, r.WithContext(ContextWithIdentity(r.Context(), id)))
				return
			}

			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			if authHeader == "" {
				writeAuthError(w, http.StatusUnauthorized, "missing credentials")
				return
			}
			scheme, token, ok := parseAuthScheme(authHeader)
			tok := strings.TrimSpace(token)
			if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" {
				writeAuthError(w, http.StatusUnauthorized, "bearer token required")
				return
			}

			if IsAPIKey(tok) {
				if opts.APIKeyValidator == nil {
					writeAuthError(w, http.StatusUnauthorized, "api key auth disabled")
					return
				}
				id, err := opts.APIKeyValidator.Validate(r.Context(), tok)
				if err != nil {
					writeAuthError(w, http.StatusUnauthorized, "invalid api key")
					return
				}
				if opts.impersonatesReserved(id) {
					writeAuthError(w, http.StatusUnauthorized, "identity name is reserved")
					return
				}
				next.ServeHTTP(w, r.WithContext(ContextWithIdentity(r.Context(), id)))
				return
			}

			if opts.JWTValidator == nil {
				writeAuthError(w, http.StatusUnauthorized, "bearer JWT auth disabled")
				return
			}
			id, err := opts.JWTValidator.Validate(r.Context(), tok)
			if err != nil {
				writeAuthError(w, http.StatusUnauthorized, "invalid token")
				return
			}
			if opts.impersonatesReserved(id) {
				writeAuthError(w, http.StatusUnauthorized, "identity name is reserved")
				return
			}
			if opts.OnOIDCAuthenticated != nil {
				opts.OnOIDCAuthenticated(r.Context(), id)
			}
			next.ServeHTTP(w, r.WithContext(ContextWithIdentity(r.Context(), id)))
		})
	}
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
