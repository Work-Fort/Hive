// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func attachment(id, doc, name string, data []byte) *domain.DocumentAttachmentData {
	return &domain.DocumentAttachmentData{
		DocumentAttachment: domain.DocumentAttachment{ID: id, DocumentID: doc, Filename: name, CreatedBy: "ann"}, Data: data,
	}
}

func attachmentIDs(t *testing.T, s *Store, doc string) string {
	t.Helper()
	list, err := s.ListDocumentAttachments(context.Background(), doc)
	mustDo(t, err)
	ids := []string{}
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	return fmt.Sprint(ids)
}

func TestDocumentAttachments(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("ann")))
	}

	// Every byte value survives the round trip.
	data := make([]byte, 0, 1024)
	for i := range 1024 {
		data = append(data, byte(i))
	}
	a := attachment("att_b", "mem", "../dir/blob.bin", data)
	mustDo(t, s.CreateDocumentAttachment(ctx, a))
	got, err := s.GetDocumentAttachment(ctx, "mem", "att_b")
	mustDo(t, err)
	if !bytes.Equal(got.Data, data) || got.Filename != "blob.bin" || got.ContentType != "application/octet-stream" ||
		got.SizeBytes != 1024 || got.SHA256 != "785b0751fc2c53dc14a4ce3d800e69ef9ce1009eb327ccf458afe09c242c26c9" ||
		got.CreatedBy != "ann" || !got.CreatedAt.Equal(a.CreatedAt) || time.Since(got.CreatedAt).Abs() > time.Hour {
		t.Errorf("attachment = %+v", got.DocumentAttachment)
	}

	// Oldest first, then by ID.
	for _, o := range []struct {
		id  string
		ago time.Duration
	}{{"att_z", time.Hour}, {"att_y", time.Hour}, {"att_old", 2 * time.Hour}} {
		n := attachment(o.id, "mem", "n.txt", []byte("n"))
		n.CreatedAt = a.CreatedAt.Add(-o.ago)
		mustDo(t, s.CreateDocumentAttachment(ctx, n))
	}
	if ids := attachmentIDs(t, s, "mem"); ids != "[att_old att_y att_z att_b]" {
		t.Errorf("list = %s", ids)
	}
	if ids := attachmentIDs(t, s, "team"); ids != "[]" {
		t.Errorf("other document's list = %s", ids)
	}

	// Reads and deletes are scoped to the document.
	if _, err := s.GetDocumentAttachment(ctx, "team", "att_b"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get through another document = %v", err)
	}
	if err := s.DeleteDocumentAttachment(ctx, "team", "att_b"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete through another document = %v", err)
	}
	mustDo(t, s.DeleteDocumentAttachment(ctx, "mem", "att_b"))
	if _, err := s.GetDocumentAttachment(ctx, "mem", "att_b"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get after delete = %v", err)
	}

	if err := s.CreateDocumentAttachment(ctx, attachment("att_n", "none", "a", []byte("x"))); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown document = %v", err)
	}
	if err := s.CreateDocumentAttachment(ctx, attachment("att_e", "mem", "a", nil)); !errors.Is(err, domain.ErrInvalidAttachment) {
		t.Errorf("empty file = %v", err)
	}
}

// TestDocumentAttachments_Cascade deletes each kind of document, and an owner
// of documents, and expects their attachments to go too.
func TestDocumentAttachments_Cascade(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann := domain.ActorNamed("ann")
	rows := func() (n int) {
		t.Helper()
		mustDo(t, s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM document_attachments").Scan(&n))
		return n
	}
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, ann), s.CreateDocumentAttachment(ctx, attachment("att_"+d.ID, d.ID, "a", []byte("x"))))
	}
	want := len(revisionDocs())
	for _, id := range []string{"mem", "team", "proj", "org"} {
		mustDo(t, s.DeleteDocument(ctx, id, nil, ann))
		if want--; rows() != want {
			t.Errorf("attachments after deleting %s = %d, want %d", id, rows(), want)
		}
	}
	mustDo(t, s.DeleteRole(ctx, "r1", ann))
	if want--; rows() != want {
		t.Errorf("attachments after deleting the role = %d, want %d", rows(), want)
	}
}

func TestDocumentAttachments_Limits(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("ann")))
	}

	// Concurrent uploads cannot pass the count together.
	const extra = 5
	errs := make([]error, domain.MaxDocumentAttachments+extra)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			errs[i] = s.CreateDocumentAttachment(ctx, attachment(fmt.Sprintf("att_%d", i), "mem", "a", []byte("x")))
		})
	}
	wg.Wait()
	refused := 0
	for _, err := range errs {
		if errors.Is(err, domain.ErrAttachmentLimit) {
			refused++
		} else if err != nil {
			t.Error(err)
		}
	}
	if refused != extra {
		t.Errorf("refused %d of %d uploads, want %d", refused, len(errs), extra)
	}

	// The total: fill it exactly, then one byte more.
	big := make([]byte, domain.MaxDocumentAttachmentBytes/2)
	mustDo(t, s.CreateDocumentAttachment(ctx, attachment("att_b1", "team", "a", big)),
		s.CreateDocumentAttachment(ctx, attachment("att_b2", "team", "a", big)))
	if err := s.CreateDocumentAttachment(ctx, attachment("att_b3", "team", "a", []byte("x"))); !errors.Is(err, domain.ErrAttachmentLimit) {
		t.Errorf("over the total = %v", err)
	}
	mustDo(t, s.DeleteDocumentAttachment(ctx, "team", "att_b1"), s.CreateDocumentAttachment(ctx, attachment("att_b3", "team", "a", []byte("x"))))
}
