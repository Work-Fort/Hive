// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestComputeProfile_KindMapping(t *testing.T) {
	cases := []struct {
		kind, runtime, harness, provider string
	}{
		{AccountKindClaudeACP, "adjutant-acp", "claude-agent-acp", "anthropic"},
		{AccountKindAgyACP, "adjutant-acp", "agy", "google"},
		{AccountKindAnthropicAPI, "adjutant-openai", "anthropic-loop", "anthropic"},
		{AccountKindGoogleAPI, "adjutant-openai", "openai-loop", "google"},
		{AccountKindOpenAICompatible, "adjutant-openai", "openai-loop", "openai-compatible"},
	}
	for _, c := range cases {
		acct := &ProviderAccount{Name: "a", Kind: c.kind, CredentialRef: "a"}
		r, err := ComputeProfile(&ProfileSpec{Account: "a", Model: "m"}, nil, acct, nil, nil)
		if err != nil || r == nil {
			t.Fatalf("%s: r=%v err=%v", c.kind, r, err)
		}
		if r.Runtime != c.runtime || r.Harness != c.harness || r.Provider != c.provider || r.AccountKind != c.kind {
			t.Errorf("%s: got %s/%s/%s", c.kind, r.Runtime, r.Harness, r.Provider)
		}
	}
}

func TestComputeProfile_LayersAndPresets(t *testing.T) {
	acct := &ProviderAccount{Name: "local", Kind: AccountKindOpenAICompatible, BaseURL: "http://10.0.0.5:8080/v1"}
	presets := []*ModelPreset{
		{Name: "kimi", ProviderPattern: "openai-compatible", ModelPattern: "*kimi*", Priority: 10,
			Settings: map[string]any{"echo_reasoning_content": true, "temperature": 0.6}},
		{Name: "deepseek", ProviderPattern: "openai-compatible", ModelPattern: "deepseek*", Priority: 10,
			Settings: map[string]any{"echo_reasoning_content": false}},
		{Name: "catchall", ModelPattern: "*", Priority: 1000, Settings: map[string]any{"top_p": 1}},
	}
	team := &ProfileSpec{Account: "local", Model: "deepseek-v4", Settings: map[string]any{"extra_body": map[string]any{"a": 1, "b": 2}}}
	agent := &ProfileSpec{Model: "moonshot/kimi-k3", Settings: map[string]any{"temperature": 0.2, "extra_body": map[string]any{"b": nil, "c": 3}}}

	r, err := ComputeProfile(agent, team, acct, presets, &DiscoveredModel{ModelID: "moonshot/kimi-k3", ContextWindow: 256000})
	if err != nil || r == nil {
		t.Fatalf("r=%v err=%v", r, err)
	}
	if r.Model != "moonshot/kimi-k3" || r.Preset != "kimi" || r.BaseURL != acct.BaseURL {
		t.Fatalf("got %+v", r)
	}
	if r.Settings["echo_reasoning_content"] != true || r.Settings["temperature"] != 0.2 || r.Settings["context_window"] != int64(256000) {
		t.Errorf("settings = %v", r.Settings)
	}
	eb := r.Settings["extra_body"].(map[string]any)
	if eb["a"] != 1 || eb["c"] != 3 || eb["b"] != nil {
		t.Errorf("extra_body = %v", eb)
	}

	r2, _ := ComputeProfile(nil, team, acct, presets, nil)
	if r2.Preset != "deepseek" || r2.Settings["echo_reasoning_content"] != false {
		t.Errorf("deepseek: %+v", r2)
	}
	if r.Hash() == r2.Hash() || r.Hash() == "" {
		t.Error("hash should differ and be non-empty")
	}

	// Explicit preset overrides auto-match; unknown explicit preset errors.
	r3, _ := ComputeProfile(&ProfileSpec{Preset: "catchall"}, team, acct, presets, nil)
	if r3.Preset != "catchall" {
		t.Errorf("explicit preset: %s", r3.Preset)
	}
	if _, err := ComputeProfile(&ProfileSpec{Preset: "nope"}, team, acct, presets, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown preset err = %v", err)
	}

	// No account/model -> nil.
	if r, _ := ComputeProfile(&ProfileSpec{Model: "x"}, nil, nil, nil, nil); r != nil {
		t.Error("expected nil profile")
	}
}

func TestValidateProviderAccount(t *testing.T) {
	ok := []*ProviderAccount{
		{Name: "claude-work", Kind: AccountKindClaudeACP, CredentialRef: "claude-work"},
		{Name: "agy", Kind: AccountKindAgyACP},
		{Name: "local", Kind: AccountKindOpenAICompatible, BaseURL: "http://127.0.0.1:11434/v1"},
		{Name: "gemini-alt1", Kind: AccountKindGoogleAPI, CredentialRef: "gemini-api-key-alt1", BaseURL: "https://example.com"},
		{Name: "copilot", Kind: "github-copilot", Runtime: "adjutant-openai", Harness: "openai-loop", Provider: "github"},
	}
	for _, a := range ok {
		if err := ValidateProviderAccount(a); err != nil {
			t.Errorf("%s: %v", a.Name, err)
		}
	}
	bad := []*ProviderAccount{
		{Name: "Bad", Kind: AccountKindAgyACP},
		{Name: "c", Kind: AccountKindClaudeACP},                                        // missing credential
		{Name: "c", Kind: AccountKindClaudeACP, CredentialRef: "sk-ant-ABC"},           // uppercase
		{Name: "l", Kind: AccountKindOpenAICompatible},                                 // missing base_url
		{Name: "l", Kind: AccountKindOpenAICompatible, BaseURL: "ftp://x"},             // scheme
		{Name: "l", Kind: AccountKindOpenAICompatible, BaseURL: "https://u:p@host/v1"}, // creds in URL
		{Name: "x", Kind: "github-copilot"},                                            // custom kind needs mapping
	}
	for i, a := range bad {
		if err := ValidateProviderAccount(a); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("bad[%d]: err = %v", i, err)
		}
	}
}

func TestValidateSettings(t *testing.T) {
	good := map[string]any{"context_window": 200000.0, "temperature": 0.7, "top_p": 1, "echo_reasoning_content": true,
		"extra_body": map[string]any{"chat_template_kwargs": map[string]any{"thinking": true}}, "custom_knob": "x"}
	if err := ValidateSettings(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]any{
		{"context_window": 1.5},
		{"context_window": -1},
		{"temperature": "hot"},
		{"top_p": 2},
		{"echo_reasoning_content": "yes"},
		{"extra_body": []any{}},
		{"extra_body": map[string]any{"model": "x"}},
		{"extra_body": map[string]any{"messages": []any{}}},
		{"extra_body": map[string]any{"tools": []any{}}},
	} {
		if err := ValidateSettings(bad); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	raw, err := EncodeSettings(map[string]any{"context_window": 200000, "temperature": 0.5})
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m["context_window"] != int64(200000) || m["temperature"] != 0.5 {
		t.Errorf("round trip = %v", m)
	}
}

func TestNormalizeCredentialRefs(t *testing.T) {
	got, err := NormalizeCredentialRefs([]string{"b", "a.b_c-1", "b"})
	if err != nil || strings.Join(got, ",") != "a.b_c-1,b" {
		t.Fatalf("normalize = %v, %v", got, err)
	}
	if got, err := NormalizeCredentialRefs(nil); err != nil || len(got) != 0 {
		t.Fatalf("nil refs = %v, %v", got, err)
	}
	for _, bad := range []string{"", "sk-ant-RAWKEY", "../x", "a/b", ".hidden", "a b", "a\n", strings.Repeat("a", 129)} {
		_, err := NormalizeCredentialRefs([]string{"ok", bad})
		if !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("%q: err = %v", bad, err)
		} else if len(bad) > 5 && strings.Contains(err.Error(), bad) {
			t.Errorf("error echoes the rejected value: %v", err)
		}
	}
	full := slices.Repeat([]string{"a"}, MaxCredentialRefsPerSource)
	if _, err := NormalizeCredentialRefs(full); err != nil {
		t.Errorf("at cap: %v", err)
	}
	if _, err := NormalizeCredentialRefs(append(full, "a")); !errors.Is(err, ErrInvalidProfile) {
		t.Errorf("over cap: err = %v", err)
	}
}

func TestValidateCredentialSource(t *testing.T) {
	for source, ok := range map[string]bool{"secret": true, "auth_share": true, "": false, "vault": false, "Secret": false} {
		if err := ValidateCredentialSource(source); (err == nil) != ok || (!ok && !errors.Is(err, ErrInvalidProfile)) {
			t.Errorf("%q: err = %v", source, err)
		}
	}
}
