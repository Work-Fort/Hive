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

func TestTeamsOrgMemory(t *testing.T) {
	var sent map[string]any
	stored := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			sent = nil
			_ = json.NewDecoder(r.Body).Decode(&sent)
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = io.WriteString(w, `{"ID":"tm_1","Name":"testers"`+stored+`}`)
	}))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newTeamsCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append(args, "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		return out.String(), err
	}
	restrict := [][]string{{"create", "testers", "--org-memory", "none"}, {"update", "tm_1", "--org-memory", "none"}}

	stored = `,"org_memory":"none"`
	for _, args := range restrict {
		out, err := run(args...)
		if err != nil || !strings.Contains(out, "org memory none") || sent["org_memory"] != "none" {
			t.Errorf("%v = %q, %v; sent %v", args, out, err, sent)
		}
	}
	// An older Hive answers with success and without the setting.
	for _, stored = range []string{"", `,"org_memory":"full"`} {
		for _, args := range restrict {
			if out, err := run(args...); err == nil || !strings.Contains(err.Error(), "still get organization memory") {
				t.Errorf("%v with %q = %q, %v", args, stored, out, err)
			}
		}
	}
	if _, err := run("create", "dev"); err != nil {
		t.Error(err)
	}
	if _, ok := sent["org_memory"]; ok {
		t.Errorf("create without the flag sent %v", sent)
	}
	if _, err := run("update", "tm_1", "--org-memory", "full"); err != nil || sent["org_memory"] != "full" {
		t.Errorf("back to full: %v; sent %v", err, sent)
	}
}
