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

func runDevices(t *testing.T, url string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newDevicesCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(append(args, "--url", url))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return out.String(), err
}

func TestDevicesGrants(t *testing.T) {
	type entry struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	stored := []entry{{"agent", "dev"}, {"team", "tm_1"}}
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.EscapedPath())
		switch r.Method {
		case http.MethodPut:
			var body struct {
				Grants []entry `json:"grants"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode: %v", err)
			}
			stored = body.Grants
		case http.MethodDelete:
			stored = nil
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"owner": "sub-kim", "kind": "android", "serial": "R58 M", "grants": stored})
	}))
	defer srv.Close()
	const path = "/v1/me/devices/android/R58%20M/grants"

	out, err := runDevices(t, srv.URL, "grants", "list", "android", "R58 M")
	if err != nil || out != "agent\tdev\nteam\ttm_1\n" || requests[0] != "GET "+path {
		t.Fatalf("list = %q, %v (%v)", out, err, requests)
	}

	out, err = runDevices(t, srv.URL, "grants", "add", "android", "R58 M", "--agent", "dev", "--agent", "qa", "--team", "mobile")
	if err != nil || out != "agent\tdev\nteam\ttm_1\nagent\tqa\nteam\tmobile\n" {
		t.Fatalf("add = %q, %v", out, err)
	}

	out, err = runDevices(t, srv.URL, "grants", "remove", "android", "R58 M", "--agent", "dev", "--team", "tm_1")
	if err != nil || out != "agent\tqa\nteam\tmobile\n" {
		t.Fatalf("remove = %q, %v", out, err)
	}

	n := len(requests)
	out, err = runDevices(t, srv.URL, "grants", "set", "android", "R58 M", "--json")
	if err != nil || !strings.Contains(out, `"grants": []`) || len(requests) != n+1 || requests[n] != "PUT "+path {
		t.Fatalf("set = %q, %v (%v)", out, err, requests[n:])
	}

	if _, err := runDevices(t, srv.URL, "grants", "add", "android", "R58 M"); err == nil {
		t.Error("add without flags succeeded")
	}

	out, err = runDevices(t, srv.URL, "grants", "clear", "android", "R58 M")
	if err != nil || !strings.Contains(out, "Cleared") || requests[len(requests)-1] != "DELETE "+path {
		t.Fatalf("clear = %q, %v", out, err)
	}
	out, err = runDevices(t, srv.URL, "grants", "list", "android", "R58 M")
	if err != nil || !strings.Contains(out, "No grants") {
		t.Fatalf("empty list = %q, %v", out, err)
	}
}
