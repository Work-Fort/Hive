// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/attachmentfs"
)

// backendEnv is a server with one of the places for attachments.
type backendEnv struct {
	*uploadEnv
	dir    string // of fs
	attach func(name, contentType, data string) *hivev1.DocumentAttachment
	// get returns the answer that has the file.
	get func(id, query string) (int, http.Header, string)
	// kept lists what is outside the database.
	kept func() []string
}

func newBackendEnv(t *testing.T, store domain.Store, backend string) *backendEnv {
	t.Helper()
	e := &backendEnv{uploadEnv: newUploadEnv(t, store)}
	if backend == "s3" {
		e.attach, e.get, e.kept = e.uploadEnv.attach, e.uploadEnv.get, e.s3.Keys
		return e
	}
	e.objects = nil
	e.kept = func() []string { return nil }
	if backend == "fs" {
		e.dir = t.TempDir()
		files, err := attachmentfs.New(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(files.Close)
		e.objects = NewAttachmentFiles(files)
		e.kept = func() []string {
			paths, err := filepath.Glob(filepath.Join(e.dir, "*", "*"))
			if err != nil {
				t.Fatal(err)
			}
			for i, p := range paths {
				paths[i], _ = filepath.Rel(e.dir, p)
			}
			return paths
		}
	}
	e.serve(store)
	e.attach = func(name, contentType, data string) *hivev1.DocumentAttachment {
		e.t.Helper()
		return e.mustUpload("root-tok", e.doc, name, contentType, data)
	}
	e.get = func(id, query string) (int, http.Header, string) {
		rr := e.download("root-tok", e.path("/"+id)+query, "")
		return rr.Code, rr.Header(), rr.Body.String()
	}
	return e
}

// serve starts the server again with the current objects.
func (e *backendEnv) serve(store domain.Store) {
	e.srv = NewServer(ServerConfig{OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: NewHealthService(), Store: store, AttachmentObjects: e.objects})
}

func (e *backendEnv) wantKept(want ...string) {
	e.t.Helper()
	if got := e.kept(); fmt.Sprint(got) != fmt.Sprint(want) {
		e.t.Errorf("files outside the database = %v, want %v", got, want)
	}
}

func (e *backendEnv) sweep(in time.Duration) {
	e.t.Helper()
	if e.objects != nil {
		e.uploadEnv.sweep(in)
	}
}

// TestAttachmentBackends checks that attachments behave the same wherever they
// are kept.
func TestAttachmentBackends(t *testing.T) {
	for _, backend := range []string{"db", "fs", "s3"} {
		t.Run(backend, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				testAttachmentBackend(t, newBackendEnv(t, store, backend), backend)
			})
		})
	}
}

func testAttachmentBackend(t *testing.T, e *backendEnv, backend string) {
	data := pngHeader + strings.Repeat("\x00\xff", 50<<10)
	a := e.attach("../x/Größe.png", "image/png", data)
	if a.GetFilename() != "Größe.png" || a.GetContentType() != "image/png" || a.GetSizeBytes() != int64(len(data)) || a.GetCreatedBy() != "root-admin" {
		t.Errorf("attachment = %v", a)
	}
	var list hivev1.ListDocumentAttachmentsResponse
	if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, e.path(""), "root-tok", nil), &list); err != nil || len(list.GetAttachments()) != 1 {
		t.Errorf("list = %v, %v", &list, err)
	}
	stored, err := e.store.GetDocumentAttachment(context.Background(), e.doc, a.GetId())
	if err != nil || (stored.Data == nil) != (backend != "db") || (stored.StorageKey == "") != (backend == "db") {
		t.Errorf("database row: %d bytes, key %q, %v", len(stored.Data), stored.StorageKey, err)
	}

	code, h, body := e.get(a.GetId(), "")
	if code != http.StatusOK || body != data || h.Get("Content-Type") != "image/png" || h.Get("Content-Length") != fmt.Sprint(len(data)) ||
		h.Get("Content-Disposition") != `attachment; filename="Gr__e.png"; filename*=UTF-8''Gr%C3%B6%C3%9Fe.png` {
		t.Errorf("download = %d, %d bytes, %v", code, len(body), h)
	}
	// Only Hive itself knows the digest.
	if backend != "s3" {
		sum := sha256.Sum256([]byte(data))
		etag := `"` + hex.EncodeToString(sum[:]) + `"`
		if h.Get("ETag") != etag || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "private, max-age=3600" {
			t.Errorf("headers = %v", h)
		}
		for match, want := range map[string]int{etag: 304, "W/" + etag: 304, "*": 304, `"x"`: 200} {
			rr := e.download("root-tok", e.path("/"+a.GetId()), match)
			if rr.Code != want || (want == 304 && (rr.Body.Len() != 0 || rr.Header().Get("ETag") != etag)) {
				t.Errorf("If-None-Match %s = %d, %d bytes", match, rr.Code, rr.Body.Len())
			}
		}
	}

	for _, c := range []struct{ contentType, data, want string }{
		{"image/png", pngHeader, "inline"}, {"image/jpeg", "\xff\xd8\xff\xe0", "inline"},
		{"image/webp", "RIFF\x00\x00\x00\x00WEBPVP8 ", "inline"}, {"image/gif", "GIF89a...", "inline"},
		{"image/svg+xml", "<svg/>", "attachment"}, {"text/html", "<html>", "attachment"}, {"application/pdf", "%PDF-", "attachment"},
		{"application/xml", "<a/>", "attachment"}, {"text/plain", "x", "attachment"},
	} {
		id := e.attach("f", c.contentType, c.data).GetId()
		for query, want := range map[string]string{"?inline=1": c.want, "": "attachment", "?inline=0": "attachment"} {
			_, h, _ := e.get(id, query)
			if kind, _, _ := strings.Cut(h.Get("Content-Disposition"), ";"); kind != want || h.Get("Content-Type") != c.contentType {
				t.Errorf("%s%s: %s as %s, want %s", c.contentType, query, kind, h.Get("Content-Type"), want)
			}
		}
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+id), "root-tok", nil)
	}

	// The rights are those of the document, and it is the only way to the file.
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		e.expect(http.StatusForbidden, method, e.path("/"+a.GetId()), "reader-tok", nil)
		e.expect(http.StatusNotFound, method, "/v1/documents/doc_team_memory/attachments/"+a.GetId(), "root-tok", nil)
	}

	e.sweep(2 * time.Hour)
	if stored.StorageKey == "" {
		e.wantKept()
	} else {
		e.wantKept(stored.StorageKey)
	}
	e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+a.GetId()), "root-tok", nil)
	e.expect(http.StatusNotFound, http.MethodGet, e.path("/"+a.GetId()), "root-tok", nil)
	e.expect(http.StatusNotFound, http.MethodDelete, e.path("/"+a.GetId()), "root-tok", nil)
	e.sweep(time.Second)
	e.wantKept()

	// Deleting the document takes all of its files along.
	for range 3 {
		e.attach("f", "text/plain", "hello")
	}
	if err := e.store.DeleteDocument(context.Background(), e.doc, nil, domain.ActorNamed("ann")); err != nil {
		t.Fatal(err)
	}
	e.sweep(2 * time.Hour)
	e.wantKept()
	if left, err := e.store.ClaimObjectDeletions(context.Background(), time.Now().Add(9*time.Hour), time.Now(), 10); err != nil || len(left) != 0 {
		t.Errorf("deletions left = %v, %v", left, err)
	}
}

// failingCreate is a store that can't store attachments.
type failingCreate struct {
	domain.Store
	err error
}

func (s failingCreate) CreateDocumentAttachment(context.Context, *domain.DocumentAttachmentData) error {
	return s.err
}

func TestAttachmentBackendsFilesystem(t *testing.T) {
	run := func(name string, fn func(t *testing.T, e *backendEnv)) {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) { fn(t, newBackendEnv(t, store, "fs")) })
		})
	}

	run("clients send the file to Hive", func(t *testing.T, e *backendEnv) {
		e.expect(http.StatusMethodNotAllowed, http.MethodPost, e.path("/uploads"), "root-tok", map[string]any{"filename": "a", "size_bytes": 1})
		e.expect(http.StatusMethodNotAllowed, http.MethodPost, e.path("/uploads/upl_1/commit"), "root-tok", map[string]any{})
	})

	run("refused files leave nothing", func(t *testing.T, e *backendEnv) {
		for _, c := range []struct {
			name, data string
			want       int
		}{{"f", "", 422}, {"..", "x", 422}, {"f", strings.Repeat("x", domain.DefaultMaxAttachmentBytes+1), 413}} {
			if code, out := e.upload("root-tok", e.doc, c.name, "", c.data, map[string]string{"filename": c.name}); code != c.want {
				t.Errorf("%q with %d bytes = %d %s", c.name, len(c.data), code, out)
			}
		}
		e.wantKept()
		for range domain.MaxDocumentAttachments {
			e.attach("f", "", "x")
		}
		if code, out := e.upload("root-tok", e.doc, "f", "", "x", nil); code != http.StatusConflict {
			t.Errorf("one too many = %d %s", code, out)
		}
		if n := len(e.kept()); n != domain.MaxDocumentAttachments { // without the sweeper
			t.Errorf("%d files", n)
		}
	})

	run("a crash leaves nothing", func(t *testing.T, e *backendEnv) {
		// Nobody knows whether the transaction was committed.
		e.serve(failingCreate{e.store, errors.New("connection lost")})
		if code, _ := e.upload("root-tok", e.doc, "f", "", "x", nil); code != http.StatusInternalServerError {
			t.Errorf("upload = %d", code)
		}
		if n := len(e.kept()); n != 1 {
			t.Fatalf("%d files", n)
		}
		e.sweep(30 * time.Minute)
		if n := len(e.kept()); n != 1 {
			t.Errorf("%d files: removed while an upload could still be running", n)
		}
		// As if it had ended during the write.
		name := filepath.Join(e.dir, e.kept()[0])
		if err := os.Rename(name, name+".tmp"); err != nil {
			t.Fatal(err)
		}
		e.sweep(2 * time.Hour)
		e.wantKept()
	})

	run("lost and damaged files", func(t *testing.T, e *backendEnv) {
		a := e.attach("f", "text/plain", "hello")
		name := filepath.Join(e.dir, "files", a.GetId())
		if err := os.WriteFile(name, []byte("hel"), 0o600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			code, h, body := e.get(a.GetId(), "")
			if code != http.StatusServiceUnavailable || h.Get("ETag") != "" || strings.Contains(body, e.dir) || strings.Contains(body, "files/") {
				t.Errorf("download = %d %s", code, body)
			}
			_ = os.Remove(name)
		}
		// It can still be deleted.
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+a.GetId()), "root-tok", nil)
		e.sweep(time.Second)
	})

	run("a full disk", func(t *testing.T, e *backendEnv) {
		if err := os.Remove(filepath.Join(e.dir, "files")); err != nil {
			t.Fatal(err)
		}
		code, out := e.upload("root-tok", e.doc, "f", "", "x", nil)
		if code != http.StatusServiceUnavailable || strings.Contains(string(out), "files/") {
			t.Errorf("upload = %d %s", code, out)
		}
		if got := strings.TrimSpace(string(e.expect(http.StatusOK, http.MethodGet, e.path(""), "root-tok", nil))); got != "{}" {
			t.Errorf("list = %s", got)
		}
	})

	run("other backends' files", func(t *testing.T, e *backendEnv) {
		ctx := context.Background()
		files, direct := e.objects, e.uploadEnv
		inFS := e.attach("fs.txt", "text/plain", "in fs")

		// The same Hive with an object storage.
		e.objects = NewAttachmentObjects(newUploadEnvStorage(t, e.s3.URL), nil)
		e.serve(e.store)
		inS3 := direct.attach("s3.txt", "text/plain", "in s3")
		pending := e.init("p", "", 1)
		e.expect(http.StatusServiceUnavailable, http.MethodGet, e.path("/"+inFS.GetId()), "root-tok", nil)

		// Without one: files in the database always work.
		e.objects = nil
		e.serve(e.store)
		inDB := e.attach("db.txt", "text/plain", "in db")
		e.expect(http.StatusServiceUnavailable, http.MethodGet, e.path("/"+inFS.GetId()), "root-tok", nil)

		e.objects = files
		e.serve(e.store)
		for id, want := range map[string]string{inFS.GetId(): "in fs", inDB.GetId(): "in db"} {
			if code, _, body := e.get(id, ""); code != http.StatusOK || body != want {
				t.Errorf("download = %d %q, want %q", code, body, want)
			}
		}
		e.expect(http.StatusServiceUnavailable, http.MethodGet, e.path("/"+inS3.GetId()), "root-tok", nil)

		// Deletions wait for their storage.
		if err := e.store.DeleteDocument(ctx, e.doc, nil, domain.ActorNamed("ann")); err != nil {
			t.Fatal(err)
		}
		e.sweep(2 * time.Hour)
		e.wantKept()
		if n := len(e.s3.Keys()); n != 1 {
			t.Errorf("objects = %v", e.s3.Keys())
		}
		e.objects = NewAttachmentObjects(newUploadEnvStorage(t, e.s3.URL), nil)
		e.sweep(4 * time.Hour)
		e.wantKeys()
		if _, err := e.store.GetAttachmentUpload(ctx, e.doc, pending.GetUploadId()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("pending upload = %v", err)
		}
	})

	run("MCP tools", func(t *testing.T, e *backendEnv) {
		deps := MCPDeps{Store: guardMemoryWrites(e.store), AttachmentObjects: e.objects}
		doc, err := e.store.GetDocument(context.Background(), e.doc)
		if err != nil {
			t.Fatal(err)
		}
		tool := func(fn func(context.Context, MCPDeps, *domain.Document, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) *mcp.CallToolResult {
			req := mcp.CallToolRequest{}
			req.Params.Arguments = args
			res, err := fn(context.Background(), deps, doc, req)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		var info attachmentInfoResponse
		unmarshalResult(t, tool(uploadAttachmentTool, map[string]any{"filename": "f", "content": "héllo"}), &info)
		e.wantKept("files/" + info.ID)
		var got attachmentContentResponse
		unmarshalResult(t, tool(getAttachmentTool, map[string]any{"attachment_id": info.ID}), &got)
		if got.Content != "héllo" || got.Encoding != "text" || got.SHA256 == "" {
			t.Errorf("got = %+v", got)
		}
		if res := tool(deleteAttachmentTool, map[string]any{"attachment_id": info.ID}); res.IsError {
			t.Errorf("delete = %s", resultText(t, res))
		}
		e.sweep(time.Second)
		e.wantKept()
	})
}
