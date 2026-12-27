// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// TestDocumentAttachments sends files through the real server, with its
// timeouts, size limit and connection handling.
func TestDocumentAttachments(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	role, err := c.CreateRole(ctx(), "attachment-role", "")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := c.CreateRoleDocument(ctx(), role.ID, "Guide", "text")
	if err != nil {
		t.Fatal(err)
	}

	// The largest file, with every byte value.
	data := make([]byte, 10<<20)
	for i := range data {
		data[i] = byte(i * 7)
	}
	a, err := c.UploadDocumentAttachment(ctx(), doc.ID, client.AttachmentUpload{Filename: "dir/Größe.bin", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DownloadDocumentAttachment(ctx(), doc.ID, a.GetId())
	if err != nil || !bytes.Equal(got.Data, data) || got.Filename != "Größe.bin" || got.SHA256 != a.GetSha256() {
		t.Errorf("download: %d bytes, %q, %v", len(got.Data), got.Filename, err)
	}

	for size, want := range map[int]error{10<<20 + 1: client.ErrTooLarge, 30 << 20: client.ErrTooLarge, 0: client.ErrUnprocessable} {
		_, err := c.UploadDocumentAttachment(ctx(), doc.ID, client.AttachmentUpload{Filename: "f", Data: make([]byte, size)})
		if !errors.Is(err, want) {
			t.Errorf("upload of %d bytes = %v, want %v", size, err, want)
		}
	}

	list, err := c.ListDocumentAttachments(ctx(), doc.ID)
	if err != nil || len(list) != 1 || list[0].GetId() != a.GetId() || !strings.HasPrefix(a.GetId(), "att_") {
		t.Errorf("list = %v, %v", list, err)
	}
	if err := c.DeleteDocumentAttachment(ctx(), doc.ID, a.GetId()); err != nil {
		t.Error(err)
	}
	if _, err := c.DownloadDocumentAttachment(ctx(), doc.ID, a.GetId()); !errors.Is(err, client.ErrNotFound) {
		t.Errorf("download after delete = %v", err)
	}
}
