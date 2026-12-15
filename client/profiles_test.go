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
				"profile_revision":7,"restart_requested_revision":5}}`))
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
		p.Profile.Harness != "claude-agent-acp" || p.Profile.Settings["context_window"] != float64(200000) {
		t.Errorf("profile = %+v", p.Profile)
	}

	if _, err := c.SetAgentProfile(ctx, "hive-dev", SetProfileRequest{Account: "claude-work", Model: "m", ApplyImmediately: true}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPut || gotPath != "/v1/agents/hive-dev/profile" || gotBody["apply_immediately"] != true {
		t.Errorf("set profile: %s %s %v", gotMethod, gotPath, gotBody)
	}
	if _, err := c.PutCatalogModels(ctx, "local", []DiscoveredModelInput{{ID: "kimi-k3"}}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/catalog/accounts/local/models" || gotBody["models"] == nil {
		t.Errorf("put models: %s %v", gotPath, gotBody)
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
