// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestProfiles_CatalogProfileAndProvisioning(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	tok := h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"})

	team, err := c.CreateTeam(ctx(), "workfort")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAgent(ctx(), "hive-lead", "hive-lead", team.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAgentWithInput(ctx(), client.CreateAgentInput{ID: "hive-dev", Name: "hive-dev", TeamID: team.ID, LeadID: "hive-lead"}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.CreateProviderAccount(ctx(), client.CreateProviderAccountRequest{
		Name: "claude-work", Kind: "claude-acp", CredentialRef: "claude-work",
	}); err != nil {
		t.Fatal(err)
	}
	if out, err := runHiveAs(t, h, tok, "catalog", "accounts", "create", "local", "--kind", "openai-compatible",
		"--base-url", "http://127.0.0.1:8000/v1"); err != nil {
		t.Fatalf("catalog accounts create: %v\n%s", err, out)
	}
	if _, err := c.CreateModelPreset(ctx(), client.CreateModelPresetRequest{
		Name: "kimi", ProviderPattern: "openai-compatible", ModelPattern: "*kimi*",
		Settings: map[string]any{"echo_reasoning_content": true},
	}); err != nil {
		t.Fatal(err)
	}
	cat, err := c.PutCatalogModels(ctx(), "local", []client.DiscoveredModelInput{{ID: "moonshot/kimi-k3", ContextWindow: 262144, MaxContextWindow: new(int64(872000)), AutoCompactTokenLimit: new(int64(300000)), EffectiveContextWindowPercent: new(int32(95))}})
	if err != nil || cat.Added != 1 || cat.Models[0].Preset != "kimi" ||
		cat.Models[0].MaxContextWindow == nil || *cat.Models[0].MaxContextWindow != 872000 ||
		cat.Models[0].AutoCompactTokenLimit == nil || *cat.Models[0].AutoCompactTokenLimit != 300000 ||
		cat.Models[0].EffectiveContextWindowPercent == nil || *cat.Models[0].EffectiveContextWindowPercent != 95 {
		t.Fatalf("put catalog = %+v, %v", cat, err)
	}

	out, err := runHiveAs(t, h, tok, "catalog", "models", "add", "local", "moonshot/kimi-k3", "--context-window", "262144",
		"--default-settings", `{"max_output_tokens":8192}`, "--features", "vision,tools", "--json")
	if err != nil {
		t.Fatalf("catalog models add: %v\n%s", err, out)
	}
	var added client.CatalogModels
	if err := json.Unmarshal([]byte(out), &added); err != nil || len(added.Models) != 1 || len(added.Models[0].Features) != 2 ||
		added.Models[0].DefaultSettings["max_output_tokens"] != float64(8192) {
		t.Fatalf("catalog models add = %+v (%v): %s", added, err, out)
	}

	out, err = runHiveAs(t, h, tok, "profile", "set", "hive-dev", "--account", "local", "--model", "moonshot/kimi-k3",
		"--settings", `{"temperature":0.6}`, "--apply-now", "--json")
	if err != nil {
		t.Fatalf("profile set: %v\n%s", err, out)
	}
	var ap client.AgentProfile
	if err := json.Unmarshal([]byte(out), &ap); err != nil || ap.Effective == nil || ap.Effective.ProfileRevision != 1 ||
		ap.Effective.RestartRequestedRevision != 1 || ap.Effective.Preset != "kimi" {
		t.Fatalf("profile set = %+v (%v): %s", ap, err, out)
	}

	prov, err := c.GetAgentProvisioning(ctx(), "hive-dev")
	if err != nil {
		t.Fatal(err)
	}
	p := prov.Profile
	if p == nil || p.Runtime != "adjutant-native" || p.Harness != "openai-loop" || p.Provider != "openai-compatible" ||
		p.BaseURL != "http://127.0.0.1:8000/v1" || p.CredentialRef != "" || p.Settings["echo_reasoning_content"] != true ||
		p.ModelContext.GetContextWindow() != 262144 || p.ModelContext.MaxContextWindow != nil ||
		p.Settings["context_window"] != float64(262144) || p.Settings["max_output_tokens"] != float64(8192) || p.ProfileRevision != 1 || p.RestartRequestedRevision != 1 {
		t.Fatalf("provisioning profile = %+v", p)
	}
	if lead, err := c.GetAgentProvisioning(ctx(), "hive-lead"); err != nil || lead.Profile != nil {
		t.Fatalf("lead without profile = %+v, %v", lead.Profile, err)
	}

	card, err := c.GetAgentCard(ctx(), "hive-dev")
	if err != nil || card.Profile == nil || card.Profile.Model != "moonshot/kimi-k3" {
		t.Fatalf("card = %+v, %v", card, err)
	}
	out, err = runHiveAs(t, h, tok, "profile", "card", "hive-dev")
	if err != nil || strings.Contains(out, "base_url") || strings.Contains(out, "credential_ref") {
		t.Fatalf("profile card: %v\n%s", err, out)
	}

	if err := c.DeleteProviderAccount(ctx(), "local"); err == nil {
		t.Fatal("deleting a referenced account must fail")
	}
}

func TestCatalogCredentials_CLI(t *testing.T) {
	h := newHarness(t)
	tok := h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"})
	run := func(args ...string) string {
		t.Helper()
		out, err := runHiveAs(t, h, tok, append([]string{"catalog", "credentials"}, args...)...)
		if err != nil {
			t.Fatalf("catalog credentials %v: %v\n%s", args, err, out)
		}
		return out
	}

	run("sync", "--source", "secret", "gemini-api-key", "openai")
	run("sync", "--source", "auth_share", "claude-work")
	if out := run("list"); !strings.Contains(out, "gemini-api-key") || !strings.Contains(out, "claude-work") {
		t.Fatalf("list = %s", out)
	}
	if out := run("list", "--source", "auth_share"); strings.Contains(out, "openai") {
		t.Fatalf("filtered list = %s", out)
	}
	// No refs clears the source only.
	run("sync", "--source", "secret")
	refs, err := h.Client.ListCredentials(ctx(), "")
	if err != nil || len(refs) != 1 || refs[0].Ref != "claude-work" {
		t.Fatalf("after clear = %+v, %v", refs, err)
	}
	if out, err := runHiveAs(t, h, tok, "catalog", "credentials", "sync", "openai"); err == nil {
		t.Fatalf("sync without --source must fail: %s", out)
	}
}

func TestRuntimeEnvFlag(t *testing.T) {
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{"--runtime-env", `{"Adjutant-ACP":{"LOG_LEVEL":"info"}}`}})
	list, err := h.Client.ListRuntimeEnv(ctx())
	if err != nil || len(list.GetRuntimes()) != 1 || list.GetRuntimes()[0].GetRuntime() != "adjutant-acp" || list.GetRuntimes()[0].GetEnv()["LOG_LEVEL"] != "info" {
		t.Fatalf("imported = %v, %v", list, err)
	}
	if err := h.Client.DeleteRuntimeEnv(ctx(), "adjutant-acp"); err != nil {
		t.Fatal(err)
	}
	if list, err := h.Client.ListRuntimeEnv(ctx()); err != nil || len(list.GetRuntimes()) != 0 {
		t.Fatalf("after delete = %v, %v", list, err)
	}
}

func TestDefaultKeeper(t *testing.T) {
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{"--default-keeper", "e2e-keeper"}})
	a, err := h.Client.CreateProviderAccount(ctx(), client.CreateProviderAccountRequest{Name: "chatgpt", Kind: "openai-chatgpt"})
	if err != nil || a.CredentialRef != "chatgpt" || a.Keeper != "e2e-keeper" {
		t.Fatalf("create = %+v, %v", a, err)
	}
	keeper := client.New(fmt.Sprintf("http://127.0.0.1:%d", h.port), h.SignJWT("11111111-1111-1111-1111-111111111111", "e2e-keeper", "Keeper", nil))
	kept, err := keeper.ListSignIns(ctx())
	if err != nil || len(kept) != 1 || kept[0].Account != "chatgpt" || kept[0].CredentialRef != "chatgpt" {
		t.Fatalf("keeper's list = %+v, %v", kept, err)
	}
	if kept, err := h.Client.ListSignIns(ctx()); err != nil || len(kept) != 0 {
		t.Fatalf("admin's list = %+v, %v", kept, err)
	}
}
