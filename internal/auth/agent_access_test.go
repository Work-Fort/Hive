// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type oneIdentity struct{ id Identity }

func (v oneIdentity) Validate(context.Context, string) (Identity, error) { return v.id, nil }

func TestMiddleware_AgentAccess(t *testing.T) {
	denied := func(_ context.Context, name string, orName bool) (bool, error) {
		if name == "display name" {
			return orName, nil
		}
		if name == "broken" {
			return false, errors.New("no database")
		}
		return name == "quarantined", nil
	}
	for _, c := range []struct {
		name, token string
		id          Identity
		want        int
	}{
		{"api key", "hvk_x", Identity{Subject: "quarantined", Username: "quarantined", AuthMethod: "api_key"}, 403},
		{"oidc agent by username", "jwt", Identity{Subject: "sub-1", Username: "quarantined", AuthMethod: AuthMethodOIDCAgent}, 403},
		{"oidc agent by subject", "jwt", Identity{Subject: "quarantined", Username: "other", AuthMethod: AuthMethodOIDCAgent}, 403},
		{"unknown state", "hvk_x", Identity{Subject: "broken", Username: "broken", AuthMethod: "api_key"}, 503},
		{"unknown state of the username", "jwt", Identity{Subject: "sub-1", Username: "broken", AuthMethod: AuthMethodOIDCAgent}, 503},
		{"api key for the agent's name", "hvk_x", Identity{Subject: "display name", Username: "display name", AuthMethod: "api_key"}, 403},
		{"service named like an agent", "jwt", Identity{Subject: "display name", Username: "display name", AuthMethod: "mtls"}, 200},
		{"active agent", "hvk_x", Identity{Subject: "agent-1", Username: "agent-1", AuthMethod: "api_key"}, 200},
		{"person", "jwt", Identity{Subject: "sub-2", Username: "quarantined", AuthMethod: AuthMethodOIDC}, 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			served, observed := false, false
			h := NewMiddleware(MiddlewareOptions{
				JWTValidator: oneIdentity{c.id}, APIKeyValidator: oneIdentity{c.id}, AgentAccessDenied: denied,
				OnOIDCAuthenticated: func(context.Context, Identity) { observed = true },
			})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
			req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
			req.Header.Set("Authorization", "Bearer "+c.token)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != c.want || served != (c.want == 200) || (observed && !served) {
				t.Errorf("status %d, served %v, observed %v; want %d", rr.Code, served, observed, c.want)
			}
			if strings.Contains(rr.Body.String(), "database") {
				t.Errorf("the answer has the internal error: %s", rr.Body)
			}
		})
	}
}
