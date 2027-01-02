// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestDirectAttachmentClient uploads to and downloads from an object storage on
// the same host as Hive, where net/http would send the token along.
func TestDirectAttachmentClient(t *testing.T) {
	storageStatus, commitFailures, forms := http.StatusOK, 0, 0
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token was sent to the storage")
		}
		if storageStatus != http.StatusOK {
			w.WriteHeader(storageStatus)
			return
		}
		if r.Method == http.MethodPut {
			data, _ := io.ReadAll(r.Body)
			if string(data) != "%PDF-x" || r.ContentLength != 6 || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("PUT %q %v", data, r.Header)
			}
			return
		}
		w.Header().Set("ETag", `"not-a-digest"`)
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="a.pdf"`)
		_, _ = io.WriteString(w, "%PDF-x")
	}))
	defer storage.Close()
	hive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/documents/d/attachments/uploads":
			if s := string(body); !strings.Contains(s, `"application/pdf"`) || !strings.Contains(s, `"6"`) {
				t.Errorf("init = %s", s)
			}
			_, _ = io.WriteString(w, `{"upload_id":"upl_1","upload_url":"`+storage.URL+`/k?X-Amz-Signature=secret","method":"PUT","headers":{"Content-Length":"6","Content-Type":"application/octet-stream","If-None-Match":"*"}}`)
		case "POST /v1/documents/d/attachments/uploads/upl_1/commit":
			if commitFailures > 0 {
				commitFailures--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"id":"att_1","size_bytes":"6"}`)
		case "GET /v1/documents/d/attachments/att_1":
			http.Redirect(w, r, storage.URL+"/k?X-Amz-Signature=secret", http.StatusTemporaryRedirect)
		case "POST /v1/documents/denied/attachments/uploads":
			w.WriteHeader(http.StatusForbidden)
		case "POST /v1/documents/old/attachments/uploads":
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			forms++
			_, _ = io.WriteString(w, `{"id":"att_form"}`)
		}
	}))
	defer hive.Close()
	c := New(hive.URL, "tok")
	ctx := context.Background()
	file := AttachmentUpload{Filename: "a.pdf", Data: []byte("%PDF-x")}

	commitFailures = 1 // sent again
	if a, err := c.UploadDocumentAttachment(ctx, "d", file); err != nil || a.GetId() != "att_1" {
		t.Errorf("upload = %v, %v", a, err)
	}
	got, err := c.DownloadDocumentAttachment(ctx, "d", "att_1")
	if err != nil || string(got.Data) != "%PDF-x" || got.Filename != "a.pdf" || got.ContentType != "application/pdf" || got.SHA256 != "" {
		t.Errorf("download = %+v, %v", got, err)
	}
	if _, err := c.UploadDocumentAttachment(ctx, "denied", file); !errors.Is(err, ErrForbidden) || forms != 0 {
		t.Errorf("denied upload = %v, %d forms", err, forms)
	}
	if a, err := c.UploadDocumentAttachment(ctx, "old", file); err != nil || a.GetId() != "att_form" || forms != 1 {
		t.Errorf("upload to an older Hive = %v, %v", a, err)
	}

	storageStatus = http.StatusForbidden
	_, upErr := c.UploadDocumentAttachment(ctx, "d", file)
	_, downErr := c.DownloadDocumentAttachment(ctx, "d", "att_1")
	storage.Close()
	_, goneErr := c.DownloadDocumentAttachment(ctx, "d", "att_1")
	for _, err := range []error{upErr, downErr, goneErr} {
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("failing storage = %v", err)
		}
	}
}
