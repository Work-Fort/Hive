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

func TestResolveCandidatesClient(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"agent_id":"agt_1","canonical_model":"claude-opus-5-5","strategy":"drain_soonest_reset","avoid_cold_start":true,
			"candidates":[{"id":"claude-work:claude-opus-5-5","tier":"subscription","credential_source":"auth_share",
			"allot":{"provider":"claude","account":"work","group":""},
			"profile":{"account":"claude-work","account_kind":"claude-acp","runtime":"adjutant-acp","harness":"claude-agent-acp",
			"provider":"anthropic","model":"claude-opus-5-5","base_url":"","credential_ref":"claude-work","settings":{}}}]}`))
	}))
	defer srv.Close()
	res, err := New(srv.URL, "tok").ResolveCandidates(context.Background(), ResolveCandidatesRequest{Agent: "flow-dev", Model: "claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/profiles/resolve-candidates" || gotBody["agent"] != "flow-dev" || gotBody["model"] != "claude-opus-5-5" {
		t.Errorf("request = %s %s %v", gotMethod, gotPath, gotBody)
	}
	if res.AvoidColdStart == nil || !*res.AvoidColdStart || len(res.Candidates) != 1 ||
		res.Candidates[0].Allot != (CandidateAllot{Provider: "claude", Account: "work"}) || res.Candidates[0].Profile.CredentialRef != "claude-work" {
		t.Errorf("result = %+v", res)
	}

	// Routing policy fields are flattened into the profile request body.
	no := false
	b, _ := json.Marshal(SetProfileRequest{Account: "a", Model: "m", RoutingPolicy: RoutingPolicy{CanonicalModel: "opus", AllowOverflow: &no}})
	if string(b) != `{"account":"a","model":"m","canonical_model":"opus","allow_overflow":false}` {
		t.Errorf("set profile body = %s", b)
	}
}
