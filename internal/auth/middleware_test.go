// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type stubValidator struct{}

func (stubValidator) Validate(_ context.Context, token string) (Identity, error) {
	if token == "good-jwt" {
		return Identity{
			Subject:    "sub-1",
			Username:   "alice",
			Groups:     []string{"admin"},
			AuthMethod: "oidc",
		}, nil
	}
	return Identity{}, ErrInvalidToken
}

func TestMiddleware_BearerAuth(t *testing.T) {
	var got Identity
	mw := NewMiddleware(MiddlewareOptions{
		JWTValidator: stubValidator{},
	})
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = IdentityFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"apikey scheme rejected", "ApiKey-v1 wf-svc_123", http.StatusUnauthorized},
		{"empty bearer rejected", "Bearer ", http.StatusUnauthorized},
		{"bad token rejected", "Bearer bad-jwt", http.StatusUnauthorized},
		{"valid bearer accepted", "Bearer good-jwt", http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/teams", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Errorf("status = %d, want %d", rr.Code, tc.want)
			}
		})
	}

	if got.CanonicalName() != "alice" {
		t.Errorf("CanonicalName = %q, want alice", got.CanonicalName())
	}
}
