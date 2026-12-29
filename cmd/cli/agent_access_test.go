// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestAgentsAccess(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
		if r.Method == http.MethodPut {
			_, _ = io.WriteString(w, `{"agent_id":"dev","access_state":"AGENT_ACCESS_STATE_DISABLED","reason":"review","changed_by":"alice","changed_at":"2026-12-29T00:10:00Z"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ID":"dev","Name":"dev","TeamID":"t","access_state":"AGENT_ACCESS_STATE_DISABLED","roles":[]}`)
	}))
	defer srv.Close()

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"access", "set", "dev", "--state", "disabled", "--reason", "review"}, "dev\taccess=disabled\tchanged_by=alice\treason=review\n"},
		{[]string{"access", "set", "dev", "--state", "active", "--json"}, `"changed_by": "alice"`},
		{[]string{"access", "get", "dev"}, "dev\taccess=disabled\n"},
		{[]string{"get", "dev"}, "\taccess=disabled"},
	} {
		if out, err := runAgents(t, srv.URL, c.args...); err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%v = %q, %v; want %q", c.args, out, err, c.want)
		}
	}
	for _, args := range [][]string{{"access", "set", "dev"}, {"access", "set", "dev", "--state", "off"}} {
		if _, err := runAgents(t, srv.URL, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	want := []string{
		`PUT /v1/agents/dev/access {"access_state":"AGENT_ACCESS_STATE_DISABLED","reason":"review"}`,
		`PUT /v1/agents/dev/access {"access_state":"AGENT_ACCESS_STATE_ACTIVE"}`,
		"GET /v1/agents/dev",
		"GET /v1/agents/dev",
	}
	if !slices.Equal(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
}
