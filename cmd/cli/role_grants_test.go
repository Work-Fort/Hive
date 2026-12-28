// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoleGrantCommands(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.EscapedPath()
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = io.WriteString(w, `[{"ID":"rl_1","Name":"deployer","owner_team_id":"tm_1"}]`)
	}))
	defer srv.Close()
	for _, c := range []struct{ args, request, out string }{
		{"grant rl_1 --user idp|a/1", "PUT /v1/users/idp%7Ca%2F1/roles/rl_1", "Granted role rl_1 to user idp|a/1\n"},
		{"revoke rl_1 --user u", "DELETE /v1/users/u/roles/rl_1", "Revoked role rl_1 from user u\n"},
		{"grant rl_1 --team tm_1", "PUT /v1/teams/tm_1/roles/rl_1", "Granted role rl_1 to team tm_1\n"},
		{"revoke rl_1 --team tm_1 --json", "DELETE /v1/teams/tm_1/roles/rl_1", `"status": "revoked"`},
		{"grants --user u", "GET /v1/users/u/roles", "rl_1\tdeployer\towner=tm_1\n"},
		{"grants --team tm_1 --json", "GET /v1/teams/tm_1/roles", `"ID": "rl_1"`},
		{"grant rl_1", "", ""},
		{"grant rl_1 --user u --team t", "", ""},
		{"grant rl_1 --user=", "", ""},
		{"grants", "", ""},
	} {
		got = ""
		var out bytes.Buffer
		cmd := newRolesCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append(strings.Fields(c.args), "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if (err != nil) != (c.request == "") || got != c.request || !strings.Contains(out.String(), c.out) {
			t.Errorf("%s: request %q, output %q, %v", c.args, got, out.String(), err)
		}
	}
}
