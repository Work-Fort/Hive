// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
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
