// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrUploadNotReceived is returned for a commit before the file is in the
	// object storage.
	ErrUploadNotReceived = errors.New("the file has not been uploaded")

	// ErrUploadChanged is returned when the uploaded file was replaced while
	// it was checked. The commit can be sent again.
	ErrUploadChanged = errors.New("the uploaded file changed during the commit")

	// ErrUploadExpired is returned for a commit after the upload expired.
	ErrUploadExpired = errors.New("the upload has expired")

	// ErrAttachmentQuota is returned when the storage quota has no room.
	ErrAttachmentQuota = errors.New("attachment storage quota reached")

	// ErrObjectStorage is returned when the object storage, or the quota,
	// can't answer now. Nothing is known about the object.
	ErrObjectStorage = errors.New("attachment storage is unavailable")

	// ErrObjectNotFound is returned when the object storage answers that it
	// does not have an object.
	ErrObjectNotFound = errors.New("object not found")
)

// AttachmentSniffBytes is how much of a file is read to check its type.
const AttachmentSniffBytes = 4 << 10

// AttachmentUploadState is the state of a direct upload.
type AttachmentUploadState string

const (
	// UploadPending waits for its commit.
	UploadPending AttachmentUploadState = "pending"
	// UploadCommitted has its attachment, but the quota wasn't told yet.
	UploadCommitted AttachmentUploadState = "committed"
	// UploadSettled has its attachment, and the quota knows.
	UploadSettled AttachmentUploadState = "settled"
	// UploadExpired can't be committed any more and waits for the sweeper.
	UploadExpired AttachmentUploadState = "expired"
)

// AttachmentUpload is a file that a client sends directly to the object
// storage.
type AttachmentUpload struct {
	ID         string
	DocumentID string
	OwnerActor string
	Filename   string
	// ContentType and SHA256 are what the client declared: claims.
	ContentType string
	SizeBytes   int64
	SHA256      string
	StagingKey  string
	// AttachmentID is set once the upload is committed.
	AttachmentID string
	State        AttachmentUploadState
	// ExpiresAt is when the sweeper may remove the upload, in whole seconds.
	// It is later than the end of the presigned URL.
	ExpiresAt time.Time
	CreatedAt time.Time
}

var declaredSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Prepare validates u before it is stored. It cleans the filename, and fills
// in the content type from the extension when it is missing or generic.
func (u *AttachmentUpload) Prepare() error {
	if u.SizeBytes <= 0 {
		return fmt.Errorf("%w: the file is empty", ErrInvalidAttachment)
	}
	if u.SHA256 != "" && !declaredSHA256.MatchString(u.SHA256) {
		return fmt.Errorf("%w: sha256 is not 64 lowercase hex characters", ErrInvalidAttachment)
	}
	name, err := SanitizeAttachmentFilename(u.Filename)
	if err != nil {
		return err
	}
	contentType, err := declaredContentType(u.ContentType)
	if err != nil {
		return err
	}
	if contentType == "" {
		contentType = contentTypeOfExtension(name)
	}
	if contentType == "" {
		contentType = defaultContentType
	}
	u.Filename, u.ContentType = name, contentType
	return nil
}

// inlineImageTypes are the only types a browser may show in place. Types that
// can carry scripts (SVG, HTML, XML, PDF) must never be added.
var inlineImageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true,
}

// IsInlineImageType reports whether a browser may show files of contentType in
// place.
func IsInlineImageType(contentType string) bool {
	base, _, err := mime.ParseMediaType(contentType)
	return err == nil && inlineImageTypes[base]
}

// VerifiedImageType is the type of a file that was declared as an inline
// image, from its first bytes: that of the image they are, or
// application/octet-stream when they are none.
func VerifiedImageType(head []byte) string {
	if detected := http.DetectContentType(head); inlineImageTypes[detected] {
		return detected
	}
	return defaultContentType
}

// contentTypeOfExtension is the type of a filename's extension, or "".
func contentTypeOfExtension(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if byExt := extensionTypes[ext]; byExt != "" {
		return byExt
	}
	return mime.TypeByExtension(ext)
}

// ObjectDeletion is an object that has to be deleted from the BlobStorage.
type ObjectDeletion struct {
	ID         string
	StorageKey string
	// SizeBytes is what the quota gets back; 0 when it never counted the object.
	SizeBytes int64
	CreatedAt time.Time
	Attempts  int
	LastError string
}

// PromotionDeletionID is the ID of the deletion that is queued before the
// object of an attachment is made, and dropped when the attachment is stored.
func PromotionDeletionID(attachmentID string) string { return "odel_" + attachmentID }

// ObjectInfo is what the object storage knows about an object.
type ObjectInfo struct {
	SizeBytes int64
	ETag      string
}

// PresignedUpload is a short-lived request with which a client uploads an
// object.
type PresignedUpload struct {
	Method    string
	URL       string // a secret until ExpiresAt
	Headers   map[string]string
	ExpiresAt time.Time
}

// BlobStorage keeps the files of attachments outside the database, under the
// StorageKey of each. It is an ObjectStorage or a FileStorage. Its errors are
// ErrObjectNotFound, ErrUploadChanged or ErrObjectStorage.
type BlobStorage interface {
	// BlobKey is the key of an attachment. The keys of two kinds of storage
	// always differ, and each refuses those of the other.
	BlobKey(attachmentID string) string
	// Delete deletes an object. It is no error when there is none.
	Delete(ctx context.Context, key string) error
}

// FileStorage is a BlobStorage that Hive itself reads and writes.
type FileStorage interface {
	BlobStorage
	// Write stores data under key, entirely or not at all. What an interrupted
	// Write leaves behind is removed by Delete.
	Write(ctx context.Context, key string, data []byte) error
	// Open returns an object and its size. The caller closes it.
	Open(ctx context.Context, key string) (io.ReadCloser, int64, error)
}

// ObjectStorage is a BlobStorage with which clients transfer the files
// themselves.
type ObjectStorage interface {
	BlobStorage
	// PendingKey is the key of an upload before its commit.
	PendingKey(uploadID string) string
	// PresignPut signs an upload of exactly size bytes.
	PresignPut(ctx context.Context, key string, size int64) (*PresignedUpload, error)
	// PresignGet signs a download that answers with the given headers.
	PresignGet(ctx context.Context, key, contentType, disposition string) (string, error)
	Head(ctx context.Context, key string) (ObjectInfo, error)
	// ReadHead returns at most n bytes of the start of the object, if its ETag
	// still is etag.
	ReadHead(ctx context.Context, key, etag string, n int64) ([]byte, error)
	// Copy copies src to dst within the storage, if the ETag of src still is
	// etag.
	Copy(ctx context.Context, src, etag, dst string) error
}

// AttachmentQuota reserves and counts the bytes in the object storage. Every
// call may be repeated after a failure or a crash. Reserve, Commit and Release
// must have no further effect when repeated for the same upload, and Release
// must accept an upload that was never reserved.
type AttachmentQuota interface {
	// Reserve atomically sets bytes aside for an upload. It returns an error
	// that wraps ErrAttachmentQuota when there is no room.
	Reserve(ctx context.Context, uploadID string, bytes int64) error
	// Commit turns the reservation of an upload into used bytes.
	Commit(ctx context.Context, uploadID string, bytes int64) error
	// Release gives back the reservation of an upload that was not committed.
	Release(ctx context.Context, uploadID string) error
	// Delete gives back the used bytes of a deleted attachment.
	Delete(ctx context.Context, bytes int64) error
}

// AttachmentQuotaDeleter is an optional extension of AttachmentQuota. When a
// quota implements it, DeleteObject is called instead of Delete.
type AttachmentQuotaDeleter interface {
	// DeleteObject gives back the used bytes of a deleted attachment.
	// deletionID is unique to the attachment ("odel_att_...") and the same in
	// every retry. A repeated call for it must have no further effect.
	DeleteObject(ctx context.Context, deletionID string, bytes int64) error
}

// AttachmentUploadStore persists direct uploads and the queue of objects to
// delete. Times are whole seconds.
type AttachmentUploadStore interface {
	// CreateAttachmentUpload stores u after u.Prepare. ErrNotFound for an unknown
	// document, ErrAttachmentLimit when the document has no room for it next to
	// its attachments and the other pending uploads.
	CreateAttachmentUpload(ctx context.Context, u *AttachmentUpload) error
	// GetAttachmentUpload returns upload id of documentID.
	GetAttachmentUpload(ctx context.Context, documentID, id string) (*AttachmentUpload, error)
	// QueueObjectDeletion queues d, which is due at the given time.
	QueueObjectDeletion(ctx context.Context, d *ObjectDeletion, due time.Time) error
	// CommitAttachmentUpload stores a as the attachment of the pending upload
	// id and drops the deletion PromotionDeletionID(a.ID), in one transaction.
	// ErrUploadExpired when the upload isn't pending any more, or the deletion
	// has started.
	CommitAttachmentUpload(ctx context.Context, id string, a *DocumentAttachment) error
	// SettleAttachmentUpload records that the quota knows of a committed upload.
	SettleAttachmentUpload(ctx context.Context, id string) error
	// AbandonAttachmentUpload makes a pending upload due for the sweeper.
	AbandonAttachmentUpload(ctx context.Context, id string) error
	// ExpireAttachmentUploads returns at most limit uploads whose time is up,
	// after it has made the pending ones expired.
	ExpireAttachmentUploads(ctx context.Context, now time.Time, limit int) ([]*AttachmentUpload, error)
	// PostponeAttachmentUpload has the sweeper see the upload again at the given
	// time.
	PostponeAttachmentUpload(ctx context.Context, id string, until time.Time) error
	// DeleteAttachmentUpload forgets an upload whose time was up.
	DeleteAttachmentUpload(ctx context.Context, id string) error
	// ClaimObjectDeletions returns at most limit due deletions. No other caller
	// gets them before the time retry.
	ClaimObjectDeletions(ctx context.Context, now, retry time.Time, limit int) ([]*ObjectDeletion, error)
	// FailObjectDeletion records why a claimed deletion failed.
	FailObjectDeletion(ctx context.Context, id, reason string) error
	// FinishObjectDeletion removes a deletion from the queue.
	FinishObjectDeletion(ctx context.Context, id string) error
}
