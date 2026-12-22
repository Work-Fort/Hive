// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

// TestOIDCHumanNamedLikeAgent covers a token from the trusted issuer whose
// preferred_username equals an agent ID: without the agent claim it is a
// person and gets no agent context, no agent grants and no provisioning.
// Agents (OIDC with the agent claim, mTLS, API keys) keep working.
func TestOIDCHumanNamedLikeAgent(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	agentID := e.agentA.ID

	e.tokens["human-as-agent"] = hiveauth.Identity{Subject: "sub-mallory", Username: agentID, AuthMethod: hiveauth.AuthMethodOIDC}
	e.tokens["human-sub-agent"] = hiveauth.Identity{Subject: agentID, Username: "mallory", AuthMethod: hiveauth.AuthMethodOIDC}
	e.tokens["oidc-agent"] = hiveauth.Identity{Subject: "sub-agent-alpha", Username: agentID, AuthMethod: hiveauth.AuthMethodOIDCAgent}
	keys := mapTokenValidator{"hvk_alpha": {Subject: agentID, Username: agentID, AuthMethod: "api_key"}}
	health := NewHealthService()
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, APIKeyValidator: keys, Policy: e.prov,
		BootstrapAdmins: []string{"root-admin"}, Health: health, Store: e.store,
		Provisioning: NewProvisioningService(e.store, health, 10),
	})

	// A bare rule naming the agent: it must reach agents only.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok", map[string]any{
		"team": "*", "principals": []string{agentID},
		"capabilities": []string{"role:read", "memory:read", "memory:write", "agent:read"},
	})

	// The human named like the agent.
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/me", "human-as-agent", nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/me/provisioning", "human-as-agent", nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/me/handoff", "human-as-agent", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/"+agentID, "human-as-agent", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/"+agentID+"/provisioning", "human-as-agent", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/"+agentID+"/memory", "human-as-agent", nil)

	// A human whose sub is an agent ID is refused outright.
	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/agents/me", "human-sub-agent", nil)

	// Agents keep working, by every method.
	for _, tok := range []string{"oidc-agent", "agent-tok", "hvk_alpha"} {
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me", tok, nil)
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", tok, nil)
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+agentID, tok, nil)
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+agentID+"/memory", tok, nil)
	}

	// Other people are unaffected.
	e.expect(http.StatusOK, http.MethodGet, "/v1/teams", "root-tok", nil)
}

// TestMCPSessionHumanGetsNoAgent checks the MCP session on its own: even an
// identity that reached it unfiltered (the middleware drops the username)
// resolves to no agent when it is a person.
func TestMCPSessionHumanGetsNoAgent(t *testing.T) {
	e := newDBPolicyEnv(t, nil)
	agentID := e.agentA.ID
	hook := httpContextFunc()
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)

	for _, tc := range []struct {
		name    string
		id      hiveauth.Identity
		wantErr bool
	}{
		{"oidc human", hiveauth.Identity{Subject: "sub-mallory", Username: agentID, AuthMethod: hiveauth.AuthMethodOIDC}, true},
		{"oidc agent", hiveauth.Identity{Subject: "sub-agent", Username: agentID, AuthMethod: hiveauth.AuthMethodOIDCAgent}, false},
		{"mtls", hiveauth.Identity{Subject: agentID, Username: agentID, AuthMethod: "mtls"}, false},
		{"api key", hiveauth.Identity{Subject: agentID, Username: agentID, AuthMethod: "api_key"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := hook(hiveauth.ContextWithIdentity(context.Background(), tc.id), req)
			ctx, err := resolveAgent(ctx, e.store)
			if (err != nil) != tc.wantErr {
				t.Fatalf("resolveAgent err = %v, wantErr %v", err, tc.wantErr)
			}
			if got := AgentFromContext(ctx); (got == nil) != tc.wantErr {
				t.Errorf("agent = %v", got)
			}
		})
	}
}
