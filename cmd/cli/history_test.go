// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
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

func TestHistoryDeletedCLI(t *testing.T) {
	const page = `{"Documents":[` +
		`{"DocumentID":"d1","Kind":"team_memory","OwnerID":"t1","OwnerExists":true,"Title":"Rules","Load":"always","Number":4,"DeletedAt":"2026-12-20T00:00:00Z","DeletedBy":"ann"},` +
		`{"DocumentID":"d2","Kind":"memory","OwnerID":"a1","OwnerExists":false,"Title":"","Load":"reference","Number":2,"DeletedAt":"2026-12-19T00:00:00Z","DeletedBy":"bob","Purged":true},` +
		`{"DocumentID":"d3","Kind":"org_memory","OwnerExists":true,"Title":"Org","Load":"always","Number":1,"DeletedAt":"2026-12-18T00:00:00Z","DeletedBy":"cat"}],"NextCursor":50}`
	const lines = "d1\tteam\tt1\t4\t2026-12-20T00:00:00Z\tann\tRules\n" +
		"d2\tagent\ta1 (gone)\t2\t2026-12-19T00:00:00Z\tbob\t(purged)\n" +
		"d3\torg\t-\t1\t2026-12-18T00:00:00Z\tcat\tOrg\n" +
		"More: --cursor 50\n"
	for _, c := range []struct {
		name    string
		args    []string
		req     string
		answer  string
		out     string
		wantErr string
	}{
		{name: "everything", req: "GET /v1/documents/deleted", answer: page, out: lines},
		{name: "filters", args: []string{"--level", "team", "--owner", "t 1", "--cursor", "50"},
			req: "GET /v1/documents/deleted?cursor=50&level=team&owner=t+1", answer: `{"Documents":[]}`},
		{name: "role documents", args: []string{"--level", "role"}, req: "GET /v1/documents/deleted?level=role", answer: `{"Documents":[]}`},
		{name: "unknown level", args: []string{"--level", "fort"}, wantErr: "invalid --level"},
		{name: "negative cursor", args: []string{"--cursor", "-1"}, wantErr: "invalid --cursor"},
		{name: "JSON", args: []string{"--json"}, req: "GET /v1/documents/deleted", answer: page},
	} {
		t.Run(c.name, func(t *testing.T) {
			var gotReq string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotReq = r.Method + " " + r.URL.RequestURI()
				_, _ = io.WriteString(w, c.answer)
			}))
			defer srv.Close()
			var out bytes.Buffer
			cmd := newHistoryCmd()
			cmd.SetArgs(append([]string{"deleted", "--url", srv.URL}, c.args...))
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			err := cmd.Execute()
			if (err != nil) != (c.wantErr != "") || (err != nil && !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			if gotReq != c.req {
				t.Errorf("request %q, want %q", gotReq, c.req)
			}
			if err != nil {
				return
			}
			if c.name == "JSON" {
				var got, want any
				if err := json.Unmarshal(out.Bytes(), &got); err != nil {
					t.Fatalf("output is not JSON: %v", err)
				}
				_ = json.Unmarshal([]byte(page), &want)
				if !reflect.DeepEqual(got, want) {
					t.Errorf("JSON %s", out.String())
				}
				return
			}
			if out.String() != c.out {
				t.Errorf("out %q, want %q", out.String(), c.out)
			}
		})
	}
}
