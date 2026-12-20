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

func TestHistoryCommands(t *testing.T) {
	var gotReq, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotReq, gotBody = r.Method+" "+r.URL.RequestURI(), string(b)
		switch {
		case strings.HasSuffix(r.URL.Path, "/revisions"):
			_, _ = io.WriteString(w, `{"Revisions":[{"DocumentID":"d","Number":2,"Action":"update","Actor":"ann","Title":"","CreatedAt":"2026-12-19T00:00:00Z","Purged":true,"PurgedAt":"2026-12-20T00:00:00Z","PurgedBy":"bob"},`+
				`{"DocumentID":"d","Number":1,"Action":"create","Actor":"ann","Title":"T","CreatedAt":"2026-12-18T00:00:00Z"}],"NextBefore":1}`)
		case strings.HasSuffix(r.URL.Path, "/purge"):
			_, _ = io.WriteString(w, `{"Documents":2,"Revisions":5,"DryRun":true}`)
		default:
			_, _ = io.WriteString(w, `{"ID":"d","Title":"T","Content":"c"}`)
		}
	}))
	defer srv.Close()
	for _, c := range []struct {
		name    string
		cmd     func() *cobra.Command
		args    []string
		req     string
		body    string
		out     string
		wantErr bool
	}{
		{"history", newMemoryCmd, []string{"history", "d", "--limit", "2"}, "GET /v1/documents/d/revisions?limit=2", "", "2\t2026-12-19T00:00:00Z\tupdate\tann\t(purged by bob at 2026-12-20T00:00:00Z)\n1\t2026-12-18T00:00:00Z\tcreate\tann\tT\nMore: --before 1\n", false},
		{"restore", newDocsCmd, []string{"restore", "d", "3"}, "POST /v1/documents/d/revisions/3/restore", "", "Restored version 3 of d as a new version\n", false},
		{"purge dry run", newMemoryCmd, []string{"purge", "--agent", "a1", "--before", "2026-06-01", "--reason", "r", "--dry-run"}, "POST /v1/document-revisions/purge",
			`{"target":{"agent":"a1"},"before":"2026-06-01T00:00:00Z","reason":"r","dry_run":true}`, "Would purge 5 versions of 2 documents\n", false},
		{"purge revisions", newDocsCmd, []string{"purge", "--document", "d", "--revisions", "3,4"}, "POST /v1/document-revisions/purge",
			`{"target":{"document":"d"},"revisions":[3,4]}`, "Would purge 5 versions of 2 documents\n", false},
		{"purge org", newMemoryCmd, []string{"purge", "--org", "--keep-last", "5"}, "POST /v1/document-revisions/purge", `{"target":{"org":true},"keep_last":5}`, "", false},
		{"bad number", newMemoryCmd, []string{"show", "d", "x"}, "", "", "", true},
		{"bad date", newMemoryCmd, []string{"purge", "--org", "--before", "yesterday"}, "", "", "", true},
		{"docs has no --agent", newDocsCmd, []string{"purge", "--agent", "a"}, "", "", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			gotReq, gotBody = "", ""
			var out bytes.Buffer
			cmd := c.cmd()
			cmd.SetArgs(append(c.args, "--url", srv.URL))
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			err := cmd.Execute()
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v", err)
			}
			if gotReq != c.req || (c.body != "" && strings.TrimSpace(gotBody) != c.body) || (c.out != "" && out.String() != c.out) {
				t.Errorf("request %q body %q out %q", gotReq, gotBody, out.String())
			}
		})
	}
}
