// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/infra/s3/s3test"
)

// TestDirectObjectUploadContract has the standalone daemon keep attachments in
// an object storage, on the database of HIVE_DB.
func TestDirectObjectUploadContract(t *testing.T) {
	store := s3test.New(t)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte(s3test.SecretKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{
		"--attachment-s3-endpoint", store.URL, "--attachment-s3-bucket", s3test.Bucket, "--attachment-s3-prefix", "fort",
		"--attachment-s3-access-key-id", s3test.AccessKey, "--attachment-s3-secret-key-file", secret, "--attachment-s3-if-none-match",
	}})
	c := h.Client
	role, err := c.CreateRole(ctx(), "attachment-role", "")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := c.CreateRoleDocument(ctx(), role.ID, "Guide", "text")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "attachment-marker-"
	data := []byte(strings.Repeat(marker, 10<<20/len(marker)))
	a, err := c.UploadDocumentAttachment(ctx(), doc.ID, client.AttachmentUpload{Filename: "notes.md", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DownloadDocumentAttachment(ctx(), doc.ID, a.GetId())
	if err != nil || !bytes.Equal(got.Data, data) || got.Filename != "notes.md" || !strings.HasPrefix(got.ContentType, "text/markdown") {
		t.Fatalf("download = %v", err)
	}
	for _, r := range store.Requests() {
		if !r.Presigned && r.Sent > 4096 {
			t.Errorf("the daemon read %d bytes of %s", r.Sent, r.Key)
		}
	}
	err = filepath.WalkDir(h.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("%s has bytes of the attachment", path)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	if _, err := c.UploadDocumentAttachment(ctx(), doc.ID, client.AttachmentUpload{Filename: "f", Data: make([]byte, 10<<20+1)}); !errors.Is(err, client.ErrTooLarge) {
		t.Errorf("upload over the limit = %v", err)
	}
	if err := c.DeleteRole(ctx(), role.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(15 * time.Second); len(store.Keys()) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("objects after deleting the owner = %v", store.Keys())
		}
	}
}

// TestAttachmentBackendFilesystem has the standalone daemon keep attachments
// in files, on the database of HIVE_DB.
func TestAttachmentBackendFilesystem(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "attachments")
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{"--attachment-storage", "fs", "--attachment-dir", dir}})
	c := h.Client
	files := func() []string {
		names, err := filepath.Glob(filepath.Join(dir, "*", "*"))
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	role, err := c.CreateRole(ctx(), "attachment-role", "")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := c.CreateRoleDocument(ctx(), role.ID, "Guide", "text")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Repeat("0123456789", 1<<20))
	var ids []string
	for range 2 {
		a, err := c.UploadDocumentAttachment(ctx(), doc.ID, client.AttachmentUpload{Filename: "notes.md", Data: data})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.GetId())
	}
	got, err := c.DownloadDocumentAttachment(ctx(), doc.ID, ids[0])
	if err != nil || !bytes.Equal(got.Data, data) || got.Filename != "notes.md" || got.SHA256 == "" {
		t.Fatalf("download = %v", err)
	}
	if n := len(files()); n != 2 {
		t.Errorf("files = %v", files())
	}
	wait := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); len(files()) != n; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("files = %v, want %d", files(), n)
			}
		}
	}
	if err := c.DeleteDocumentAttachment(ctx(), doc.ID, ids[0]); err != nil {
		t.Fatal(err)
	}
	wait(1)
	if err := c.DeleteRole(ctx(), role.ID); err != nil {
		t.Fatal(err)
	}
	wait(0)
}
