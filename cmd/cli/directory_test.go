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

func runDirectory(t *testing.T, url string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newDirectoryCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(append(args, "--url", url))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return out.String(), err
}

func TestDirectoryPrincipals(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+"?"+r.URL.RawQuery+" "+r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"e1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `{"etag":"e1","principals":[
			{"kind":"user","principal":"sub-a","username":"alice","display_name":"Alice A","teams":["eng","ops"],"is_lead":false},
			{"kind":"agent","principal":"dev","username":"dev","display_name":"Dev","teams":["eng"],"team_id":"tm_1","is_lead":true}]}`)
	}))
	defer srv.Close()

	out, err := runDirectory(t, srv.URL, "principals")
	if err != nil || !strings.Contains(out, "user\tsub-a\talice\tAlice A\teng,ops\n") || !strings.Contains(out, "agent\tdev\tdev\tDev\teng\tlead\n") {
		t.Errorf("table = %q, %v", out, err)
	}
	if got[0] != "/v1/directory/principals? " {
		t.Errorf("request = %q", got[0])
	}

	out, err = runDirectory(t, srv.URL, "principals", "--kind", "agent", "--q", "dev", "--json")
	var js struct {
		ETag       string           `json:"etag"`
		Principals []map[string]any `json:"principals"`
	}
	if err != nil || json.Unmarshal([]byte(out), &js) != nil || js.ETag != "e1" || len(js.Principals) != 2 {
		t.Errorf("json = %q, %v", out, err)
	}
	if got[1] != "/v1/directory/principals?kind=agent&q=dev " {
		t.Errorf("request = %q", got[1])
	}

	out, err = runDirectory(t, srv.URL, "principals", "--if-none-match", "e1")
	if err != nil || strings.TrimSpace(out) != "Not modified" || got[2] != `/v1/directory/principals? "e1"` {
		t.Errorf("not modified = %q, %v (%q)", out, err, got[2])
	}
	out, err = runDirectory(t, srv.URL, "principals", "--if-none-match", "e1", "--json")
	if err != nil || !strings.Contains(out, `"not_modified"`) {
		t.Errorf("not modified json = %q, %v", out, err)
	}

	if _, err := runDirectory(t, srv.URL, "principals", "--kind", "robot"); err == nil || len(got) != 4 {
		t.Errorf("bad kind = %v (requests %d)", err, len(got))
	}
}
