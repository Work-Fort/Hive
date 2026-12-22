// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

type stubJWTValidator struct{ calls atomic.Int32 }

func (s *stubJWTValidator) Validate(_ context.Context, token string) (hiveauth.Identity, error) {
	s.calls.Add(1)
	if len(token) >= 4 && token[:4] == "jwt-" {
		return hiveauth.Identity{Subject: "u1", Username: "user", AuthMethod: "oidc"}, nil
	}
	return hiveauth.Identity{}, hiveauth.ErrInvalidToken
}

func buildAuthHandler(jwtV hiveauth.Validator) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mw := hiveauth.NewMiddleware(hiveauth.MiddlewareOptions{JWTValidator: jwtV})
	return publicPathSkip(mw(mux), mux)
}

func TestAuthMiddleware_BearerAndRejectNonBearer(t *testing.T) {
	jwtV := &stubJWTValidator{}
	h := buildAuthHandler(jwtV)

	// Valid Bearer JWT passes.
	req := httptest.NewRequest(http.MethodGet, "/v1/agents", nil)
	req.Header.Set("Authorization", "Bearer jwt-valid")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid Bearer status = %d, want 200", rr.Code)
	}

	// Non-Bearer scheme (e.g. legacy ApiKey-v1) is rejected without calling validator.
	req2 := httptest.NewRequest(http.MethodGet, "/v1/agents", nil)
	req2.Header.Set("Authorization", "ApiKey-v1 legacy-secret")
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusUnauthorized {
		t.Fatalf("non-Bearer status = %d, want 401", rr2.Code)
	}
	if jwtV.calls.Load() != 1 {
		t.Errorf("validator calls = %d, want 1", jwtV.calls.Load())
	}

	// Invalid Bearer JWT returns 401.
	req3 := httptest.NewRequest(http.MethodGet, "/v1/agents", nil)
	req3.Header.Set("Authorization", "Bearer not-a-jwt")
	rr3 := httptest.NewRecorder()
	h.ServeHTTP(rr3, req3)
	if rr3.Code != http.StatusUnauthorized {
		t.Fatalf("invalid Bearer status = %d, want 401", rr3.Code)
	}
}

func TestPublicPathSkip_HealthSkipped(t *testing.T) {
	protected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	unprotected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := publicPathSkip(protected, unprotected)

	for _, path := range []string{"/v1/health", "/openapi", "/docs", "/docs/index.html"} {
		req := httptest.NewRequest("GET", path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Errorf("path %q: got status %d, want %d (should skip auth)", path, rr.Code, http.StatusOK)
		}
	}
}

func TestPublicPathSkip_ProtectedPaths(t *testing.T) {
	protected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	unprotected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := publicPathSkip(protected, unprotected)

	for _, path := range []string{"/v1/teams", "/v1/agents", "/mcp"} {
		req := httptest.NewRequest("GET", path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Errorf("path %q: got status %d, want %d (should require auth)", path, rr.Code, http.StatusUnauthorized)
		}
	}
}

// Hive's own page (/ui/ without a Scope shell) sends cookies only, so the API
// refuses it: a browser cannot sign in there (docs/hive-design.md, Model issues).
func TestAuthMiddleware_CookieOnlyRefused(t *testing.T) {
	jwtV := &stubJWTValidator{}
	h := buildAuthHandler(jwtV)
	req := httptest.NewRequest(http.MethodGet, "/v1/agents", nil)
	req.AddCookie(&http.Cookie{Name: "session", Value: "jwt-valid"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("cookie-only status = %d, want 401", rr.Code)
	}
	if jwtV.calls.Load() != 0 {
		t.Errorf("validator calls = %d, want 0", jwtV.calls.Load())
	}
}
