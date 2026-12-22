// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// catalog:report lists the accounts and reads and reports the models of
// every account, and nothing else; only a global grant counts.
func TestCatalogReport_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	const root = "root-tok"

	target := &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}
	if err := e.store.CreateAgent(ctx, target); err != nil {
		t.Fatal(err)
	}
	e.tokens["refresher-tok"] = hiveauth.Identity{Subject: "catalog-refresher", Username: "catalog-refresher", AuthMethod: "mtls"}
	e.tokens["scoped-tok"] = hiveauth.Identity{Subject: "team-refresher", Username: "team-refresher", AuthMethod: "mtls"}

	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "local", "kind": "openai-compatible", "base_url": "http://10.1.2.3:8000/v1", "credential_ref": "local-key"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "kimi", "provider_pattern": "openai-compatible", "model_pattern": "*kimi*"})

	report := map[string]any{"models": []map[string]any{{"id": "kimi-k2"}}}
	accounts := []string{"claude-work", "local"}

	// Without a grant, and with a team-scoped grant, everything is refused.
	e.grant("team-refresher", "self", "catalog:report")
	for _, tok := range []string{"refresher-tok", "scoped-tok"} {
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts", tok, nil)
		for _, a := range accounts {
			e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/"+a+"/models", tok, nil)
			e.expect(http.StatusForbidden, http.MethodPut, "/v1/catalog/accounts/"+a+"/models", tok, report)
		}
	}

	e.grant("catalog-refresher", "*", "catalog:report")
	tok := "refresher-tok"

	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts", tok, nil)
	list := decodeJSON[[]map[string]any](t, raw)
	if len(list) != 2 || list[0]["name"] != "claude-work" || list[0]["kind"] != "claude-acp" ||
		list[1]["name"] != "local" || list[1]["kind"] != "openai-compatible" {
		t.Errorf("account list = %s", raw)
	}
	for _, f := range []string{"base_url", "credential_ref", "keeper", "10.1.2.3", "local-key"} {
		if strings.Contains(string(raw), f) {
			t.Errorf("account list leaks %q: %s", f, raw)
		}
	}

	for _, a := range accounts {
		cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/catalog/accounts/"+a+"/models", tok, report))
		if cat.Account != a || len(cat.Models) != 1 || cat.Models[0].ID != "kimi-k2" {
			t.Errorf("%s: put = %+v", a, cat)
		}
		cat = decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/"+a+"/models", tok, nil))
		if cat.Account != a || len(cat.Models) != 1 {
			t.Errorf("%s: get = %+v", a, cat)
		}
	}
	e.expect(http.StatusNotFound, http.MethodPut, "/v1/catalog/accounts/nope/models", tok, report)

	// Nothing else: accounts, credentials, presets, profiles and sign-ins.
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/v1/catalog/accounts", map[string]any{"name": "x", "kind": "claude-acp", "credential_ref": "x"}},
		{http.MethodGet, "/v1/catalog/accounts/local", nil},
		{http.MethodPatch, "/v1/catalog/accounts/local", map[string]any{"description": "x"}},
		{http.MethodDelete, "/v1/catalog/accounts/local", nil},
		{http.MethodGet, "/v1/catalog/credentials", nil},
		{http.MethodGet, "/v1/catalog/presets", nil},
		{http.MethodPost, "/v1/catalog/presets", map[string]any{"name": "p", "model_pattern": "*"}},
		{http.MethodGet, "/v1/catalog/presets/kimi", nil},
		{http.MethodPatch, "/v1/catalog/presets/kimi", map[string]any{"tier": "frontier"}},
		{http.MethodDelete, "/v1/catalog/presets/kimi", nil},
		{http.MethodGet, "/v1/agent-profiles", nil},
		{http.MethodGet, "/v1/agents/hive-dev/profile", nil},
		{http.MethodPut, "/v1/agents/hive-dev/profile", map[string]any{"account": "local", "model": "kimi-k2"}},
		{http.MethodDelete, "/v1/agents/hive-dev/profile", nil},
		{http.MethodGet, "/v1/teams/" + e.teamA.ID + "/profile", nil},
		{http.MethodPut, "/v1/teams/" + e.teamA.ID + "/profile", map[string]any{"account": "local", "model": "kimi-k2"}},
		{http.MethodPost, "/v1/profiles/resolve-candidates", map[string]any{"agent": "hive-dev"}},
		{http.MethodGet, "/v1/catalog/sign-in-settings", nil},
		{http.MethodGet, "/v1/catalog/accounts/local/sign-in", nil},
	} {
		e.expect(http.StatusForbidden, c.method, c.path, tok, c.body)
	}
	// The keeper's sign-in list needs no grant and holds only kept accounts.
	if raw := e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", tok, nil); strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("sign-ins = %s", raw)
	}
}
