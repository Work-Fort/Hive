// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// attachmentServer is a daemon with document d, which has one attachment, and
// document e, which has none.
func attachmentServer(t *testing.T, filename string) (url string, last func() string) {
	t.Helper()
	const file = `{"id":"att_1","document_id":"d","filename":"a.bin","content_type":"image/png","size_bytes":"2048","sha256":"abc"}`
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.RequestURI()
		switch {
		case strings.HasSuffix(r.URL.Path, "/attachments/uploads"): // no object storage
			w.WriteHeader(http.StatusMethodNotAllowed)
		case r.Method == http.MethodPost:
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(f)
			got += " " + r.FormValue("filename") + "|" + r.FormValue("content_type") + "|" + string(data)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, file)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/documents/d/attachments":
			_, _ = io.WriteString(w, `{"attachments":[`+file+`]}`)
		case r.URL.Path == "/v1/documents/e/attachments":
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/attachments/att_1"):
			w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
			_, _ = io.WriteString(w, "a\x00b")
		case strings.HasSuffix(r.URL.Path, "/attachments"): // a daemon without attachments
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, `{"ID":"`+filepath.Base(r.URL.Path)+`","Title":"T","Content":"c"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string { return got }
}

func runCmd(cmd *cobra.Command, url string, args ...string) (string, error) {
	var out bytes.Buffer
	cmd.SetArgs(append(args, "--url", url))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	return out.String(), err
}

func TestAttachmentCommands(t *testing.T) {
	url, last := attachmentServer(t, "a.bin")
	src := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	const line = "att_1\ta.bin\timage/png\t2.0 KiB\n"
	for _, c := range []struct {
		cmd  func() *cobra.Command
		args []string
		req  string
		out  string
	}{
		{newMemoryCmd, []string{"attachments", "list", "d"}, "GET /v1/documents/d/attachments", line},
		{newDocsCmd, []string{"att", "ls", "d"}, "GET /v1/documents/d/attachments", line},
		{newMemoryCmd, []string{"attachment", "add", "d", src}, "POST /v1/documents/d/attachments photo.png||data", line},
		{newDocsCmd, []string{"attachments", "upload", "d", src, "--name", "n", "--content-type", "image/gif"}, "POST /v1/documents/d/attachments n|image/gif|data", line},
		{newMemoryCmd, []string{"attachments", "get", "d", "att_1", "-o", "-"}, "GET /v1/documents/d/attachments/att_1", "a\x00b"},
		{newMemoryCmd, []string{"attachments", "rm", "d", "att_1"}, "DELETE /v1/documents/d/attachments/att_1", "Deleted attachment att_1\n"},
		{newDocsCmd, []string{"attachments", "delete", "d", "att_1", "--json"}, "DELETE /v1/documents/d/attachments/att_1", "{\n  \"id\": \"att_1\",\n  \"status\": \"deleted\"\n}\n"},
	} {
		out, err := runCmd(c.cmd(), url, c.args...)
		if err != nil || out != c.out || last() != c.req {
			t.Errorf("%v: %q, request %q, %v", c.args, out, last(), err)
		}
	}

	for doc, want := range map[string]int{"d": 1, "e": 0} {
		out, err := runCmd(newMemoryCmd(), url, "attachments", "list", doc, "--json")
		var list []map[string]any
		if err != nil || json.Unmarshal([]byte(out), &list) != nil || list == nil || len(list) != want || (want > 0 && list[0]["filename"] != "a.bin") {
			t.Errorf("list %s --json = %q, %v", doc, out, err)
		}
	}
}

func TestAttachmentGet_File(t *testing.T) {
	t.Chdir(t.TempDir())
	url, _ := attachmentServer(t, "../../up/a.bin")
	get := func(args ...string) error {
		_, err := runCmd(newMemoryCmd(), url, append([]string{"attachments", "get", "d", "att_1"}, args...)...)
		return err
	}
	read := func(path string) string {
		data, _ := os.ReadFile(path)
		return string(data)
	}
	// The name of the server never leaves the directory.
	if err := get(); err != nil || read("a.bin") != "a\x00b" {
		t.Fatalf("get = %v, file %q", err, read("a.bin"))
	}
	if err := os.WriteFile("a.bin", []byte("mine, longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := get(); err == nil || !strings.Contains(err.Error(), "--force") || read("a.bin") != "mine, longer" {
		t.Errorf("existing file: %v, now %q", err, read("a.bin"))
	}
	if err := get("-o", "a.bin"); err == nil {
		t.Error("--output replaced an existing file")
	}
	if err := get("--force"); err != nil || read("a.bin") != "a\x00b" {
		t.Errorf("--force = %v, file %q", err, read("a.bin"))
	}
	if err := get("--output", "other"); err != nil || read("other") != "a\x00b" {
		t.Errorf("--output = %v, file %q", err, read("other"))
	}

	bad, _ := attachmentServer(t, "..")
	if _, err := runCmd(newMemoryCmd(), bad, "attachments", "get", "d", "att_1"); err == nil {
		t.Error("the file name .. was accepted")
	}
}

func TestGet_AttachmentSummary(t *testing.T) {
	url, last := attachmentServer(t, "a.bin")
	const summary = "\nAttachments:\n  att_1\ta.bin\timage/png\t2.0 KiB\n"
	for _, cmd := range []func() *cobra.Command{newMemoryCmd, newDocsCmd} {
		if out, err := runCmd(cmd(), url, "get", "d"); err != nil || out != "# T (d)\n\nc\n"+summary {
			t.Errorf("get = %q, %v", out, err)
		}
		for _, doc := range []string{"e", "old"} { // without attachments; daemon without the route
			if out, err := runCmd(cmd(), url, "get", doc); err != nil || out != "# T ("+doc+")\n\nc\n" {
				t.Errorf("get %s = %q, %v", doc, out, err)
			}
		}
		out, err := runCmd(cmd(), url, "get", "d", "--json")
		if err != nil || strings.Contains(strings.ToLower(out), "attachments") || strings.Contains(last(), "attachments") {
			t.Errorf("get --json = %q, %v", out, err)
		}
	}
}
