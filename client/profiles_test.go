// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProfilesClient(t *testing.T) {
	var gotMethod, gotPath, gotQuery string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		gotBody = nil
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &gotBody)
		}
		switch r.URL.Path {
		case "/v1/agents/me/provisioning":
			_, _ = w.Write([]byte(`{"agent":{"id":"hive-dev","name":"hive-dev","team_id":"t"},"base_prompts":[],"roles":[],"memory":[],
				"profile":{"account":"claude-work","account_kind":"claude-acp","runtime":"adjutant-acp","harness":"claude-agent-acp",
				"provider":"anthropic","model":"claude-opus-5-5","credential_ref":"claude-work","settings":{"context_window":200000},
				"profile_revision":7,"restart_requested_revision":5,"allot_provider":"claude-max","allot_account":"work-fleet"}}`))
		case "/v1/agents/hive-dev/profile":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"agent_id":"hive-dev","team_id":"t","effective":{"account":"claude-work","account_kind":"claude-acp",
					"runtime":"adjutant-acp","harness":"claude-agent-acp","provider":"anthropic","model":"m","settings":{},
					"profile_revision":3,"restart_requested_revision":1,"allot_provider":"claude","allot_account":"claude-work"}}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	p, err := c.GetMyProvisioningFor(ctx, "hive", "wi_1")
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != "project=hive&work_item=wi_1" {
		t.Errorf("query = %q", gotQuery)
	}
	if p.Profile == nil || p.Profile.ProfileRevision != 7 || p.Profile.RestartRequestedRevision != 5 ||
		p.Profile.Harness != "claude-agent-acp" || p.Profile.Settings["context_window"] != float64(200000) ||
		p.Profile.AllotProvider != "claude-max" || p.Profile.AllotAccount != "work-fleet" {
		t.Errorf("profile = %+v", p.Profile)
	}
	ap, err := c.GetAgentProfile(ctx, "hive-dev")
	if err != nil {
		t.Fatal(err)
	}
	if ap.Effective == nil || ap.Effective.AllotProvider != "claude" || ap.Effective.AllotAccount != "claude-work" {
		t.Errorf("effective = %+v", ap.Effective)
	}

	if _, err := c.SetAgentProfile(ctx, "hive-dev", SetProfileRequest{Account: "claude-work", Model: "m", ApplyImmediately: true}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPut || gotPath != "/v1/agents/hive-dev/profile" || gotBody["apply_immediately"] != true {
		t.Errorf("set profile: %s %s %v", gotMethod, gotPath, gotBody)
	}
	if _, err := c.PutCatalogModels(ctx, "local", []DiscoveredModelInput{{
		ID: "kimi-k3", DefaultSettings: map[string]any{"max_output_tokens": 8192}, Features: []string{"vision"},
	}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(gotBody["models"]); gotPath != "/v1/catalog/accounts/local/models" ||
		string(got) != `[{"default_settings":{"max_output_tokens":8192},"features":["vision"],"id":"kimi-k3"}]` {
		t.Errorf("put models: %s %s", gotPath, got)
	}
	if _, err := c.PutCatalogModels(ctx, "local", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(gotBody["models"]); gotMethod != http.MethodPut || string(got) != "[]" || gotBody["complete"] == true {
		t.Errorf("empty partial report: %s %v", gotMethod, gotBody)
	}
	if _, err := c.DeleteTeamProfile(ctx, "tm-1", true); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodDelete || gotQuery != "apply_immediately=true" {
		t.Errorf("delete team profile: %s %s", gotMethod, gotQuery)
	}
	if _, err := c.GetAgentCard(ctx, "hive-dev"); err != nil || gotPath != "/v1/agents/by-identity/hive-dev/card" {
		t.Errorf("card: %s %v", gotPath, err)
	}
}

func TestCredentialsClient(t *testing.T) {
	var gotMethod, gotURI, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotMethod, gotURI, gotBody = r.Method, r.URL.RequestURI(), string(b)
		_, _ = w.Write([]byte(`{"source":"secret","credentials":[{"source":"secret","ref":"gemini-api-key","last_seen_at":"2026-12-15T05:00:00Z"}]}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	refs, err := c.ListCredentials(ctx, "")
	if err != nil || len(refs) != 1 || refs[0].Ref != "gemini-api-key" || refs[0].LastSeenAt.IsZero() || gotURI != "/v1/catalog/credentials" {
		t.Errorf("list = %+v, %v (%s)", refs, err, gotURI)
	}
	if _, err := c.ListCredentials(ctx, "secret"); err != nil || gotURI != "/v1/catalog/credentials?source=secret" {
		t.Errorf("filtered list: %s %v", gotURI, err)
	}
	inv, err := c.ReplaceCredentials(ctx, "secret", nil)
	if err != nil || inv.Source != "secret" || len(inv.Credentials) != 1 {
		t.Errorf("replace = %+v, %v", inv, err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(gotBody), &body); err != nil || gotMethod != http.MethodPut || body["source"] != "secret" || body["refs"] == nil {
		t.Errorf("nil refs must be sent as []: %s %s", gotMethod, gotBody)
	}
}

func TestSignInsClient(t *testing.T) {
	var gotURI string
	status, answer := http.StatusOK, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.Method + " " + r.URL.RequestURI()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")

	answer = `[{"account":"chatgpt","kind":"openai-chatgpt","credential_ref":"chatgpt","state":"connected","connected":true}]`
	kept, err := c.ListSignIns(context.Background())
	want := KeptSignIn{Account: "chatgpt", Kind: "openai-chatgpt", CredentialRef: "chatgpt", State: SignInStateConnected, Connected: true}
	if err != nil || len(kept) != 1 || kept[0] != want || gotURI != "GET /v1/catalog/sign-ins" {
		t.Errorf("list = %+v, %v (%s)", kept, err, gotURI)
	}
	answer = `{"default_keeper":"keeper","local_worker_team_id":"tm_1"}`
	if s, err := c.GetSignInSettings(context.Background()); err != nil || s.DefaultKeeper != "keeper" || s.LocalWorkerTeamID != "tm_1" || gotURI != "GET /v1/catalog/sign-in-settings" {
		t.Errorf("settings = %+v, %v (%s)", s, err, gotURI)
	}
	// A failure is never an empty list.
	status, answer = http.StatusInternalServerError, `{}`
	if kept, err := c.ListSignIns(context.Background()); err == nil {
		t.Errorf("list on 500 = %+v, want an error", kept)
	}
}

func TestCatalogNumericMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Models []map[string]any `json:"models"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Models) != 1 {
			t.Errorf("report: %v, %v", req, err)
			return
		}
		m := req.Models[0]
		if m["context_window"] != float64(272000) || m["max_context_window"] != float64(872000) || m["auto_compact_token_limit"] != float64(0) || m["effective_context_window_percent"] != float64(95) {
			t.Errorf("expected numeric JSON: %v", m)
		}
		_, _ = io.WriteString(w, `{"account":"acct","models":[{"id":"a","context_window":272000,"max_context_window":872000,"auto_compact_token_limit":null,"unavailable_since":"2026-01-01T12:00:00Z"},{"id":"b","context_window":500000}]}`)
	}))
	defer srv.Close()
	got, err := New(srv.URL, "tok").ReportCatalogModels(context.Background(), "acct", []DiscoveredModelInput{{ID: "a", ContextWindow: 272000, MaxContextWindow: new(int64(872000)), AutoCompactTokenLimit: new(int64(0)), EffectiveContextWindowPercent: new(int32(95))}}, true)
	if err != nil || got.Account != "acct" || len(got.Models) != 2 {
		t.Fatalf("response: %+v, %v", got, err)
	}
	a, b := got.Models[0], got.Models[1]
	if a.ContextWindow != 272000 || a.MaxContextWindow == nil || *a.MaxContextWindow != 872000 || a.AutoCompactTokenLimit != nil || a.UnavailableSince == nil || b.ContextWindow != 500000 || b.MaxContextWindow != nil {
		t.Fatalf("models: %+v", got.Models)
	}
}
