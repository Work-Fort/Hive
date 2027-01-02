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

func attachmentUpload(id, doc string, expires time.Time) *domain.AttachmentUpload {
	return &domain.AttachmentUpload{ID: id, DocumentID: doc, OwnerActor: "ann", Filename: "a.txt", SizeBytes: 5, StagingKey: "pending/" + id, ExpiresAt: expires}
}

// storeObject commits an upload to doc as attachment id.
func storeObject(t *testing.T, s *Store, id, doc string) {
	t.Helper()
	ctx := context.Background()
	later := time.Now().Add(time.Hour)
	mustDo(t, s.CreateAttachmentUpload(ctx, attachmentUpload("upl_"+id, doc, later)),
		s.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: domain.PromotionDeletionID(id), StorageKey: "blobs/" + id}, later),
		s.CommitAttachmentUpload(ctx, "upl_"+id, &domain.DocumentAttachment{ID: id, DocumentID: doc, Filename: "a.txt", ContentType: "text/plain", SizeBytes: 5, StorageKey: "blobs/" + id}))
}

func TestAttachmentUploads(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("ann")))
	}
	now := time.Now()
	u := attachmentUpload("upl_1", "mem", now.Add(time.Hour))
	u.Filename, u.SHA256 = "../x.md", fmt.Sprintf("%064d", 0)
	mustDo(t, s.CreateAttachmentUpload(ctx, u))
	got, err := s.GetAttachmentUpload(ctx, "mem", "upl_1")
	mustDo(t, err)
	if *got != *u || got.Filename != "x.md" || got.ContentType != "text/markdown; charset=utf-8" || got.State != domain.UploadPending {
		t.Errorf("upload = %+v, want %+v", got, u)
	}
	if _, err := s.GetAttachmentUpload(ctx, "team", "upl_1"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("upload of another document = %v", err)
	}
	if err := s.CreateAttachmentUpload(ctx, attachmentUpload("upl_n", "none", now)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("upload to an unknown document = %v", err)
	}

	// Without its queued deletion, or once that has started, nothing is committed.
	a := &domain.DocumentAttachment{ID: "att_1", DocumentID: "mem", Filename: "x.md", ContentType: "a/b", SizeBytes: 5, CreatedBy: "ann", StorageKey: "blobs/att_1"}
	if err := s.CommitAttachmentUpload(ctx, "upl_1", a); !errors.Is(err, domain.ErrUploadExpired) {
		t.Errorf("commit without a queued deletion = %v", err)
	}
	queue := func(id string) {
		t.Helper()
		mustDo(t, s.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: domain.PromotionDeletionID(id), StorageKey: "blobs/" + id}, now))
	}
	queue("att_1")
	if d, err := s.ClaimObjectDeletions(ctx, now, now.Add(time.Minute), 10); err != nil || len(d) != 1 || d[0].StorageKey != "blobs/att_1" || d[0].SizeBytes != 0 || d[0].Attempts != 1 {
		t.Errorf("claimed = %+v, %v", d, err)
	}
	if err := s.CommitAttachmentUpload(ctx, "upl_1", a); !errors.Is(err, domain.ErrUploadExpired) {
		t.Errorf("commit of an object being deleted = %v", err)
	}
	if got, err := s.GetAttachmentUpload(ctx, "mem", "upl_1"); err != nil || got.State != domain.UploadPending || attachmentIDs(t, s, "mem") != "[]" {
		t.Errorf("a refused commit left %+v, %v", got, err)
	}
	mustDo(t, s.FinishObjectDeletion(ctx, domain.PromotionDeletionID("att_1")))

	queue("att_1")
	mustDo(t, s.CommitAttachmentUpload(ctx, "upl_1", a))
	stored, err := s.GetDocumentAttachment(ctx, "mem", "att_1")
	mustDo(t, err)
	stored.CreatedAt = stored.CreatedAt.UTC()
	if stored.DocumentAttachment != *a || stored.Data != nil {
		t.Errorf("attachment = %+v, want %+v", stored, a)
	}
	queue("att_2")
	a2 := *a
	a2.ID = "att_2"
	if err := s.CommitAttachmentUpload(ctx, "upl_1", &a2); !errors.Is(err, domain.ErrUploadExpired) {
		t.Errorf("second commit = %v", err)
	}
	mustDo(t, s.FinishObjectDeletion(ctx, domain.PromotionDeletionID("att_2")))

	// The states an upload goes through, and who sees it when.
	mustDo(t, s.CreateAttachmentUpload(ctx, attachmentUpload("upl_2", "mem", now.Add(time.Hour))),
		s.CreateAttachmentUpload(ctx, attachmentUpload("upl_3", "mem", now.Add(3*time.Hour))), s.AbandonAttachmentUpload(ctx, "upl_1"))
	expired := func(at time.Time) string {
		t.Helper()
		list, err := s.ExpireAttachmentUploads(ctx, at, 10)
		mustDo(t, err)
		out := ""
		for _, u := range list {
			out += u.ID + ":" + string(u.State) + " "
		}
		return out
	}
	if got := expired(now); got != "" {
		t.Errorf("expired now = %s", got)
	}
	if got := expired(now.Add(2 * time.Hour)); got != "upl_1:committed upl_2:expired " {
		t.Errorf("expired later = %s", got)
	}
	mustDo(t, s.SettleAttachmentUpload(ctx, "upl_1"), s.PostponeAttachmentUpload(ctx, "upl_2", now.Add(5*time.Hour)), s.DeleteAttachmentUpload(ctx, "upl_3"))
	if got := expired(now.Add(2 * time.Hour)); got != "upl_1:settled " {
		t.Errorf("expired after postponing = %s", got)
	}
	mustDo(t, s.DeleteAttachmentUpload(ctx, "upl_1"))
	// A pending upload isn't deleted.
	if got := expired(now.Add(6 * time.Hour)); got != "upl_3:expired upl_2:expired " {
		t.Errorf("expired at the end = %s", got)
	}
	mustDo(t, s.CreateAttachmentUpload(ctx, attachmentUpload("upl_4", "mem", now.Add(time.Hour))), s.AbandonAttachmentUpload(ctx, "upl_4"))
	if got := expired(time.Now()); got != "upl_4:expired " {
		t.Errorf("abandoned = %s", got)
	}
}

// TestObjectDeletions_Cascade deletes attachments in every way there is, and
// expects each object in the queue once.
func TestObjectDeletions_Cascade(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann := domain.ActorNamed("ann")
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, ann))
		storeObject(t, s, "att_"+d.ID, d.ID)
	}
	storeObject(t, s, "att_single", "mem")
	mustDo(t, s.CreateDocumentAttachment(ctx, attachment("att_db", "mem", "a", []byte("x")))) // has no object
	for _, step := range []struct {
		what string
		do   func() error
		want string
	}{
		{"attachment", func() error { return s.DeleteDocumentAttachment(ctx, "mem", "att_single") }, "[blobs/att_single]"},
		{"document", func() error { return s.DeleteDocument(ctx, "org", nil, ann) }, "[blobs/att_org]"},
		{"role", func() error { return s.DeleteRole(ctx, "r1", ann) }, "[blobs/att_role]"},
		{"project", func() error { return s.DeleteProject(ctx, "p1", ann) }, "[blobs/att_proj]"},
		{"agent", func() error { return s.DeleteAgent(ctx, "a1", ann) }, "[blobs/att_mem]"},
		{"team memory", func() error { return s.DeleteDocument(ctx, "team", nil, ann) }, "[blobs/att_team]"},
	} {
		mustDo(t, step.do())
		now := time.Now()
		claimed, err := s.ClaimObjectDeletions(ctx, now, now.Add(time.Hour), 10)
		mustDo(t, err)
		keys := []string{}
		for _, d := range claimed {
			keys = append(keys, d.StorageKey)
			if d.SizeBytes != 5 {
				t.Errorf("%s: size = %d", step.what, d.SizeBytes)
			}
			mustDo(t, s.FinishObjectDeletion(ctx, d.ID))
		}
		if fmt.Sprint(keys) != step.want {
			t.Errorf("deleting the %s queued %v, want %s", step.what, keys, step.want)
		}
	}
}

func TestObjectDeletions_Claims(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	now := time.Now()
	const n = 30
	for i := range n {
		mustDo(t, s.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: fmt.Sprintf("odel_%d", i), StorageKey: "k", SizeBytes: 1}, now))
	}
	mustDo(t, s.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: "odel_later", StorageKey: "k"}, now.Add(time.Hour)))
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			claimed, err := s.ClaimObjectDeletions(ctx, now, now.Add(2*time.Minute), n)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, d := range claimed {
				seen[d.ID]++
			}
		})
	}
	wg.Wait()
	if len(seen) != n {
		t.Errorf("claimed %d deletions, want %d", len(seen), n)
	}
	for id, times := range seen {
		if times != 1 {
			t.Errorf("%s was claimed %d times", id, times)
		}
	}
	mustDo(t, s.FailObjectDeletion(ctx, "odel_1", "why"), s.FinishObjectDeletion(ctx, "odel_2"))
	again, err := s.ClaimObjectDeletions(ctx, now.Add(3*time.Minute), now.Add(time.Hour), 2*n)
	mustDo(t, err)
	if len(again) != n-1 {
		t.Errorf("due again = %d, want %d", len(again), n-1)
	}
	for _, d := range again {
		if d.Attempts != 2 || (d.LastError == "why") != (d.ID == "odel_1") {
			t.Errorf("due again = %+v", d)
		}
	}
}

// TestMigration076 keeps the files in the database through the migration in
// both directions.
func TestMigration076(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("ann")))
	}
	a := attachment("att_db", "mem", "a.bin", []byte("\x00\xffdata"))
	mustDo(t, s.CreateDocumentAttachment(ctx, a))
	storeObject(t, s, "att_obj", "mem")
	mustDo(t, migrateDownTo(s, 75))
	var n int
	mustDo(t, s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM document_attachments").Scan(&n))
	if n != 1 {
		t.Errorf("attachments after the way down = %d, want that in the database", n)
	}
	mustDo(t, migrateUp(s))
	got, err := s.GetDocumentAttachment(ctx, "mem", "att_db")
	mustDo(t, err)
	got.CreatedAt = got.CreatedAt.UTC()
	if !bytes.Equal(got.Data, a.Data) || got.DocumentAttachment != a.DocumentAttachment {
		t.Errorf("attachment = %+v, want %+v", got, a)
	}
	// The new schema works, cascade and trigger included.
	storeObject(t, s, "att_new", "mem")
	mustDo(t, s.DeleteDocument(ctx, "mem", nil, domain.ActorNamed("ann")))
	if d, err := s.ClaimObjectDeletions(ctx, time.Now(), time.Now(), 10); err != nil || len(d) != 1 || d[0].StorageKey != "blobs/att_new" {
		t.Errorf("queue = %+v, %v", d, err)
	}
}
