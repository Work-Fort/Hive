// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	hiveclient "github.com/Work-Fort/Hive/client"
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
		"allot_provider": "claude", "allot_account": "claude-work",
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

	// Allot slug overrides flow into the profile and bump lazily (no restart).
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/claude-work", root,
		map[string]any{"allot_account": "work-fleet", "allot_provider": "claude-max"})
	pr = decodeJSON[struct {
		Profile map[string]any `json:"profile"`
	}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", d, nil))
	if pr.Profile["profile_revision"] != float64(4) || pr.Profile["restart_requested_revision"] != float64(2) ||
		pr.Profile["allot_account"] != "work-fleet" || pr.Profile["allot_provider"] != "claude-max" {
		t.Errorf("after allot override = %v", pr.Profile)
	}
	ep := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/hive-dev/profile", l, nil))
	if ep.Effective == nil || ep.Effective.AllotAccount != "work-fleet" || ep.Effective.AllotProvider != "claude-max" ||
		ep.Effective.ProfileRevision != 4 || ep.Effective.RestartRequestedRevision != 2 {
		t.Errorf("effective after allot override = %+v", ep.Effective)
	}

	// Card never exposes account, base_url, credential_ref or extra_body.
	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/agents/by-identity/hive-dev/card", "reader-tok", nil)
	for _, leak := range []string{"base_url", "credential_ref", "claude-work", "gateway.example", "allot_", "work-fleet"} {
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
		prof.Effective.ProfileRevision != 5 || prof.Effective.RestartRequestedRevision != 5 {
		t.Errorf("after delete = %+v", prof)
	}

	// Referenced accounts cannot be deleted.
	e.expect(http.StatusConflict, http.MethodDelete, "/v1/catalog/accounts/local", root, nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/catalog/accounts/claude-work", root, nil)
}

func TestCredentialInventory_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	lead := &domain.Agent{ID: "hive-lead", Name: "hive-lead", TeamID: e.teamA.ID}
	if err := e.store.CreateAgent(context.Background(), lead); err != nil {
		t.Fatal(err)
	}
	e.tokens["lead-tok"] = hiveauth.Identity{Subject: lead.ID, Username: lead.ID, AuthMethod: "mtls"}
	const root, path = "root-tok", "/v1/catalog/credentials"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "*", "principals": []string{lead.ID}, "capabilities": []string{"agent:configure", "agent:read"}})

	put := func(source string, refs ...string) map[string]any {
		return map[string]any{"source": source, "refs": append([]string{}, refs...)}
	}
	type list struct {
		Source      string                  `json:"source"`
		Credentials []credentialRefResponse `json:"credentials"`
	}
	check := func(query string, want ...string) {
		t.Helper()
		got := []string{}
		for _, c := range decodeJSON[list](t, e.expect(http.StatusOK, http.MethodGet, path+query, root, nil)).Credentials {
			if c.LastSeenAt.IsZero() {
				t.Errorf("%s: zero last_seen_at", c.Ref)
			}
			got = append(got, c.Source+"/"+c.Ref)
		}
		if !slices.Equal(got, want) {
			t.Errorf("GET %s = %v, want %v", query, got, want)
		}
	}

	if raw := e.expect(http.StatusOK, http.MethodGet, path, root, nil); !strings.Contains(string(raw), `"credentials":[]`) {
		t.Errorf("empty inventory = %s", raw)
	}
	out := decodeJSON[list](t, e.expect(http.StatusOK, http.MethodPut, path, root, put("secret", "openai", "gemini-api-key", "openai")))
	if out.Source != "secret" || len(out.Credentials) != 2 || out.Credentials[0].Ref != "gemini-api-key" {
		t.Errorf("put = %+v", out)
	}
	e.expect(http.StatusOK, http.MethodPut, path, root, put("auth_share", "claude-work"))

	// agent:manage only: agent:configure sees neither the list nor the refs.
	for _, tok := range []string{"lead-tok", "agent-tok"} {
		e.expect(http.StatusForbidden, http.MethodGet, path, tok, nil)
		e.expect(http.StatusForbidden, http.MethodPut, path, tok, put("secret"))
	}

	e.expect(http.StatusUnprocessableEntity, http.MethodGet, path+"?source=vault", root, nil)
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, put("vault", "x"))
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, put("secret", slices.Repeat([]string{"a"}, 501)...))
	// Only an explicit empty list clears a source.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, map[string]any{"source": "secret"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, map[string]any{"source": "secret", "refs": nil})
	if raw := e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, put("secret", "sk-ant-RAWKEY")); strings.Contains(string(raw), "RAWKEY") {
		t.Errorf("error echoes the rejected value: %s", raw)
	}
	check("", "auth_share/claude-work", "secret/gemini-api-key", "secret/openai")

	e.expect(http.StatusOK, http.MethodPut, path, root, put("secret", "openai"))
	check("?source=secret", "secret/openai")
	e.expect(http.StatusOK, http.MethodPut, path, root, put("secret"))
	check("", "auth_share/claude-work")
}

func TestCatalogModelDefaults_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root, path = "root-tok", "/v1/catalog/accounts/local/models"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "local", "kind": "openai-compatible", "base_url": "http://127.0.0.1:8000/v1"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "kimi", "model_pattern": "*kimi*",
			"settings": map[string]any{"temperature": 0.6, "extra_body": map[string]any{"top_k": 5}}})
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root,
		map[string]any{"account": "local", "model": "kimi-k3"})
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}

	body := func(fields map[string]any) map[string]any {
		fields["id"] = "kimi-k3"
		return map[string]any{"models": []map[string]any{fields}}
	}
	put := func(fields map[string]any) discoveredModelResponse {
		t.Helper()
		cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodPut, path, root, body(fields)))
		if len(cat.Models) != 1 {
			t.Fatalf("catalog = %+v", cat)
		}
		return cat.Models[0]
	}
	effective := func() map[string]any {
		t.Helper()
		p := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/hive-dev/profile", root, nil))
		if p.Effective == nil {
			t.Fatal("no effective profile")
		}
		return p.Effective.Settings
	}

	m := put(map[string]any{"display_name": "Kimi", "context_window": 1000, "features": []string{"vision", "tools"},
		"default_settings": map[string]any{"max_output_tokens": 8192, "temperature": 1, "extra_body": map[string]any{"top_k": 1, "min_p": 0.1}}})
	if m.DefaultSettings["max_output_tokens"] != float64(8192) || m.DefaultSettings["temperature"] != float64(1) ||
		!slices.Equal(m.Features, []string{"vision", "tools"}) {
		t.Errorf("model = %+v", m)
	}
	for _, s := range []map[string]any{m.Settings, effective()} {
		extra, _ := s["extra_body"].(map[string]any)
		if s["max_output_tokens"] != float64(8192) || s["context_window"] != float64(1000) || s["temperature"] != 0.6 ||
			extra["top_k"] != float64(5) || extra["min_p"] != 0.1 {
			t.Errorf("merged settings = %v", s)
		}
	}

	// Rejected pushes leave the entry alone.
	for _, bad := range []map[string]any{
		{"default_settings": map[string]any{"max_output_tokens": 0}},
		{"default_settings": map[string]any{"compact_threshold": 2}},
		{"default_settings": map[string]any{"context_window": 1000}},
		{"default_settings": map[string]any{"max_context_window": 872000}},
		{"max_context_window": -1}, {"auto_compact_token_limit": -2}, {"effective_context_window_percent": 101},
		{"default_settings": map[string]any{"extra_body": []any{}}},
		{"features": []string{""}},
		{"features": slices.Repeat([]string{"a"}, 33)},
		{"max_output_tokens": 8192},
	} {
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, body(bad))
	}
	if s := effective(); s["max_output_tokens"] != float64(8192) {
		t.Errorf("after rejected pushes = %v", s)
	}

	// A refresh replaces everything it reports; omitted fields reset.
	if m = put(map[string]any{}); m.DisplayName != "" || m.ContextWindow != 0 || len(m.DefaultSettings) != 0 || len(m.Features) != 0 {
		t.Errorf("refreshed model = %+v", m)
	}
	s := effective()
	if _, ok := s["max_output_tokens"]; ok || s["context_window"] != nil {
		t.Errorf("dropped defaults linger: %v", s)
	}
}

func TestChatGPTAccount_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root, accounts = "root-tok", "/v1/catalog/accounts"
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	e.tokens["dev-tok"] = hiveauth.Identity{Subject: "hive-dev", Username: "hive-dev", AuthMethod: "mtls"}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "self", "principals": []string{"hive-dev"}, "capabilities": []string{"role:read", "memory:read"}})

	// Create and update refuse the fixed fields; an update cannot clear the credential.
	fixed := map[string]string{"base_url": "https://example.com/v1", "runtime": "adjutant-openai", "harness": "responses-loop", "provider": "openai-chatgpt"}
	body := func(extra ...string) map[string]any {
		b := map[string]any{"name": "chatgpt", "kind": "openai-chatgpt", "credential_ref": "chatgpt-login"}
		for _, f := range extra {
			b[f] = fixed[f]
		}
		return b
	}
	for f := range fixed {
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, accounts, root, body(f))
	}
	e.expect(http.StatusCreated, http.MethodPost, accounts, root, body())
	for f, v := range fixed {
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, accounts+"/chatgpt", root, map[string]any{f: v})
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, accounts+"/chatgpt", root, map[string]any{"credential_ref": ""})

	// Switching the kind checks what the account already stores.
	e.expect(http.StatusCreated, http.MethodPost, accounts, root,
		map[string]any{"name": "api", "kind": "openai-compatible", "base_url": "http://127.0.0.1:8000/v1", "credential_ref": "k", "harness": "custom"})
	toChatGPT := map[string]any{"kind": "openai-chatgpt"}
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, accounts+"/api", root, toChatGPT)
	toChatGPT["base_url"] = ""
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, accounts+"/api", root, toChatGPT)
	toChatGPT["harness"] = ""
	e.expect(http.StatusOK, http.MethodPatch, accounts+"/api", root, toChatGPT)

	// Own unsupported values are refused on agents and teams; null is not.
	unsupported := map[string]any{"temperature": 0.5, "top_p": 0.5, "max_output_tokens": 100, "echo_reasoning_content": false, "extra_body": map[string]any{"top_k": 1}}
	profile := func(settings map[string]any) map[string]any {
		return map[string]any{"account": "chatgpt", "model": "gpt", "settings": settings}
	}
	agentPath, teamPath := "/v1/agents/hive-dev/profile", "/v1/teams/"+e.teamA.ID+"/profile"
	for _, path := range []string{agentPath, teamPath} {
		nulls := map[string]any{"reasoning_effort": "high"}
		for k, v := range unsupported {
			e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, profile(map[string]any{k: v}))
			nulls[k] = nil
		}
		e.expect(http.StatusOK, http.MethodPut, path, root, profile(nulls))
	}
	// The account counts also when it is inherited from the team.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, agentPath, root, map[string]any{"settings": map[string]any{"temperature": 0.5}})

	// Inherited values from model defaults, a preset and the team are dropped.
	e.expect(http.StatusCreated, http.MethodPost, accounts, root,
		map[string]any{"name": "local", "kind": "openai-compatible", "base_url": "http://127.0.0.1:8000/v1"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "any", "settings": unsupported})
	cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodPut, accounts+"/chatgpt/models", root,
		map[string]any{"models": []map[string]any{{"id": "gpt", "context_window": 1000, "default_settings": unsupported}}}))
	if s := cat.Models[0].Settings; len(s) != 1 || s["context_window"] != float64(1000) {
		t.Errorf("catalog settings = %v", s)
	}
	e.expect(http.StatusOK, http.MethodPut, teamPath, root, map[string]any{"account": "local", "model": "gpt", "settings": unsupported})
	e.expect(http.StatusOK, http.MethodPut, agentPath, root, profile(map[string]any{"reasoning_effort": "high"}))

	got := decodeJSON[struct {
		Profile map[string]any `json:"profile"`
	}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "dev-tok", nil)).Profile
	delete(got, "profile_revision")
	delete(got, "restart_requested_revision")
	want := map[string]any{
		"account": "chatgpt", "account_kind": "openai-chatgpt", "runtime": "adjutant-native", "harness": "responses-loop",
		"provider": "openai-chatgpt", "model": "gpt", "credential_ref": "chatgpt-login",
		"allot_provider": "openai-chatgpt", "allot_account": "chatgpt",
		"model_context": map[string]any{"context_window": float64(1000)},
		"settings":      map[string]any{"context_window": float64(1000), "reasoning_effort": "high"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("provisioned profile = %v, want %v", got, want)
	}
}

func TestGitHubCopilotAccount_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root, accounts = "root-tok", "/v1/catalog/accounts"
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	e.tokens["dev-tok"] = hiveauth.Identity{Subject: "hive-dev", Username: "hive-dev", AuthMethod: "mtls"}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "self", "principals": []string{"hive-dev"}, "capabilities": []string{"role:read", "memory:read"}})

	// The credential is optional: none, a PAT secret, or a shared login.
	e.expect(http.StatusCreated, http.MethodPost, accounts, root, map[string]any{"name": "copilot", "kind": "github-copilot"})
	e.expect(http.StatusCreated, http.MethodPost, accounts, root,
		map[string]any{"name": "copilot-pat", "kind": "github-copilot", "credential_ref": "copilot-token"})

	for _, tc := range []struct{ account, credential string }{{"copilot", ""}, {"copilot-pat", "copilot-token"}} {
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
			map[string]any{"account": tc.account, "model": "gpt-5"})
		got := decodeJSON[struct {
			Profile map[string]any `json:"profile"`
		}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "dev-tok", nil)).Profile
		if got["account"] != tc.account || got["account_kind"] != "github-copilot" || got["runtime"] != "adjutant-acp" ||
			got["harness"] != "copilot" || got["provider"] != "github-copilot" || got["model"] != "gpt-5" {
			t.Errorf("%s: provisioned profile = %v", tc.account, got)
		}
		if cred, _ := got["credential_ref"].(string); cred != tc.credential {
			t.Errorf("%s: credential_ref = %q, want %q", tc.account, cred, tc.credential)
		}
	}
}

func TestGrokAndXAIAccounts_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root, accounts = "root-tok", "/v1/catalog/accounts"
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	e.tokens["dev-tok"] = hiveauth.Identity{Subject: "hive-dev", Username: "hive-dev", AuthMethod: "mtls"}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root,
		map[string]any{"team": "self", "principals": []string{"hive-dev"}, "capabilities": []string{"role:read", "memory:read"}})

	e.expect(http.StatusCreated, http.MethodPost, accounts, root, map[string]any{"name": "grok", "kind": "grok-acp", "credential_ref": "grok"})
	e.expect(http.StatusCreated, http.MethodPost, accounts, root, map[string]any{"name": "xai", "kind": "xai-api", "credential_ref": "xai-key"})

	for _, tc := range []struct{ account, kind, runtime, harness, credential, allot string }{
		{"grok", "grok-acp", "adjutant-acp", "grok", "grok", "grok"},
		{"xai", "xai-api", "adjutant-native", "responses-loop", "xai-key", "xai-api"},
	} {
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
			map[string]any{"account": tc.account, "model": "grok-5-beta", "settings": map[string]any{"reasoning_effort": "max"}})
		got := decodeJSON[struct {
			Profile map[string]any `json:"profile"`
		}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "dev-tok", nil)).Profile
		for field, want := range map[string]string{"account_kind": tc.kind, "runtime": tc.runtime, "harness": tc.harness,
			"provider": "xai", "credential_ref": tc.credential, "allot_provider": tc.allot} {
			if got[field] != want {
				t.Errorf("%s: %s = %v, want %q", tc.account, field, got[field], want)
			}
		}
		if _, ok := got["base_url"]; ok {
			t.Errorf("%s: base_url = %v", tc.account, got["base_url"])
		}
	}

	// The key never goes to another host: not on creation, on an update, or
	// with an address left over from another kind.
	gateway := "https://gateway.example.com/v1"
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, accounts, root,
		map[string]any{"name": "bad", "kind": "xai-api", "credential_ref": "xai-key", "base_url": gateway})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, accounts, root,
		map[string]any{"name": "bad", "kind": "xai-api", "credential_ref": "xai-key", "provider": "openai-compatible"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, accounts+"/xai", root, map[string]any{"base_url": gateway})
	e.expect(http.StatusCreated, http.MethodPost, accounts, root,
		map[string]any{"name": "compat", "kind": "openai-compatible", "credential_ref": "compat-key", "base_url": gateway})
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, accounts+"/compat", root, map[string]any{"kind": "xai-api"})
	e.expect(http.StatusOK, http.MethodPatch, accounts+"/compat", root, map[string]any{"kind": "xai-api", "base_url": ""})
}

func TestProfiles_ListAgentProfiles(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()

	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*domain.Agent{
		{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID},
		{ID: "flow-dev", Name: "flow-dev", TeamID: teamB.ID},
	} {
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	root := "root-tok"
	e.grant("rita", e.teamA.Name, "agent:read")
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "local", "kind": "openai-compatible", "base_url": "http://10.1.2.3:8000/v1", "credential_ref": "local-key"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root,
		map[string]any{"account": "local", "model": "kimi"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"model": "deepseek"})

	byID := func(list []agentProfileResponse) map[string]agentProfileResponse {
		m := map[string]agentProfileResponse{}
		for _, p := range list {
			m[p.AgentID] = p
		}
		return m
	}

	// An admin reads every agent in one request, with the secrets-adjacent fields.
	all := byID(decodeJSON[[]agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agent-profiles", root, nil)))
	if len(all) != 4 {
		t.Fatalf("admin sees %d profiles, want 4: %v", len(all), all)
	}
	dev := all["hive-dev"]
	if dev.Profile == nil || dev.Profile.Model != "deepseek" || dev.TeamDefault == nil || dev.TeamDefault.Model != "kimi" {
		t.Errorf("hive-dev layers = %+v / %+v", dev.Profile, dev.TeamDefault)
	}
	if dev.Effective == nil || dev.Effective.Model != "deepseek" || dev.Effective.Account != "local" ||
		dev.Effective.CredentialRef != "local-key" || dev.Effective.BaseURL == "" {
		t.Errorf("hive-dev effective = %+v", dev.Effective)
	}
	if all["flow-dev"].Effective != nil || all["flow-dev"].TeamDefault != nil {
		t.Errorf("flow-dev should not resolve: %+v", all["flow-dev"])
	}
	// The list matches the single-agent view.
	single := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/hive-dev/profile", root, nil))
	if !reflect.DeepEqual(single, dev) {
		t.Errorf("list view %+v differs from single view %+v", dev, single)
	}

	// team_id narrows the list.
	onlyB := decodeJSON[[]agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agent-profiles?team_id="+teamB.ID, root, nil))
	if len(onlyB) != 1 || onlyB[0].AgentID != "flow-dev" {
		t.Errorf("team_id filter = %+v", onlyB)
	}

	// A reader of team A sees only team A, redacted.
	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/agent-profiles", "reader-tok", nil)
	if strings.Contains(string(raw), "credential_ref") || strings.Contains(string(raw), "base_url") {
		t.Errorf("reader list leaks fields: %s", raw)
	}
	reader := byID(decodeJSON[[]agentProfileResponse](t, raw))
	if _, ok := reader["flow-dev"]; ok || len(reader) != 3 {
		t.Errorf("reader sees %v, want team A only", slices.Collect(maps.Keys(reader)))
	}
	if reader["hive-dev"].Effective == nil || reader["hive-dev"].Effective.Model != "deepseek" {
		t.Errorf("reader effective = %+v", reader["hive-dev"].Effective)
	}

	// A caller who may read no agents is refused.
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agent-profiles", "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agent-profiles?team_id="+teamB.ID, "reader-tok", nil)
}

type catalogModelsResponse = hiveclient.CatalogModels
type discoveredModelResponse = hiveclient.DiscoveredModel

func TestCatalogContextProvisioning(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root, path = "root-tok", "/v1/catalog/accounts/chat/models"
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	e.tokens["dev-tok"] = hiveauth.Identity{Subject: "hive-dev", Username: "hive-dev", AuthMethod: "mtls"}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", root, map[string]any{"team": "self", "principals": []string{"hive-dev"}, "capabilities": []string{"role:read", "memory:read"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root, map[string]any{"name": "chat", "kind": "openai-chatgpt", "credential_ref": "login"})
	empty := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodGet, path, root, nil))
	if empty.Models == nil || len(empty.Models) != 0 {
		t.Fatal("empty catalog must contain models: []")
	}
	put := func(complete bool, models ...map[string]any) []discoveredModelResponse {
		t.Helper()
		// Legacy Go reader: token counts must be numbers and all three dates RFC3339.
		return decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodPut, path, root, map[string]any{"models": models, "complete": complete})).Models
	}
	put(false, map[string]any{"id": "a", "context_window": 272000, "max_context_window": 872000, "auto_compact_token_limit": 320000, "effective_context_window_percent": 95}, map[string]any{"id": "b", "context_window": 500000})
	ms := put(true, map[string]any{"id": "a", "max_context_window": nil, "context_window": nil, "auto_compact_token_limit": nil})
	if len(ms) != 2 || ms[0].ContextWindow != 272000 || ms[0].DiscoveredAt.IsZero() || ms[0].LastSeenAt.IsZero() || ms[0].UnavailableSince != nil || ms[1].ContextWindow != 500000 || ms[1].UnavailableSince == nil || ms[1].UnavailableSince.IsZero() {
		t.Fatalf("catalog: %+v", ms)
	}
	for _, tc := range []struct{ override, query, want int64 }{{0, 0, 272000}, {400000, 0, 400000}, {400000, 350000, 350000}, {950000, 0, 872000}, {400000, 950000, 872000}} {
		settings := map[string]any{"compact_threshold": 0.75}
		if tc.override > 0 {
			settings["context_window"] = tc.override
		}
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root, map[string]any{"account": "chat", "model": "a", "settings": settings})
		url := "/v1/agents/me/provisioning"
		if tc.query > 0 {
			url += "?context_window=" + strconv.FormatInt(tc.query, 10)
		}
		got := decodeJSON[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, url, "dev-tok", nil))
		if got.ContextWindow != tc.want || got.MemoryBudgetTokens != domain.MemoryBudget(tc.want, domain.DefaultMemoryShare) {
			t.Errorf("%+v: window %d, budget %d", tc, got.ContextWindow, got.MemoryBudgetTokens)
		}
		c := modelContextProto(got.Profile.ModelContext)
		if c.GetContextWindow() != 272000 || c.GetMaxContextWindow() != 872000 || c.GetAutoCompactTokenLimit() != 320000 || c.GetEffectiveContextWindowPercent() != 95 {
			t.Fatalf("metadata: %v", c)
		}
		want := int64(272000)
		if tc.override > 0 {
			want = min(tc.override, 872000)
		}
		if !maps.Equal(got.Profile.Settings, map[string]any{"context_window": float64(want), "compact_threshold": 0.75}) {
			t.Errorf("settings: %v", got.Profile.Settings)
		}
	}
	// Changing only the advertised ceiling must not overwrite the preference.
	const profilePath = "/v1/agents/hive-dev/profile"
	e.expect(http.StatusOK, http.MethodPut, profilePath, root, map[string]any{
		"account": "chat", "model": "a", "settings": map[string]any{"context_window": 128000},
	})
	for _, step := range []struct{ ceiling, want int64 }{{872000, 128000}, {96000, 96000}, {872000, 128000}} {
		put(true, map[string]any{"id": "a", "max_context_window": step.ceiling})
		url := "/v1/agents/me/provisioning"
		if step.ceiling == 96000 {
			url += "?context_window=128000" // stale runner hint
		}
		got := decodeJSON[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, url, "dev-tok", nil))
		if got.Profile == nil || got.Profile.ModelContext.GetContextWindow() != 272000 || got.Profile.ModelContext.GetMaxContextWindow() != step.ceiling || got.Profile.Settings["context_window"] != float64(step.want) {
			t.Fatalf("ceiling %d: resolved profile %+v", step.ceiling, got.Profile)
		}
		if got.ContextWindow != step.want || got.MemoryBudgetTokens != domain.MemoryBudget(step.want, domain.DefaultMemoryShare) {
			t.Fatalf("ceiling %d: window %d, budget %d", step.ceiling, got.ContextWindow, got.MemoryBudgetTokens)
		}
		saved := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, profilePath, root, nil))
		if saved.Profile == nil || saved.Profile.Settings["context_window"] != float64(128000) {
			t.Fatalf("ceiling %d: stored preference %+v", step.ceiling, saved.Profile)
		}
	}
	ms = put(false, map[string]any{"id": "a", "max_context_window": nil, "auto_compact_token_limit": nil, "effective_context_window_percent": nil})
	if m := ms[0]; m.MaxContextWindow != nil || m.AutoCompactTokenLimit != nil || m.EffectiveContextWindowPercent != nil || m.ContextWindow != 0 {
		t.Fatalf("unknown metadata: %+v", m)
	}
}
