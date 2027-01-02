// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// uploadGrace is how long an upload can still be committed after its URL
	// stopped working. A transfer that began before that ends within it, so the
	// sweeper doesn't miss its object.
	uploadGrace = 15 * time.Minute
	// promotionGrace is when the object of a commit that was interrupted is
	// deleted. A commit takes seconds.
	promotionGrace = time.Hour
	// objectRetry is when a failed cleanup is tried again. It is longer than a
	// sweeper needs for objectSweepBatch objects.
	objectRetry = 5 * time.Minute
	// objectSweepBatch is how many rows the sweeper takes at a time.
	objectSweepBatch = 20

	// uploadRate is how many uploads a caller may start per uploadRateWindow.
	uploadRate       = 120
	uploadRateWindow = time.Minute
)

// errUploadRate is returned when a caller starts too many uploads.
var errUploadRate = errors.New("too many uploads were started: try again in a minute")

// errDirectUploadOnly refuses a file that would pass through Hive.
var errDirectUploadOnly = errors.New("this server keeps attachments in an object storage: start a direct upload at /v1/documents/{id}/attachments/uploads, or use 'hive memory attachments add' or 'hive docs attachments add'")

// AttachmentObjects keeps attachments outside the database: in an object
// storage, with which clients transfer the files themselves, or in files that
// Hive reads and writes. Nil: attachments are in the database.
type AttachmentObjects struct {
	blobs   domain.BlobStorage   // storage or files
	storage domain.ObjectStorage // nil with files
	files   domain.FileStorage   // nil with storage
	quota   domain.AttachmentQuota

	mu      sync.Mutex
	window  time.Time
	started map[string]int // uploads of a caller since window
}

// NewAttachmentObjects returns an AttachmentObjects for an object storage.
// quota may be nil.
func NewAttachmentObjects(storage domain.ObjectStorage, quota domain.AttachmentQuota) *AttachmentObjects {
	if quota == nil {
		quota = noQuota{}
	}
	return &AttachmentObjects{blobs: storage, storage: storage, quota: quota}
}

// NewAttachmentFiles returns an AttachmentObjects for files of Hive itself.
func NewAttachmentFiles(files domain.FileStorage) *AttachmentObjects {
	return &AttachmentObjects{blobs: files, files: files, quota: noQuota{}}
}

// direct reports whether clients transfer the files themselves. It accepts nil.
func (o *AttachmentObjects) direct() bool { return o != nil && o.storage != nil }

// create stores a, which has its ID, and its file.
func (o *AttachmentObjects) create(ctx context.Context, store domain.Store, a *domain.DocumentAttachmentData) error {
	if o == nil {
		return store.CreateDocumentAttachment(ctx, a)
	}
	if o.direct() {
		return errDirectUploadOnly
	}
	if err := a.Prepare(); err != nil {
		return err
	}
	a.StorageKey = o.files.BlobKey(a.ID)
	// Queued before the file exists and dropped with the attachment: whatever
	// happens in between, the sweeper removes the file.
	deletion := &domain.ObjectDeletion{ID: domain.PromotionDeletionID(a.ID), StorageKey: a.StorageKey}
	if err := store.QueueObjectDeletion(ctx, deletion, time.Now().Add(promotionGrace)); err != nil {
		return err
	}
	if err := o.files.Write(ctx, a.StorageKey, a.Data); err != nil {
		return err
	}
	err := store.CreateDocumentAttachment(ctx, a)
	if errors.Is(err, domain.ErrAttachmentLimit) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrMemoryDisabled) {
		// Certainly not stored, so refused files don't fill the disk until the
		// sweeper comes. After other errors it may be.
		o.discard(context.WithoutCancel(ctx), store, deletion)
	}
	return err
}

func (o *AttachmentObjects) discard(ctx context.Context, store domain.Store, d *domain.ObjectDeletion) {
	err := o.blobs.Delete(ctx, d.StorageKey)
	if err == nil {
		err = store.FinishObjectDeletion(ctx, d.ID)
	}
	if err != nil {
		log.Warn("attachment: could not remove a refused file, the sweeper tries again", "deletion_id", d.ID, "err", err)
	}
}

// open returns the file of a, which has a StorageKey. The caller closes it.
func (o *AttachmentObjects) open(ctx context.Context, a *domain.DocumentAttachment) (io.ReadCloser, error) {
	f, size, err := o.files.Open(ctx, a.StorageKey)
	if err != nil {
		return nil, err
	}
	if size != a.SizeBytes {
		f.Close()
		return nil, fmt.Errorf("%w: the file of attachment %s has %d bytes instead of %d", domain.ErrObjectStorage, a.ID, size, a.SizeBytes)
	}
	return f, nil
}

type noQuota struct{}

func (noQuota) Reserve(context.Context, string, int64) error { return nil }
func (noQuota) Commit(context.Context, string, int64) error  { return nil }
func (noQuota) Release(context.Context, string) error        { return nil }
func (noQuota) Delete(context.Context, int64) error          { return nil }

// allow counts an upload that actor starts. It is false over the rate.
func (o *AttachmentObjects) allow(actor string, now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if now.Sub(o.window) >= uploadRateWindow {
		o.window, o.started = now, map[string]int{}
	}
	o.started[actor]++
	return o.started[actor] <= uploadRate
}

// start begins an upload of u to doc for the caller, who must be authorized to
// change doc.
func (o *AttachmentObjects) start(ctx context.Context, store domain.Store, doc *domain.Document, u *domain.AttachmentUpload, limit int64) (*domain.PresignedUpload, error) {
	if err := domain.CheckAttachmentSize(u.SizeBytes, limit); err != nil {
		return nil, err
	}
	if err := u.Prepare(); err != nil { // before it counts against the rate
		return nil, err
	}
	u.ID, u.DocumentID, u.OwnerActor = NewID("upl"), doc.ID, callerName(ctx)
	if !o.allow(u.OwnerActor, time.Now()) {
		return nil, errUploadRate
	}
	u.StagingKey = o.storage.PendingKey(u.ID)
	put, err := o.storage.PresignPut(ctx, u.StagingKey, u.SizeBytes)
	if err != nil {
		return nil, err
	}
	u.ExpiresAt = put.ExpiresAt.Add(uploadGrace)
	// Stored before the quota is reserved: whatever happens in between, the
	// sweeper releases it.
	if err := store.CreateAttachmentUpload(ctx, u); err != nil {
		return nil, err
	}
	if err := o.quota.Reserve(ctx, u.ID, u.SizeBytes); err != nil {
		if aerr := store.AbandonAttachmentUpload(context.WithoutCancel(ctx), u.ID); aerr != nil {
			log.Warn("attachment upload: could not abandon it after the quota refused", "upload_id", u.ID, "err", aerr)
		}
		if errors.Is(err, domain.ErrAttachmentQuota) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: reserve quota: %w", domain.ErrObjectStorage, err)
	}
	return put, nil
}

// commit makes the attachment of an upload, and returns the same one when it
// is called again. created is false then. The caller must be authorized to
// change doc.
func (o *AttachmentObjects) commit(ctx context.Context, store domain.Store, doc *domain.Document, uploadID string) (a *domain.DocumentAttachment, created bool, err error) {
	u, err := o.upload(ctx, store, doc, uploadID)
	if err != nil {
		return nil, false, err
	}
	if u.AttachmentID == "" {
		a, err := o.promote(ctx, store, u)
		if err == nil {
			o.finish(ctx, store, u)
			return a, true, nil
		}
		// Another call may have committed it meanwhile, and removed the upload.
		again, rerr := o.upload(ctx, store, doc, uploadID)
		if rerr != nil || again.AttachmentID == "" {
			return nil, false, err
		}
		u = again
	}
	a, err = attachmentInfo(ctx, store, doc.ID, u.AttachmentID)
	return a, false, err
}

// upload returns an upload of the caller to doc.
func (o *AttachmentObjects) upload(ctx context.Context, store domain.Store, doc *domain.Document, id string) (*domain.AttachmentUpload, error) {
	u, err := store.GetAttachmentUpload(ctx, doc.ID, id)
	if err != nil {
		return nil, err
	}
	if u.OwnerActor != callerName(ctx) { // the answer for an unknown upload
		return nil, fmt.Errorf("%w: upload %q of document %q", domain.ErrNotFound, id, doc.ID)
	}
	return u, nil
}

// promote checks the uploaded object of u, copies it to a key that no client
// can write, and stores the attachment. It leaves u as it is when it fails, so
// that the commit can be sent again.
func (o *AttachmentObjects) promote(ctx context.Context, store domain.Store, u *domain.AttachmentUpload) (*domain.DocumentAttachment, error) {
	if u.State != domain.UploadPending || !time.Now().Before(u.ExpiresAt) {
		return nil, domain.ErrUploadExpired
	}
	info, err := o.storage.Head(ctx, u.StagingKey)
	if err != nil {
		return nil, uploadErr(err)
	}
	if info.SizeBytes != u.SizeBytes {
		return nil, fmt.Errorf("%w: the uploaded file has %d bytes instead of %d", domain.ErrInvalidAttachment, info.SizeBytes, u.SizeBytes)
	}
	contentType := u.ContentType
	if domain.IsInlineImageType(contentType) {
		head, err := o.storage.ReadHead(ctx, u.StagingKey, info.ETag, domain.AttachmentSniffBytes)
		if err != nil {
			return nil, uploadErr(err)
		}
		contentType = domain.VerifiedImageType(head)
	}
	// Every attempt has an attachment ID, and so an object, of its own. Otherwise
	// a second commit at the same time could overwrite the checked object.
	a := &domain.DocumentAttachment{
		ID: NewID("att"), DocumentID: u.DocumentID, Filename: u.Filename, ContentType: contentType,
		SizeBytes: u.SizeBytes, CreatedBy: u.OwnerActor,
	}
	a.StorageKey = o.storage.BlobKey(a.ID)
	// Queued before the object exists and dropped with the commit: an
	// interrupted copy is always cleaned up. The quota never counted it.
	if err := store.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: domain.PromotionDeletionID(a.ID), StorageKey: a.StorageKey}, time.Now().Add(promotionGrace)); err != nil {
		return nil, err
	}
	if err := o.storage.Copy(ctx, u.StagingKey, info.ETag, a.StorageKey); err != nil {
		return nil, uploadErr(err)
	}
	if err := store.CommitAttachmentUpload(ctx, u.ID, a); err != nil {
		return nil, err
	}
	return a, nil
}

// uploadErr is the error for a client whose uploaded object could not be used.
func uploadErr(err error) error {
	if errors.Is(err, domain.ErrObjectNotFound) {
		return domain.ErrUploadNotReceived
	}
	return err
}

// finish does what is left after a commit. The sweeper makes up for failures.
func (o *AttachmentObjects) finish(ctx context.Context, store domain.Store, u *domain.AttachmentUpload) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := o.quota.Commit(ctx, u.ID, u.SizeBytes)
	if err == nil {
		err = store.SettleAttachmentUpload(ctx, u.ID)
	}
	if err != nil {
		log.Warn("attachment upload: could not settle the quota, the sweeper tries again", "upload_id", u.ID, "err", err)
	}
	if err := o.storage.Delete(ctx, u.StagingKey); err != nil {
		log.Warn("attachment upload: could not delete the uploaded copy, the sweeper tries again", "upload_id", u.ID, "err", err)
	}
}

// Run sweeps every interval until ctx ends. It accepts nil.
func (o *AttachmentObjects) Run(ctx context.Context, store domain.Store, interval time.Duration) {
	if o == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := o.Sweep(ctx, store, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("sweeper: attachment objects", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep removes the uploads whose time is up, and deletes the queued objects.
// A failure of one of them is kept for later. Several processes may sweep at
// once.
func (o *AttachmentObjects) Sweep(ctx context.Context, store domain.Store, now time.Time) error {
	return errors.Join(o.sweepUploads(ctx, store, now), o.sweepDeletions(ctx, store, now))
}

func (o *AttachmentObjects) sweepUploads(ctx context.Context, store domain.Store, now time.Time) error {
	for ctx.Err() == nil {
		uploads, err := store.ExpireAttachmentUploads(ctx, now, objectSweepBatch)
		if err != nil {
			return err
		}
		for _, u := range uploads {
			if err := o.reap(ctx, u); err != nil {
				log.Warn("sweeper: attachment upload not removed, trying again later", "upload_id", u.ID, "err", err)
				if err := store.PostponeAttachmentUpload(ctx, u.ID, now.Add(objectRetry)); err != nil {
					return err
				}
				continue
			}
			if err := store.DeleteAttachmentUpload(ctx, u.ID); err != nil {
				return err
			}
			if u.State == domain.UploadExpired {
				log.Info("sweeper: removed abandoned attachment upload", "upload_id", u.ID, "document_id", u.DocumentID)
			}
		}
		if len(uploads) < objectSweepBatch {
			return nil
		}
	}
	return ctx.Err()
}

// reap removes the uploaded object of u, which a client can have sent again
// after the commit, and squares the quota.
func (o *AttachmentObjects) reap(ctx context.Context, u *domain.AttachmentUpload) error {
	if err := o.blobs.Delete(ctx, u.StagingKey); err != nil {
		return err
	}
	switch u.State {
	case domain.UploadExpired:
		return o.quota.Release(ctx, u.ID)
	case domain.UploadCommitted:
		return o.quota.Commit(ctx, u.ID, u.SizeBytes)
	}
	return nil
}

// refund gives the bytes of a deleted object back to the quota.
func (o *AttachmentObjects) refund(ctx context.Context, d *domain.ObjectDeletion) error {
	if q, ok := o.quota.(domain.AttachmentQuotaDeleter); ok {
		return q.DeleteObject(ctx, d.ID, d.SizeBytes)
	}
	return o.quota.Delete(ctx, d.SizeBytes)
}

func (o *AttachmentObjects) sweepDeletions(ctx context.Context, store domain.Store, now time.Time) error {
	for ctx.Err() == nil {
		deletions, err := store.ClaimObjectDeletions(ctx, now, now.Add(objectRetry), objectSweepBatch)
		if err != nil {
			return err
		}
		for _, d := range deletions {
			err := o.blobs.Delete(ctx, d.StorageKey)
			if err == nil && d.SizeBytes > 0 {
				err = o.refund(ctx, d)
			}
			if err != nil {
				log.Warn("sweeper: attachment object not deleted, trying again later", "deletion_id", d.ID, "attempts", d.Attempts, "err", err)
				if err := store.FailObjectDeletion(ctx, d.ID, err.Error()); err != nil {
					return err
				}
				continue
			}
			if err := store.FinishObjectDeletion(ctx, d.ID); err != nil {
				return err
			}
		}
		if len(deletions) == 0 {
			return nil
		}
	}
	return ctx.Err()
}
