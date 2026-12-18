// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runAgents(t *testing.T, url string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newAgentsCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(append(args, "--url", url))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return out.String(), err
}

func TestAgentsRecoverAndVerifiedState(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
		switch r.URL.Path {
		case "/v1/agents/dev/recover":
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"action":"queued","revert_image":true,"target_image":"img:v1","replacement":{"id":"rp_1","state":"pending","source":"recovery"}}`)
		default:
			_, _ = io.WriteString(w, `{"agent_id":"dev","verified_image":"img:v1","last_managed_image":"img:v1","verified_source":"external","verified_profile_saved":true}`)
		}
	}))
	defer srv.Close()

	out, err := runAgents(t, srv.URL, "recover", "dev")
	if err != nil || !strings.Contains(out, "queued") || !strings.Contains(out, "target_image=img:v1") || !strings.Contains(out, "rp_1") {
		t.Errorf("recover = %q, %v", out, err)
	}
	out, err = runAgents(t, srv.URL, "verified-state", "dev")
	if err != nil || !strings.Contains(out, "image=img:v1") || !strings.Contains(out, "own_profile=none") {
		t.Errorf("verified-state = %q, %v", out, err)
	}
	if _, err := runAgents(t, srv.URL, "verified-state", "dev", "--set-image", "img:v1", "--source", "rollout-adjutant"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "verified-state", "dev", "--set-current"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "verified-state", "dev", "--set-current", "--set-image", "x"); err == nil {
		t.Error("conflicting flags accepted")
	}
	want := []string{
		"POST /v1/agents/dev/recover",
		"GET /v1/agents/dev/verified-state",
		`PUT /v1/agents/dev/verified-state {"image":"img:v1","source":"rollout-adjutant"}`,
		"PUT /v1/agents/dev/verified-state {}",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %q", got)
	}
	var js map[string]any
	out, _ = runAgents(t, srv.URL, "recover", "dev", "--json")
	if json.Unmarshal([]byte(out), &js) != nil || js["action"] != "queued" {
		t.Errorf("json = %q", out)
	}
}
