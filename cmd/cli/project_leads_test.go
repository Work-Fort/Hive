// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestProjectLeadsCommands(t *testing.T) {
	const (
		getByName = "GET /v1/projects/sharkfin/leads "
		getName   = "GET /v1/projects/prj_1 "
		put       = "PUT /v1/projects/prj_1/leads "
	)
	for _, tc := range []struct {
		name      string
		args      []string
		forbidden bool // the caller may not read the project itself
		requests  []string
		out       string
		wantErr   string
		conflict  bool
	}{
		{name: "get", args: []string{"get", "sharkfin"}, requests: []string{getByName, getName},
			out: "prj_1\tsharkfin\trevision=3\tleads=a,b\n"},
		{name: "list alias", args: []string{"list", "sharkfin"}, requests: []string{getByName, getName},
			out: "prj_1\tsharkfin\trevision=3\tleads=a,b\n"},
		{name: "get without project access", args: []string{"get", "sharkfin"}, forbidden: true, requests: []string{getByName, getName},
			out: "prj_1\t-\trevision=3\tleads=a,b\n"},
		{name: "get json", args: []string{"get", "sharkfin", "--json"}, requests: []string{getByName},
			out: `{"project_id":"prj_1","lead_agent_ids":["a","b"],"revision":"3"}`},
		{name: "set reads ID and revision", args: []string{"set", "sharkfin", "c", "d"},
			requests: []string{getByName, put + `{"lead_agent_ids":["c","d"],"expected_revision":"3"}`, getName},
			out:      "prj_1\tsharkfin\trevision=4\tleads=c,d\n"},
		{name: "set by ID with revision", args: []string{"set", "prj_1", "c", "--revision", "3", "--json"},
			requests: []string{put + `{"lead_agent_ids":["c"],"expected_revision":"3"}`},
			out:      `{"project_id":"prj_1","lead_agent_ids":["c"],"revision":"4"}`},
		{name: "stale revision is not replaced", args: []string{"set", "sharkfin", "c", "--revision", "2"},
			requests: []string{getByName, put + `{"lead_agent_ids":["c"],"expected_revision":"2"}`},
			wantErr:  "stale revision", conflict: true},
		{name: "clear", args: []string{"set", "sharkfin", "--clear"},
			requests: []string{getByName, put + `{"expected_revision":"3","clear_all":true}`, getName},
			out:      "prj_1\tsharkfin\trevision=4\tleads=-\n"},
		{name: "no agents without clear", args: []string{"set", "sharkfin"}, wantErr: "--clear"},
		{name: "agents and clear", args: []string{"set", "sharkfin", "c", "--clear"}, wantErr: "not both"},
		{name: "zero revision", args: []string{"set", "sharkfin", "c", "--revision", "0"}, wantErr: "--revision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				requests = append(requests, r.Method+" "+r.URL.Path+" "+string(b))
				switch {
				case r.Method == http.MethodPut:
					var body map[string]any
					_ = json.Unmarshal(b, &body)
					if body["expected_revision"] != "3" {
						w.WriteHeader(http.StatusConflict)
						_, _ = io.WriteString(w, `{"status":409,"detail":"stale revision"}`)
						return
					}
					answer := map[string]any{"project_id": "prj_1", "revision": "4"}
					if ids, ok := body["lead_agent_ids"]; ok {
						answer["lead_agent_ids"] = ids
					}
					_ = json.NewEncoder(w).Encode(answer)
				case strings.HasSuffix(r.URL.Path, "/leads"):
					_, _ = io.WriteString(w, `{"project_id":"prj_1","lead_agent_ids":["a","b"],"revision":"3"}`)
				case tc.forbidden:
					w.WriteHeader(http.StatusForbidden)
				default:
					_, _ = io.WriteString(w, `{"ID":"prj_1","Name":"sharkfin","TeamID":"tm_1"}`)
				}
			}))
			defer srv.Close()

			var out bytes.Buffer
			cmd := newProjectsCmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append(append([]string{"leads"}, tc.args...), "--url", srv.URL))
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			err := cmd.Execute()

			if tc.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if errors.Is(err, client.ErrConflict) != tc.conflict {
				t.Errorf("err = %v, conflict wanted: %v", err, tc.conflict)
			}
			if !slices.Equal(requests, tc.requests) {
				t.Errorf("requests = %q, want %q", requests, tc.requests)
			}
			got := out.String()
			if slices.Contains(tc.args, "--json") {
				var compact bytes.Buffer
				if err := json.Compact(&compact, out.Bytes()); err != nil {
					t.Fatal(err)
				}
				got = compact.String()
			}
			if got != tc.out {
				t.Errorf("output = %q, want %q", got, tc.out)
			}
		})
	}
}
