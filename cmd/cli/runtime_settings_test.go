// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRuntimeSettingsCommands(t *testing.T) {
	var got, answer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.Path + " " + string(body))
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	t.Setenv("HIVE_URL", srv.URL)
	for _, k := range []string{"HIVE_CLIENT_CERT", "HIVE_CLIENT_KEY", "HIVE_CA_CERT"} {
		t.Setenv(k, "")
	}
	const (
		list    = `{"runtimes":[{"runtime":"a"},{"runtime":"b","env":{"Y":"2","X":"1"}}]}`
		entry   = `{"runtime":"b","env":{"X":"1=2"}}`
		keepers = `{"default_keeper":"k1"}`
	)
	for _, c := range []struct {
		cmd     func() *cobra.Command
		args    []string
		answer  string
		request string // empty: refused before any request
		out     string
	}{
		{newRuntimeEnvCmd, []string{"list"}, list, "GET /v1/runtime-env", "a\t(no variables)\nb\tX=1\nb\tY=2\n"},
		{newRuntimeEnvCmd, []string{"list", "--json"}, list, "GET /v1/runtime-env", `"runtimes"`},
		{newRuntimeEnvCmd, []string{"set", "b", "X=1=2"}, entry, `PUT /v1/runtime-env/b {"env":{"X":"1=2"}}`, "b\tX=1=2\n"},
		{newRuntimeEnvCmd, []string{"set", "b", "--empty"}, `{"runtime":"b"}`, "PUT /v1/runtime-env/b {}", "b\t(no variables)\n"},
		{newRuntimeEnvCmd, []string{"set", "b"}, "", "", "--empty"},
		{newRuntimeEnvCmd, []string{"set", "b", "X=1", "--empty"}, "", "", "--empty"},
		{newRuntimeEnvCmd, []string{"set", "b", "X=1", "X=2"}, "", "", "given twice"},
		{newRuntimeEnvCmd, []string{"set", "b", "X=1", "hunter22"}, "", "", "variable 2 is not KEY=VALUE"},
		{newRuntimeEnvCmd, []string{"delete", "b"}, "", "DELETE /v1/runtime-env/b", "deleted b\n"},
		{newSettingsCmd, []string{"keepers", "get"}, keepers, "GET /v1/settings/keepers", "default_keeper\tk1\ndefault_login_keeper\t\n"},
		{newSettingsCmd, []string{"keepers", "get", "--json"}, keepers, "GET /v1/settings/keepers", `"default_keeper": "k1"`},
		{newSettingsCmd, []string{"keepers", "set", "--default-login-keeper", ""}, keepers, `PUT /v1/settings/keepers {"default_login_keeper":""}`, "k1"},
		{newSettingsCmd, []string{"keepers", "set"}, "", "", "--default-keeper"},
	} {
		got, answer = "", c.answer
		var out bytes.Buffer
		cmd := c.cmd()
		cmd.SetArgs(c.args)
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SilenceUsage = true
		if err := cmd.Execute(); (err == nil) != (c.request != "") {
			t.Errorf("%v: err = %v", c.args, err)
		} else if err != nil {
			out.WriteString(err.Error())
		}
		if got != c.request || !strings.Contains(out.String(), c.out) || strings.Contains(out.String(), "hunter22") {
			t.Errorf("%v: request %q, output %q", c.args, got, out.String())
		}
	}
}
