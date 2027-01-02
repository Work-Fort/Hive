// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"reflect"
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
		{AccountKindGitHubCopilot, "adjutant-acp", "copilot", "github-copilot"},
		{AccountKindGrokACP, "adjutant-acp", "grok", "xai"},
		{AccountKindXAIAPI, "adjutant-native", "responses-loop", "xai"},
		{AccountKindAnthropicAPI, "adjutant-native", "anthropic-loop", "anthropic"},
		{AccountKindGoogleAPI, "adjutant-native", "openai-loop", "google"},
		{AccountKindOpenAICompatible, "adjutant-native", "openai-loop", "openai-compatible"},
		{AccountKindOpenAIChatGPT, "adjutant-native", "responses-loop", "openai-chatgpt"},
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

// An account that still names the legacy adjutant-openai runtime keeps it, and
// it remains interchangeable with the adjutant-native default.
func TestComputeProfile_LegacyOpenAIRuntimeOverride(t *testing.T) {
	acct := &ProviderAccount{Name: "a", Kind: AccountKindAnthropicAPI, CredentialRef: "a", Runtime: "adjutant-openai"}
	if err := ValidateProviderAccount(acct); err != nil {
		t.Fatalf("validate: %v", err)
	}
	r, err := ComputeProfile(&ProfileSpec{Account: "a", Model: "m"}, nil, acct, nil, nil)
	if err != nil || r == nil {
		t.Fatalf("r=%v err=%v", r, err)
	}
	if r.Runtime != "adjutant-openai" || r.Harness != "anthropic-loop" || r.Provider != "anthropic" {
		t.Errorf("got %s/%s/%s", r.Runtime, r.Harness, r.Provider)
	}
	if !RuntimesEquivalent(r.Runtime, KnownAccountKinds[AccountKindAnthropicAPI].Runtime) {
		t.Errorf("%s is not equivalent to the default %s", r.Runtime, KnownAccountKinds[AccountKindAnthropicAPI].Runtime)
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
		{Name: "mistral", Kind: "mistral-api", Runtime: "adjutant-openai", Harness: "openai-loop", Provider: "mistral"},
		{Name: "copilot", Kind: AccountKindGitHubCopilot},
		{Name: "copilot-pat", Kind: AccountKindGitHubCopilot, CredentialRef: "copilot-token"},
		{Name: "copilot-login", Kind: AccountKindGitHubCopilot, CredentialRef: "copilot-shared"},
		{Name: "claude-alt", Kind: AccountKindAnthropicAPI, CredentialRef: "k", Runtime: "r", Harness: "h", Provider: "p"},
		{Name: "chatgpt", Kind: AccountKindOpenAIChatGPT, CredentialRef: "chatgpt"},
		{Name: "grok", Kind: AccountKindGrokACP},
		{Name: "grok-login", Kind: AccountKindGrokACP, CredentialRef: "grok-shared", Keeper: "keeper"},
		{Name: "xai", Kind: AccountKindXAIAPI, CredentialRef: "xai-api-key"},
		{Name: "xai-kept", Kind: AccountKindXAIAPI, CredentialRef: "xai", Keeper: "keeper", Provider: "xai", Harness: "openai-loop"},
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
		{Name: "x", Kind: "mistral-api"},                                               // custom kind needs mapping
		{Name: "x", Kind: AccountKindXAIAPI},                                           // missing credential
		{Name: "x", Kind: AccountKindXAIAPI, CredentialRef: "k", BaseURL: "https://gateway.example.com/v1"},
		{Name: "x", Kind: AccountKindXAIAPI, CredentialRef: "k", BaseURL: "https://api.x.ai/v1"},
		{Name: "x", Kind: AccountKindXAIAPI, CredentialRef: "k", Provider: "openai-compatible"}, // its endpoint is not pinned
	}
	for i, a := range bad {
		if err := ValidateProviderAccount(a); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("bad[%d]: err = %v", i, err)
		}
	}
}

// The subscription and the API key are separate accounts: neither finds its
// credential where the other keeps it, with or without a keeper.
func TestGrokAndXAICredentialSources(t *testing.T) {
	for _, tc := range []struct{ kind, keeper, want string }{
		{AccountKindGrokACP, "", CredentialSourceAuthShare},
		{AccountKindGrokACP, "keeper", CredentialSourceAuthShare},
		{AccountKindXAIAPI, "", CredentialSourceSecret},
		{AccountKindXAIAPI, "keeper", CredentialSourceAuthShare},
	} {
		a := &ProviderAccount{Name: "a", Kind: tc.kind, CredentialRef: "a", Keeper: tc.keeper}
		if got := a.CredentialSource(); got != tc.want {
			t.Errorf("%s keeper %q: source = %q, want %q", tc.kind, tc.keeper, got, tc.want)
		}
	}
	if !KindSignInStartedByUser(AccountKindGrokACP) || KindSignInStartedByUser(AccountKindXAIAPI) {
		t.Error("only grok-acp signs in with its own program")
	}
}

func TestComputeProfile_XAIReasoningEffort(t *testing.T) {
	acct := &ProviderAccount{Name: "xai", Kind: AccountKindXAIAPI, CredentialRef: "xai"}
	presets := []*ModelPreset{{Name: "grok", ProviderPattern: "xai", ModelPattern: "grok-*", Settings: map[string]any{"reasoning_effort": "high"}}}
	for _, effort := range []string{"", "low", "medium", "high", "max"} {
		spec, want := &ProfileSpec{Account: "xai", Model: "grok-5-beta"}, "high"
		if effort != "" {
			spec.Settings, want = map[string]any{"reasoning_effort": effort}, effort
		}
		r, err := ComputeProfile(spec, nil, acct, presets, nil)
		if err != nil || r.Settings["reasoning_effort"] != want || r.BaseURL != "" {
			t.Errorf("%q: profile = %+v, err = %v", effort, r, err)
		}
	}
}

func TestValidateSettings(t *testing.T) {
	good := map[string]any{"context_window": 200000.0, "temperature": 0.7, "top_p": 1, "echo_reasoning_content": true,
		"extra_body": map[string]any{"chat_template_kwargs": map[string]any{"thinking": true}}, "custom_knob": "x",
		"max_output_tokens": 8192.0, "compact_threshold": 1, "reasoning_effort": "some-new-level", "compact_reasoning_effort": strings.Repeat("a", 32)}
	if err := ValidateSettings(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]any{
		{"context_window": 1.5},
		{"context_window": -1},
		{"max_output_tokens": 0},
		{"max_output_tokens": -1},
		{"max_output_tokens": 1.5},
		{"max_output_tokens": "8192"},
		{"compact_threshold": 0},
		{"compact_threshold": -0.1},
		{"compact_threshold": 1.01},
		{"compact_threshold": "0.5"},
		{"reasoning_effort": ""},
		{"reasoning_effort": 1},
		{"reasoning_effort": "High"},
		{"compact_reasoning_effort": strings.Repeat("a", 33)},
		{"extra_body": "x"},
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

func TestValidateSettings_NullClears(t *testing.T) {
	if err := ValidateSettings(map[string]any{"max_output_tokens": nil, "compact_threshold": nil, "extra_body": nil}); err != nil {
		t.Fatal(err)
	}
}

func TestComputeProfile_DiscoveredDefaults(t *testing.T) {
	acct := &ProviderAccount{Name: "local", Kind: AccountKindOpenAICompatible, BaseURL: "http://127.0.0.1:8080/v1"}
	discovered := &DiscoveredModel{ModelID: "m", ContextWindow: 1000, DefaultSettings: map[string]any{
		"max_output_tokens": 100, "temperature": 1.0, "top_p": 0.9, "compact_threshold": 0.5,
		"extra_body": map[string]any{"top_k": 1, "min_p": 2, "seed": 3, "drop": 4},
	}}
	presets := []*ModelPreset{{Name: "p", ModelPattern: "*", Settings: map[string]any{
		"temperature": 0.8, "top_p": 0.8, "compact_threshold": 0.6, "extra_body": map[string]any{"top_k": 10, "min_p": 20}}}}
	team := &ProfileSpec{Account: "local", Model: "m", Settings: map[string]any{
		"top_p": 0.7, "compact_threshold": 0.7, "extra_body": map[string]any{"top_k": 100, "drop": nil}}}
	agent := &ProfileSpec{Settings: map[string]any{"compact_threshold": 0.8, "extra_body": map[string]any{"own": 5}}}

	check := func(agent *ProfileSpec, want map[string]any) {
		t.Helper()
		r, err := ComputeProfile(agent, team, acct, presets, discovered)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r.Settings, want) {
			t.Errorf("settings = %v, want %v", r.Settings, want)
		}
	}
	check(agent, map[string]any{
		"context_window": int64(1000), "max_output_tokens": 100, "temperature": 0.8, "top_p": 0.7, "compact_threshold": 0.8,
		"extra_body": map[string]any{"top_k": 100, "min_p": 20, "seed": 3, "own": 5},
	})
	check(&ProfileSpec{Settings: map[string]any{"max_output_tokens": nil, "extra_body": nil}}, map[string]any{
		"context_window": int64(1000), "temperature": 0.8, "top_p": 0.7, "compact_threshold": 0.7,
	})
	// Merging must not write back into the source layers.
	if eb := discovered.DefaultSettings["extra_body"].(map[string]any); len(eb) != 4 || eb["top_k"] != 1 {
		t.Errorf("discovered defaults mutated: %v", eb)
	}
}

func TestValidateDiscoveredModel(t *testing.T) {
	ok := DiscoveredModel{ModelID: "m", DefaultSettings: map[string]any{"max_output_tokens": 1},
		Features: append(slices.Repeat([]string{"vision"}, MaxModelFeatures-1), strings.Repeat("a", 64))}
	if err := ValidateDiscoveredModel(&ok); err != nil {
		t.Fatal(err)
	}
	for i, bad := range []DiscoveredModel{
		{ModelID: "has space"},
		{ModelID: "m", ContextWindow: -1},
		{ModelID: "m", DefaultSettings: map[string]any{"max_output_tokens": 0}},
		{ModelID: "m", DefaultSettings: map[string]any{"context_window": 1000}},
		{ModelID: "m", DefaultSettings: map[string]any{"extra_body": map[string]any{"tools": 1}}},
		{ModelID: "m", Features: []string{""}},
		{ModelID: "m", Features: []string{"Not A Slug"}},
		{ModelID: "m", Features: []string{strings.Repeat("a", 65)}},
		{ModelID: "m", Features: slices.Repeat([]string{"a"}, MaxModelFeatures+1)},
	} {
		if err := ValidateDiscoveredModel(&bad); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("bad[%d]: err = %v", i, err)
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

func TestComputeProfile_DropsUnsupportedSettings(t *testing.T) {
	all := func() map[string]any {
		return map[string]any{"temperature": 0.5, "top_p": 0.9, "max_output_tokens": 100, "echo_reasoning_content": true,
			"extra_body": map[string]any{"top_k": 1}}
	}
	with := func(k string, v any) map[string]any {
		s := all()
		s[k] = v
		return s
	}
	discovered := &DiscoveredModel{ModelID: "m", ContextWindow: 1000, DefaultSettings: all()}
	presets := []*ModelPreset{{Name: "any", Settings: with("reasoning_effort", "low")}}
	team := &ProfileSpec{Account: "a", Model: "m", Settings: with("compact_threshold", 0.5)}
	agent := &ProfileSpec{Settings: with("reasoning_effort", "high")}

	acct := &ProviderAccount{Name: "a", Kind: AccountKindOpenAIChatGPT, CredentialRef: "a"}
	r, err := ComputeProfile(agent, team, acct, presets, discovered)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"context_window": int64(1000), "compact_threshold": 0.5, "reasoning_effort": "high"}
	if !reflect.DeepEqual(r.Settings, want) {
		t.Errorf("settings = %v, want %v", r.Settings, want)
	}

	// Other kinds keep them.
	acct.Kind = AccountKindAnthropicAPI
	if r, err = ComputeProfile(agent, team, acct, presets, discovered); err != nil || len(r.Settings) != len(want)+len(all()) {
		t.Errorf("settings = %v, err = %v", r.Settings, err)
	}
}

func TestComputeProfile_AllotSlugs(t *testing.T) {
	spec := &ProfileSpec{Account: "claude-work", Model: "m"}
	acct := &ProviderAccount{Name: "claude-work", Kind: AccountKindClaudeACP, CredentialRef: "claude-work"}
	r, err := ComputeProfile(spec, nil, acct, nil, nil)
	if err != nil || r == nil {
		t.Fatalf("r=%v err=%v", r, err)
	}
	if r.AllotProvider != "claude" || r.AllotAccount != "claude-work" {
		t.Errorf("defaults = %q / %q", r.AllotProvider, r.AllotAccount)
	}
	base := r.Hash()

	acct.AllotAccount = "work-fleet"
	r2, _ := ComputeProfile(spec, nil, acct, nil, nil)
	if r2.AllotAccount != "work-fleet" || r2.AllotProvider != "claude" {
		t.Errorf("account override = %q / %q", r2.AllotProvider, r2.AllotAccount)
	}
	if r2.Hash() == base {
		t.Error("allot_account change must change the hash")
	}

	acct.AllotAccount = ""
	acct.AllotProvider = "claude-max"
	r3, _ := ComputeProfile(spec, nil, acct, nil, nil)
	if r3.AllotProvider != "claude-max" || r3.AllotAccount != "claude-work" {
		t.Errorf("provider override = %q / %q", r3.AllotProvider, r3.AllotAccount)
	}
	if h := r3.Hash(); h == base || h == r2.Hash() {
		t.Error("allot_provider change must change the hash")
	}
}
