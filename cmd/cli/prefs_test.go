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

func runPrefs(t *testing.T, url, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newPrefsCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(append(args, "--url", url))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(stdin))
	err := cmd.Execute()
	return out.String(), err
}

func TestPrefsCommands(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+
			r.Header.Get("If-Match")+r.Header.Get("If-None-Match")+" "+string(b)))
		switch {
		case r.URL.Path == "/v1/me/preferences":
			_, _ = io.WriteString(w, `{"preferences":{"scope":{"namespace":"scope","value":{"theme":"dark"},"revision":3,"updated_at":"2026-12-19T10:00:00Z"},
				"hive":{"namespace":"hive","value":{},"revision":1,"updated_at":"2026-12-19T09:00:00Z"}}}`)
		case r.Header.Get("If-None-Match") == `"3"`:
			w.WriteHeader(http.StatusNotModified)
		case r.Header.Get("If-Match") == `"1"`:
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `{"status":412,"detail":"precondition failed: revision is 3"}`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = io.WriteString(w, `{"namespace":"scope","value":{"theme":"dark"},"revision":3,"updated_at":"2026-12-19T10:00:00Z"}`)
		}
	}))
	defer srv.Close()

	out, err := runPrefs(t, srv.URL, "", "list")
	if err != nil || out != "hive\t1\t2026-12-19T09:00:00Z\nscope\t3\t2026-12-19T10:00:00Z\n" {
		t.Fatalf("list = %q, %v", out, err)
	}
	out, err = runPrefs(t, srv.URL, "", "get", "scope")
	if err != nil || !strings.Contains(out, `"theme": "dark"`) || strings.Contains(out, "revision") {
		t.Fatalf("get = %q, %v", out, err)
	}
	out, err = runPrefs(t, srv.URL, "", "get", "scope", "--json")
	if err != nil || !strings.Contains(out, `"revision": 3`) {
		t.Fatalf("get --json = %q, %v", out, err)
	}
	if out, err = runPrefs(t, srv.URL, "", "get", "scope", "--if-none-match", "3"); err != nil || out != "Not modified\n" {
		t.Fatalf("conditional get = %q, %v", out, err)
	}

	got = nil
	if _, err := runPrefs(t, srv.URL, "", "set", "scope", `{"theme":"dark","old":null}`); err != nil {
		t.Fatal(err)
	}
	if _, err := runPrefs(t, srv.URL, `{"a":1}`, "set", "scope", "-", "--replace", "--if-match", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := runPrefs(t, srv.URL, "", "reset", "scope"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`PATCH /v1/me/preferences/scope application/merge-patch+json  {"theme":"dark","old":null}`,
		`PUT /v1/me/preferences/scope application/json "0" {"a":1}`,
		`DELETE /v1/me/preferences/scope`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if _, err := runPrefs(t, srv.URL, "", "set", "scope", `{}`, "--if-match", "1"); err == nil || !strings.Contains(err.Error(), "precondition") {
		t.Fatalf("stale set err = %v", err)
	}
	for _, bad := range []string{`[1]`, `null`, `nope`} {
		if _, err := runPrefs(t, srv.URL, "", "set", "scope", bad); err == nil {
			t.Errorf("set %s accepted", bad)
		}
	}
}
