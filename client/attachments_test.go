// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAttachmentClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /v1/documents/doc%201/attachments":
			_, _ = io.WriteString(w, `{"attachments":[{"id":"att_1","filename":"a","size_bytes":"3"}]}`)
		case "GET /v1/documents/none/attachments":
			_, _ = io.WriteString(w, `{}`)
		case "POST /v1/documents/doc%201/attachments":
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(f)
			if string(data) != "a\x00b" || r.FormValue("filename") != "é\".txt" || r.FormValue("content_type") != "text/plain" {
				t.Errorf("upload = %q %v", data, r.Form)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"att_1","size_bytes":"3","created_at":"2026-12-27T00:00:00Z"}`)
		case "POST /v1/documents/full/attachments":
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(w, `{"status":413,"detail":"too large"}`)
		case "GET /v1/documents/doc%201/attachments/att_1":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("ETag", `"abc"`)
			w.Header().Set("Content-Disposition", `attachment; filename="_.txt"; filename*=UTF-8''%C3%A9.txt`)
			_, _ = io.WriteString(w, "a\x00b")
		case "DELETE /v1/documents/doc%201/attachments/att_1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, ctx := New(srv.URL, "tok"), context.Background()

	list, err := c.ListDocumentAttachments(ctx, "doc 1")
	if err != nil || len(list) != 1 || list[0].GetSizeBytes() != 3 {
		t.Errorf("list = %v, %v", list, err)
	}
	if list, err := c.ListDocumentAttachments(ctx, "none"); err != nil || len(list) != 0 {
		t.Errorf("empty list = %v, %v", list, err)
	}
	a, err := c.UploadDocumentAttachment(ctx, "doc 1", AttachmentUpload{Filename: "é\".txt", ContentType: "text/plain", Data: []byte("a\x00b")})
	if err != nil || a.GetId() != "att_1" || a.GetCreatedAt() == nil {
		t.Errorf("upload = %v, %v", a, err)
	}
	// The refusal of a large file arrives as such, not as a broken connection.
	if _, err := c.UploadDocumentAttachment(ctx, "full", AttachmentUpload{Filename: "a", Data: make([]byte, 20<<20)}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large = %v", err)
	}
	d, err := c.DownloadDocumentAttachment(ctx, "doc 1", "att_1")
	if err != nil || string(d.Data) != "a\x00b" || d.Filename != "é.txt" || d.ContentType != "text/plain" || d.SHA256 != "abc" {
		t.Errorf("download = %+v, %v", d, err)
	}
	if _, err := c.DownloadDocumentAttachment(ctx, "doc 1", "att_2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	if err := c.DeleteDocumentAttachment(ctx, "doc 1", "att_1"); err != nil {
		t.Error(err)
	}
}
