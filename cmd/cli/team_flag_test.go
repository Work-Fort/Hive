// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestMemoryTeamFlag(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/agents/me":
			_, _ = io.WriteString(w, `{"ID":"self","TeamID":"tm_own"}`)
			return
		case strings.HasSuffix(r.URL.Path, "/attachments"): // the summary of get
			_, _ = io.WriteString(w, `{}`)
			return
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/memory"):
			_, _ = io.WriteString(w, `[]`)
		default:
			_, _ = io.WriteString(w, `{"ID":"doc_1"}`)
		}
		got = r.Method + " " + r.URL.Path
	}))
	defer srv.Close()
	run := func(args string) error {
		got = ""
		cmd := newMemoryCmd()
		cmd.SetArgs(append(strings.Fields(args), "--url", srv.URL))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return cmd.Execute()
	}

	for args, want := range map[string]string{
		"list":                          "GET /v1/agents/self/memory",
		"list --team":                   "GET /v1/teams/tm_own/memory",
		"list --team me":                "GET /v1/teams/tm_own/memory",
		"list --team tm_x":              "GET /v1/teams/tm_x/memory",
		"list --team=custom":            "GET /v1/teams/custom/memory",
		"create --title a --team tm_x":  "POST /v1/teams/tm_x/memory",
		"create --team --title a":       "POST /v1/teams/tm_own/memory",
		"get doc_1":                     "GET /v1/memory/doc_1",
		"update doc_1 --title a --team": "PUT /v1/teams/tm_own/memory/doc_1",
		"update --team tm_x doc_1 --title a --content b": "PUT /v1/teams/tm_x/memory/doc_1",
		"update doc_1 --title a":                         "PUT /v1/documents/doc_1",
		"delete --team doc_1":                            "DELETE /v1/teams/tm_own/memory/doc_1",
		"delete --team me doc_1":                         "DELETE /v1/teams/tm_own/memory/doc_1",
		"delete doc_1 --team tm_x":                       "DELETE /v1/teams/tm_x/memory/doc_1",
		"delete doc_1":                                   "DELETE /v1/documents/doc_1",
	} {
		if err := run(args); err != nil || got != want {
			t.Errorf("memory %s: %q, %v; want %q", args, got, err, want)
		}
	}
	for _, args := range []string{
		"list stray", "list --team=", "list --team tm_x stray", "list --team --agent a", "delete --team",
		"delete --team custom doc_1", "delete --team tm_x tm_y", "delete doc_1 doc_2",
	} {
		if err := run(args); err == nil || got != "" {
			t.Errorf("memory %s: err %v, request %q; want an error and no request", args, err, got)
		}
	}
}

func TestPrintProvisioningMarkdown_TeamMemory(t *testing.T) {
	p := &client.ProvisioningResponse{Memory: []client.Document{{ID: "doc_1", Title: "Mine", Content: "m"}}}
	var buf bytes.Buffer
	printProvisioningMarkdown(&buf, p)
	if strings.Contains(buf.String(), "Team Memory") {
		t.Fatalf("empty team memory rendered:\n%s", buf.String())
	}
	p.TeamMemory = []client.Document{{ID: "doc_2", Title: "Ours", Content: "t\n"}}
	buf.Reset()
	printProvisioningMarkdown(&buf, p)
	want := "\n## Team Memory (1)\n\n### Ours (`doc_2`)\nt\n\n## Agent Memory (1)\n"
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("output missing %q:\n%s", want, buf.String())
	}
}
