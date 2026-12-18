// SPDX-License-Identifier: Apache-2.0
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

type staticKeyValidator struct {
	wantToken string
}

func (s staticKeyValidator) Validate(_ context.Context, token string) (Identity, error) {
	if token == s.wantToken {
		return Identity{
			Subject:    "agent-1",
			Username:   "agent-1",
			Scopes:     []string{"role:read"},
			AuthMethod: "api_key",
		}, nil
	}
	return Identity{}, ErrInvalidToken
}

func TestMiddleware_StrictPrefixDispatch(t *testing.T) {
	validKey, _, _, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}

	t.Run("hvk_ never falls through to JWTValidator and JWT never hits APIKeyValidator", func(t *testing.T) {
		var got Identity
		// Intentionally put validKey inside JWT validator-equivalent stub? Instead
		// assert valid JWT fails when sent as hvk_ and valid hvk_ succeeds with nil JWTValidator.
		mw := NewMiddleware(MiddlewareOptions{
			JWTValidator:    stubValidator{},
			APIKeyValidator: staticKeyValidator{wantToken: validKey},
		})
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ = IdentityFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		// Valid hvk_ goes to APIKeyValidator.
		req := httptest.NewRequest(http.MethodGet, "/v1/agents/me", nil)
		req.Header.Set("Authorization", "Bearer "+validKey)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || got.AuthMethod != "api_key" {
			t.Fatalf("hvk_ request: status=%d identity=%+v", rr.Code, got)
		}

		// hvk_ prefixed JWT does NOT fall through to JWTValidator.
		req2 := httptest.NewRequest(http.MethodGet, "/v1/agents/me", nil)
		req2.Header.Set("Authorization", "Bearer hvk_good-jwt")
		rr2 := httptest.NewRecorder()
		h.ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusUnauthorized {
			t.Fatalf("hvk_ prefix cross-fallthrough status=%d, want 401", rr2.Code)
		}

		// Valid JWT goes exclusively to JWTValidator.
		req3 := httptest.NewRequest(http.MethodGet, "/v1/teams", nil)
		req3.Header.Set("Authorization", "Bearer good-jwt")
		rr3 := httptest.NewRecorder()
		h.ServeHTTP(rr3, req3)
		if rr3.Code != http.StatusOK || got.AuthMethod != "oidc" {
			t.Fatalf("jwt request: status=%d identity=%+v", rr3.Code, got)
		}
	})

	t.Run("hvk_ works when JWTValidator is nil", func(t *testing.T) {
		mw := NewMiddleware(MiddlewareOptions{
			APIKeyValidator: staticKeyValidator{wantToken: validKey},
		})
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/v1/agents/me", nil)
		req.Header.Set("Authorization", "Bearer "+validKey)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", rr.Code)
		}

		// Non-hvk_ token returns 401 when JWTValidator is nil.
		req2 := httptest.NewRequest(http.MethodGet, "/v1/agents/me", nil)
		req2.Header.Set("Authorization", "Bearer good-jwt")
		rr2 := httptest.NewRecorder()
		h.ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d, want 401", rr2.Code)
		}
	})
}

func TestMiddleware_OnOIDCAuthenticated(t *testing.T) {
	var seen []Identity
	mw := NewMiddleware(MiddlewareOptions{
		JWTValidator:    stubValidator{},
		ReservedSubject: "local-human",
		OnOIDCAuthenticated: func(_ context.Context, id Identity) {
			seen = append(seen, id)
		},
	})
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	for _, header := range []string{"Bearer good-jwt", "Bearer bad-jwt", ""} {
		req := httptest.NewRequest(http.MethodGet, "/v1/teams", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if len(seen) != 1 || seen[0].Subject != "sub-1" || seen[0].Username != "alice" || seen[0].AuthMethod != "oidc" {
		t.Fatalf("observed = %+v, want only the valid token's identity", seen)
	}

	// A token impersonating the reserved name is rejected and not observed.
	seen = nil
	mw = NewMiddleware(MiddlewareOptions{
		JWTValidator:        stubValidator{},
		ReservedSubject:     "alice",
		OnOIDCAuthenticated: func(_ context.Context, id Identity) { seen = append(seen, id) },
	})
	h = mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	req := httptest.NewRequest(http.MethodGet, "/v1/teams", nil)
	req.Header.Set("Authorization", "Bearer good-jwt")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized || len(seen) != 0 {
		t.Fatalf("impersonation: status %d, observed %+v", rr.Code, seen)
	}
}
