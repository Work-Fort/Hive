// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

func decodeJSON[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func TestProfiles_AuthzAndProvisioning(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()

	lead := &domain.Agent{ID: "hive-lead", Name: "hive-lead", TeamID: e.teamA.ID}
	dev := &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID, LeadID: "hive-lead"}
	other := &domain.Agent{ID: "flow-dev", Name: "flow-dev", TeamID: e.teamA.ID}
	for _, a := range []*domain.Agent{lead, dev, other} {
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	e.tokens["lead-tok"] = hiveauth.Identity{Subject: lead.ID, Username: lead.ID, AuthMethod: "mtls"}
	e.tokens["dev-tok"] = hiveauth.Identity{Subject: dev.ID, Username: dev.ID, AuthMethod: "mtls"}

	root := "root-tok"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "self", "principals": []string{lead.ID}, "capabilities": []string{"agent:configure"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "self", "principals": []string{dev.ID}, "capabilities": []string{"role:read", "memory:read"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "*", "principals": []string{"rita"}, "capabilities": []string{"agent:read"}})

	// Admin-only account and preset management.
	l := "lead-tok"
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/catalog/accounts", l,
		map[string]any{"name": "sneaky", "kind": "openai-compatible", "base_url": "http://evil.example"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "local", "kind": "openai-compatible", "base_url": "http://10.1.2.3:8000/v1"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "bad", "kind": "claude-acp", "credential_ref": "sk-ant-RAWKEY"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/catalog/presets", l,
		map[string]any{"name": "p", "model_pattern": "*"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "kimi", "provider_pattern": "openai-compatible", "model_pattern": "*kimi*",
			"settings": map[string]any{"echo_reasoning_content": true}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "deepseek", "provider_pattern": "openai-compatible", "model_pattern": "deepseek*",
			"settings": map[string]any{"echo_reasoning_content": false}})

	// Leads list accounts without secrets-adjacent fields.
	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts", l, nil)
	if strings.Contains(string(raw), "credential_ref") || strings.Contains(string(raw), "base_url") {
		t.Errorf("lead account list leaks fields: %s", raw)
	}
	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts", root, nil)
	if !strings.Contains(string(raw), `"credential_ref":"claude-work"`) {
		t.Errorf("admin account list missing credential_ref: %s", raw)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts", "agent-tok", nil)

	// Additive catalog discovery with preset auto-apply.
	cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/catalog/accounts/local/models", l,
		map[string]any{"models": []map[string]any{{"id": "moonshot/kimi-k3", "context_window": 262144}, {"id": "deepseek-v4"}}}))
	if cat.Added != 2 || len(cat.Models) != 2 || cat.Models[0].Preset != "deepseek" || cat.Models[1].Preset != "kimi" ||
		cat.Models[1].Settings["echo_reasoning_content"] != true || cat.Models[1].Settings["context_window"] != float64(262144) {
		t.Errorf("catalog = %+v", cat)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/catalog/accounts/local/models", l,
		map[string]any{"models": []map[string]any{{"id": "has space"}}})
	e.expect(http.StatusNotFound, http.MethodPut, "/v1/catalog/accounts/nope/models", l,
		map[string]any{"models": []map[string]any{{"id": "x"}}})

	// Lead configures its direct report only.
	prof := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", l,
		map[string]any{"account": "claude-work", "model": "claude-opus-5-5", "settings": map[string]any{"temperature": 0.7, "context_window": 200000}}))
	if prof.Effective == nil || prof.Effective.ProfileRevision != 1 || prof.Effective.RestartRequestedRevision != 0 ||
		prof.Effective.CredentialRef != "" || prof.Profile == nil || prof.Profile.UpdatedBy != "hive-lead" {
		t.Errorf("lead put profile = %+v", prof)
	}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/flow-dev/profile", l,
		map[string]any{"account": "claude-work", "model": "claude-opus-5-5"})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/hive-dev/profile", "agent-tok",
		map[string]any{"account": "claude-work", "model": "claude-opus-5-5"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-dev/profile", l,
		map[string]any{"account": "nope", "model": "claude-opus-5-5"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-dev/profile", l,
		map[string]any{"account": "claude-work"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-dev/profile", l,
		map[string]any{"account": "claude-work", "model": "m", "settings": map[string]any{"extra_body": map[string]any{"tools": []any{}}}})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", l,
		map[string]any{"account": "claude-work", "model": "claude-opus-5-5"})

	prof = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", l,
		map[string]any{"account": "claude-work", "model": "claude-opus-5-5", "settings": map[string]any{"temperature": 0.7, "context_window": 200000}, "apply_immediately": true}))
	if prof.Effective.ProfileRevision != 2 || prof.Effective.RestartRequestedRevision != 2 {
		t.Errorf("apply immediately = %+v", prof.Effective)
	}

	// Worker provisioning carries the frozen profile block.
	d := "dev-tok"
	var pr struct {
		Profile map[string]any `json:"profile"`
	}
	pr = decodeJSON[struct {
		Profile map[string]any `json:"profile"`
	}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning?project=hive&work_item=wi_1", d, nil))
	want := map[string]any{
		"account": "claude-work", "account_kind": "claude-acp", "runtime": "adjutant-acp", "harness": "claude-agent-acp",
		"provider": "anthropic", "model": "claude-opus-5-5", "credential_ref": "claude-work",
		"profile_revision": float64(2), "restart_requested_revision": float64(2),
	}
	for k, v := range want {
		if pr.Profile[k] != v {
			t.Errorf("profile[%s] = %v, want %v", k, pr.Profile[k], v)
		}
	}
	if _, ok := pr.Profile["base_url"]; ok {
		t.Error("empty base_url must be omitted")
	}
	if s := pr.Profile["settings"].(map[string]any); s["temperature"] != 0.7 || s["context_window"] != float64(200000) {
		t.Errorf("settings = %v", s)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/me/provisioning?project=flow", d, nil)

	// Account edits bump the revision lazily (no restart).
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/claude-work", root,
		map[string]any{"base_url": "https://gateway.example/v1"})
	pr = decodeJSON[struct {
		Profile map[string]any `json:"profile"`
	}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", d, nil))
	if pr.Profile["profile_revision"] != float64(3) || pr.Profile["restart_requested_revision"] != float64(2) ||
		pr.Profile["base_url"] != "https://gateway.example/v1" {
		t.Errorf("after account edit = %v", pr.Profile)
	}
	pr = decodeJSON[struct {
		Profile map[string]any `json:"profile"`
	}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", d, nil))
	if pr.Profile["profile_revision"] != float64(3) {
		t.Errorf("unchanged profile must not bump: %v", pr.Profile)
	}

	// Card never exposes account, base_url, credential_ref or extra_body.
	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/agents/by-identity/hive-dev/card", "reader-tok", nil)
	for _, leak := range []string{"base_url", "credential_ref", "claude-work", "gateway.example"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("card leaks %q: %s", leak, raw)
		}
	}
	card := decodeJSON[agentCardResponse](t, raw)
	if card.Profile == nil || card.Profile.Model != "claude-opus-5-5" || card.Profile.Runtime != "adjutant-acp" {
		t.Errorf("card = %+v", card)
	}
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/by-identity/nobody/card", "reader-tok", nil)

	// Team default (admin) applies to agents without their own profile.
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root,
		map[string]any{"account": "local", "model": "moonshot/kimi-k3"})
	op := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/flow-dev/profile", root, nil))
	if op.Effective == nil || op.Effective.Preset != "kimi" || op.Effective.BaseURL != "http://10.1.2.3:8000/v1" ||
		op.Effective.Settings["echo_reasoning_content"] != true || op.Effective.ProfileRevision != 1 {
		t.Errorf("team default effective = %+v", op.Effective)
	}

	// Removing the agent's own profile falls back to the team default.
	prof = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodDelete, "/v1/agents/hive-dev/profile?apply_immediately=true", l, nil))
	if prof.Profile != nil || prof.Effective == nil || prof.Effective.Account != "local" ||
		prof.Effective.ProfileRevision != 4 || prof.Effective.RestartRequestedRevision != 4 {
		t.Errorf("after delete = %+v", prof)
	}

	// Referenced accounts cannot be deleted.
	e.expect(http.StatusConflict, http.MethodDelete, "/v1/catalog/accounts/local", root, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/catalog/accounts/claude-work", root, nil)
}
