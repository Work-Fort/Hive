// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestOIDCProvider_AgentClaim(t *testing.T) {
	srv, priv, kid := startTestOIDCServer(t)
	ctx := context.Background()
	newProv := func(claim string) *OIDCProvider {
		p, err := NewOIDCProvider(ctx, OIDCConfig{
			Issuer: srv.URL, ClientID: "hive", AgentClaim: claim,
			CacheFile: filepath.Join(t.TempDir(), "cache.json"),
		})
		if err != nil {
			t.Fatalf("NewOIDCProvider: %v", err)
		}
		t.Cleanup(p.Close)
		return p
	}
	now := time.Now()
	token := func(extra map[string]any) string {
		claims := map[string]any{
			"iss": srv.URL, "sub": "sub-1", "aud": "hive", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
			"preferred_username": "hive-lead",
		}
		for k, v := range extra {
			claims[k] = v
		}
		return signTestJWT(t, priv, kid, claims)
	}

	prov := newProv("type=agent")
	for _, tc := range []struct {
		name  string
		extra map[string]any
		want  string
	}{
		{"no claim is a person", nil, AuthMethodOIDC},
		{"other value is a person", map[string]any{"type": "human"}, AuthMethodOIDC},
		{"agent claim", map[string]any{"type": "agent"}, AuthMethodOIDCAgent},
		{"agent in list claim", map[string]any{"type": []string{"bot", "agent"}}, AuthMethodOIDCAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := prov.Validate(ctx, token(tc.extra))
			if err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if id.AuthMethod != tc.want {
				t.Errorf("AuthMethod = %q, want %q", id.AuthMethod, tc.want)
			}
			wantAgentID := ""
			if tc.want == AuthMethodOIDCAgent {
				wantAgentID = "hive-lead"
			}
			if id.AgentID() != wantAgentID {
				t.Errorf("AgentID = %q, want %q", id.AgentID(), wantAgentID)
			}
		})
	}

	// Without an agent claim configured every token is a person.
	id, err := newProv("").Validate(ctx, token(map[string]any{"type": "agent"}))
	if err != nil || id.AuthMethod != AuthMethodOIDC {
		t.Errorf("disabled agent claim: %+v, %v", id, err)
	}

	if _, err := NewOIDCProvider(ctx, OIDCConfig{Issuer: srv.URL, AgentClaim: "type"}); err == nil {
		t.Error("AgentClaim without a value accepted")
	}
}

func TestIdentity_AgentID(t *testing.T) {
	for _, tc := range []struct {
		id   Identity
		want string
	}{
		{Identity{Subject: "s", Username: "a", AuthMethod: AuthMethodOIDC}, ""},
		{Identity{Subject: "s", Username: "a", AuthMethod: AuthMethodOIDCAgent}, "a"},
		{Identity{Subject: "a", Username: "a", AuthMethod: "mtls"}, "a"},
		{Identity{Subject: "a", Username: "a", AuthMethod: "api_key"}, "a"},
	} {
		if got := tc.id.AgentID(); got != tc.want {
			t.Errorf("%s AgentID = %q, want %q", tc.id.AuthMethod, got, tc.want)
		}
	}
}

func TestMiddleware_HumanNeverCarriesAgentName(t *testing.T) {
	agents := map[string]bool{"hive-lead": true}
	exists := func(_ context.Context, name string) (bool, error) {
		if name == "broken" {
			return false, errors.New("db down")
		}
		return agents[name], nil
	}
	ids := fixedIdentities{
		"human-named-agent": {Subject: "sub-m", Username: "hive-lead", Name: "Mallory", AuthMethod: AuthMethodOIDC},
		"human-sub-agent":   {Subject: "hive-lead", Username: "mallory", AuthMethod: AuthMethodOIDC},
		"human-plain":       {Subject: "sub-k", Username: "kaz", AuthMethod: AuthMethodOIDC},
		"human-broken":      {Subject: "sub-b", Username: "broken", AuthMethod: AuthMethodOIDC},
		"oidc-agent":        {Subject: "sub-a", Username: "hive-lead", AuthMethod: AuthMethodOIDCAgent},
		"hvk_agent":         {Subject: "hive-lead", Username: "hive-lead", AuthMethod: "api_key"},
	}
	var got Identity
	h := NewMiddleware(MiddlewareOptions{JWTValidator: ids, APIKeyValidator: ids, AgentExists: exists})(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ = IdentityFromContext(r.Context())
		}))
	for _, tc := range []struct {
		token     string
		status    int
		canonical string
	}{
		{"human-named-agent", http.StatusOK, "sub-m"},
		{"human-sub-agent", http.StatusUnauthorized, ""},
		{"human-plain", http.StatusOK, "kaz"},
		{"human-broken", http.StatusServiceUnavailable, ""},
		{"oidc-agent", http.StatusOK, "hive-lead"},
		{"hvk_agent", http.StatusOK, "hive-lead"},
	} {
		t.Run(tc.token, func(t *testing.T) {
			got = Identity{}
			req := httptest.NewRequest(http.MethodGet, "/v1/agents/me", nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("status = %d, want %d", rr.Code, tc.status)
			}
			if got.CanonicalName() != tc.canonical {
				t.Errorf("CanonicalName = %q, want %q", got.CanonicalName(), tc.canonical)
			}
		})
	}

}

type fixedIdentities map[string]Identity

func (f fixedIdentities) Validate(_ context.Context, token string) (Identity, error) {
	if id, ok := f[token]; ok {
		return id, nil
	}
	return Identity{}, ErrInvalidToken
}
