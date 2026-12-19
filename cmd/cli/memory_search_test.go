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

	"github.com/Work-Fort/Hive/client"
)

func TestMemoryLoadAndSearch(t *testing.T) {
	var gotReq string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = r.Method + " " + r.URL.RequestURI()
		gotBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
		}
		switch {
		case r.URL.Path == "/v1/memory/search":
			_, _ = io.WriteString(w, `[{"id":"doc_1","title":"Series bible","level":"project","owner_id":"prj_1","load":"reference",`+
				`"snippet":"the **detective**\narc","updated_at":"2026-12-19T00:00:00Z"}]`)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/memory/"):
			_, _ = io.WriteString(w, `{"ID":"doc_1","Title":"Old","Content":"old body","Load":"always"}`)
		default:
			_, _ = io.WriteString(w, `{"ID":"doc_1","Title":"Bible","Load":"reference"}`)
		}
	}))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		gotReq = ""
		var out bytes.Buffer
		cmd := newMemoryCmd()
		cmd.SetArgs(append(args, "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		return out.String(), err
	}

	out, err := run("create", "--org", "--title", "Bible", "--content", "x", "--load", "reference")
	if err != nil || gotReq != "POST /v1/org/memory" || gotBody["load"] != "reference" || out != "doc_1\tBible\t(reference)\n" {
		t.Errorf("create --load: %q %v %q %v", gotReq, gotBody, out, err)
	}
	if _, err := run("create", "--org", "--title", "Bible", "--content", "x"); err != nil || gotBody["load"] != "" {
		t.Errorf("create without --load sent %v, %v", gotBody, err)
	}
	// --load alone rewrites the current title and content with the new load.
	if _, err := run("update", "doc_1", "--project", "hive", "--load", "reference"); err != nil ||
		gotReq != "PUT /v1/projects/hive/memory/doc_1" || gotBody["load"] != "reference" || gotBody["content"] != "old body" || gotBody["title"] != "Old" {
		t.Errorf("update --load: %q %v %v", gotReq, gotBody, err)
	}
	if _, err := run("create", "--org", "--title", "Bible", "--load", "sometimes"); err == nil || gotReq != "" {
		t.Errorf("bad --load: %q %v", gotReq, err)
	}

	out, err = run("search", "detective", "arc", "--level", "project", "--owner", "showrunner", "--limit", "5")
	if err != nil || gotReq != "GET /v1/memory/search?level=project&limit=5&owner=showrunner&q=detective+arc" {
		t.Errorf("search request: %q, %v", gotReq, err)
	}
	if out != "doc_1\tproject\tprj_1\treference\tSeries bible\n\tthe **detective** arc\n" {
		t.Errorf("search output = %q", out)
	}
	out, err = run("search", "detective", "--json")
	if err != nil || !strings.Contains(out, `"snippet"`) {
		t.Errorf("search --json = %q, %v", out, err)
	}
	if _, err := run("search"); err == nil {
		t.Error("search without a query accepted")
	}
}

func TestProvisioningMarkdownReferenceCounts(t *testing.T) {
	var b bytes.Buffer
	printProvisioningMarkdown(&b, &client.ProvisioningResponse{})
	if strings.Contains(b.String(), "Reference Memory") {
		t.Errorf("no reference documents, but:\n%s", b.String())
	}
	b.Reset()
	printProvisioningMarkdown(&b, &client.ProvisioningResponse{ReferenceCounts: client.ProvisioningReferenceCounts{Project: 150, Memory: 2}})
	if !strings.Contains(b.String(), "## Reference Memory\nNot loaded: 150 project, 2 agent memory documents.") {
		t.Errorf("reference counts:\n%s", b.String())
	}
}
