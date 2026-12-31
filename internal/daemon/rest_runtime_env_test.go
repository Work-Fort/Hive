// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

// TestRuntimeSettingAccessVectors runs the access part of Proto's
// contract-tests/hive_device_grants_and_runtime_settings.json.
func TestRuntimeSettingAccessVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/hive_device_grants_and_runtime_settings.json")
	must(t, err)
	var file struct {
		Access []struct {
			ID, Route string
			Grants    []struct{ Capability, Scope string }
			Status    int
		}
	}
	must(t, json.Unmarshal(raw, &file))
	if len(file.Access) == 0 {
		t.Fatal("no vectors")
	}
	e := newDBPolicyEnv(t, []string{"root-admin"})
	for _, c := range file.Access {
		e.tokens[c.ID] = hiveauth.Identity{Subject: "sub-" + c.ID, Username: c.ID, AuthMethod: hiveauth.AuthMethodOIDC}
		for _, g := range c.Grants {
			team := "*"
			if g.Scope == "team" {
				team = e.teamA.Name
			}
			e.grant(c.ID, team, g.Capability)
		}
		e.expect(c.Status, http.MethodGet, c.Route, c.ID, nil)
		if c.Route == keeperSettingsPath {
			e.expect(c.Status, http.MethodPut, c.Route, c.ID, map[string]string{"default_keeper": "k"})
			continue
		}
		e.expect(c.Status, http.MethodPut, c.Route+"/adjutant-acp", c.ID, map[string]any{"env": map[string]string{"MODE": "a"}})
		want := http.StatusNoContent
		if c.Status != http.StatusOK {
			want = c.Status
		}
		e.expect(want, http.MethodDelete, c.Route+"/adjutant-acp", c.ID, nil)
	}
	// policy:admin alone is not enough.
	e.tokens["padm"] = hiveauth.Identity{Subject: "sub-padm", Username: "padm", AuthMethod: hiveauth.AuthMethodOIDC}
	e.grant("padm", "*", "policy:admin")
	e.expect(http.StatusForbidden, http.MethodGet, runtimeEnvPath, "padm", nil)
	e.expect(http.StatusForbidden, http.MethodPut, runtimeEnvPath+"/adjutant-acp", "padm", map[string]any{"env": map[string]string{"MODE": "a"}})
	e.expect(http.StatusForbidden, http.MethodDelete, runtimeEnvPath+"/adjutant-acp", "padm", nil)
}

func TestREST_RuntimeEnvNeverRepeatsValues(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	for _, body := range []string{
		`{"env":{"MODE":"hunter22`, `{"env":{"MODE":["hunter22"]}}`, `{"hunter22":1}`, `["hunter22"]`, `{"env":{"hunter22!":"x"}}`,
		`{"env":{"MODE":"hunter22","API_KEY":"hunter22"}}`, `{"env":{"MODE":"hunter22\u0000"}}`, ``, `null`,
	} {
		r := httptest.NewRequest(http.MethodPut, runtimeEnvPath+"/adjutant-acp", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer root-tok")
		r.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		e.srv.Handler.ServeHTTP(rr, r)
		if rr.Code < 400 || rr.Code >= 500 || strings.Contains(rr.Body.String(), "hunter22") {
			t.Errorf("%s: %d %s", body, rr.Code, rr.Body)
		}
	}
	r := httptest.NewRequest(http.MethodGet, runtimeEnvPath, nil)
	r.Header.Set("Authorization", "Bearer root-tok")
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	if got := rr.Header().Get("Cache-Control"); got != "private, no-store" || strings.Contains(rr.Body.String(), "runtimes") {
		t.Errorf("list: Cache-Control %q, %s", got, rr.Body)
	}
}

// New accounts and the sign-in settings use the stored keepers at once.
func TestREST_KeeperSettingsLive(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		create := func(name, kind string) string {
			return e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": name, "kind": kind, "credential_ref": name}).Keeper
		}
		set := func(body map[string]any) {
			e.expect(http.StatusOK, http.MethodPut, keeperSettingsPath, "root-tok", body)
		}
		set(map[string]any{"default_keeper": "k1", "default_login_keeper": "k2"})
		if got := create("a1", domain.AccountKindOpenAIChatGPT); got != "k1" {
			t.Errorf("keeper = %q", got)
		}
		if got := create("a2", domain.AccountKindClaudeACP); got != "" {
			t.Errorf("the login keeper was filled in: %q", got)
		}
		set(map[string]any{"default_keeper": ""})
		if got := create("a3", domain.AccountKindOpenAIChatGPT); got != "" {
			t.Errorf("keeper after clearing = %q", got)
		}
		out := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-in-settings", "root-tok", nil))
		if !strings.Contains(out, `"default_keeper":""`) || !strings.Contains(out, `"default_login_keeper":"k2"`) {
			t.Errorf("sign-in settings = %s", out)
		}
	})
}

func TestMCPRuntimeEnvAndKeepers(t *testing.T) {
	env := setupTestEnv(t)
	env.deps.RuntimeEnv = replace.NewRuntimeEnvCatalog(env.deps.Store)

	set := makeSetRuntimeEnv(env.deps)
	if res := callTool(t, set, env.ctx, map[string]any{"runtime": "Adjutant-ACP", "env": map[string]any{"MODE": "a"}}); res.IsError {
		t.Fatalf("set: %s", resultText(t, res))
	}
	for _, args := range []map[string]any{
		{"runtime": "adjutant-acp"},
		{"runtime": "adjutant-acp", "env": map[string]any{"MODE": 22}},
		{"runtime": "adjutant-acp", "env": map[string]any{"API_KEY": "hunter22"}},
	} {
		if res := callTool(t, set, env.ctx, args); !res.IsError || strings.Contains(resultText(t, res), "hunter22") {
			t.Errorf("%v: %s", args, resultText(t, res))
		}
	}
	var list []mcpRuntimeEnv
	unmarshalResult(t, callTool(t, makeListRuntimeEnv(env.deps), env.ctx, nil), &list)
	if len(list) != 1 || list[0].Runtime != "adjutant-acp" || list[0].Env["MODE"] != "a" {
		t.Errorf("list = %+v", list)
	}
	if res := callTool(t, makeDeleteRuntimeEnv(env.deps), env.ctx, map[string]any{"runtime": "adjutant-acp"}); res.IsError {
		t.Errorf("delete: %s", resultText(t, res))
	}

	setKeepers := makeSetKeeperSettings(env.deps)
	if res := callTool(t, setKeepers, env.ctx, map[string]any{"default_keeper": "k1"}); !res.IsError {
		t.Error("agent:manage was enough for the keepers")
	}
	ctx := context.Background()
	must(t, env.deps.Store.SeedPermissions(ctx, []string{"policy:manage"}))
	perms := []domain.AgentPermission{{AgentID: env.agent.ID, PermissionID: "policy:manage"}}
	must(t, env.deps.Store.SetAgentPermissions(ctx, env.agent.ID, perms))
	if res := callTool(t, setKeepers, env.ctx, map[string]any{"default_keeper": "k1", "default_login_keeper": "k2"}); res.IsError {
		t.Fatalf("set keepers: %s", resultText(t, res))
	}
	if res := callTool(t, setKeepers, env.ctx, map[string]any{"default_keeper": "k3", "default_login_keeper": "two words"}); !res.IsError {
		t.Error("accepted a bad keeper")
	}
	callTool(t, setKeepers, env.ctx, map[string]any{"default_login_keeper": ""})
	var k mcpKeeperSettings
	unmarshalResult(t, callTool(t, makeGetKeeperSettings(env.deps), env.ctx, nil), &k)
	if k != (mcpKeeperSettings{DefaultKeeper: "k1"}) {
		t.Errorf("keepers = %+v", k)
	}
}
