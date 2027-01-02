// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits of document attachments. The size of a single file can be changed
// per server; the limits per document are enforced by the store.
const (
	DefaultMaxAttachmentBytes  = 10 << 20
	MaxDocumentAttachments     = 50
	MaxDocumentAttachmentBytes = 50 << 20

	maxAttachmentFilenameBytes    = 255
	maxAttachmentContentTypeBytes = 255
	defaultContentType            = "application/octet-stream"
)

var (
	// ErrInvalidAttachment is returned for an empty file and for a malformed
	// filename or content type.
	ErrInvalidAttachment = errors.New("invalid attachment")

	// ErrAttachmentTooLarge is returned when a file exceeds the size limit.
	ErrAttachmentTooLarge = errors.New("attachment too large")

	// ErrAttachmentLimit is returned when a document has no room for a file:
	// too many attachments, or too many bytes in total.
	ErrAttachmentLimit = errors.New("attachment limit reached")
)

// DocumentAttachment describes a file attached to a document, without its
// bytes.
type DocumentAttachment struct {
	ID          string
	DocumentID  string
	Filename    string
	ContentType string
	SizeBytes   int64
	SHA256      string // lowercase hex; empty when nobody verified it
	CreatedBy   string
	CreatedAt   time.Time
	// StorageKey is the key of the file in the object storage; empty when the
	// file is in the database.
	StorageKey string
}

// DocumentAttachmentData is an attachment with its bytes.
type DocumentAttachmentData struct {
	DocumentAttachment
	Data []byte
}

// Prepare validates a before it is stored: it cleans the filename, fills in
// the content type when it is missing or generic, and computes size and
// digest.
func (a *DocumentAttachmentData) Prepare() error {
	if len(a.Data) == 0 {
		return fmt.Errorf("%w: the file is empty", ErrInvalidAttachment)
	}
	name, err := SanitizeAttachmentFilename(a.Filename)
	if err != nil {
		return err
	}
	contentType, err := attachmentContentType(a.ContentType, name, a.Data)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(a.Data)
	a.Filename, a.ContentType = name, contentType
	a.SizeBytes, a.SHA256 = int64(len(a.Data)), hex.EncodeToString(sum[:])
	return nil
}

// CheckAttachmentSize fails with ErrAttachmentTooLarge when size exceeds
// limit.
func CheckAttachmentSize(size, limit int64) error {
	if size > limit {
		return fmt.Errorf("%w: a file may have at most %d bytes", ErrAttachmentTooLarge, limit)
	}
	return nil
}

// CheckAttachmentRoom fails with ErrAttachmentLimit when a document that has
// count attachments of total bytes cannot take one more of size bytes.
func CheckAttachmentRoom(count int, total, size int64) error {
	if count >= MaxDocumentAttachments {
		return fmt.Errorf("%w: a document may have at most %d attachments", ErrAttachmentLimit, MaxDocumentAttachments)
	}
	if total+size > MaxDocumentAttachmentBytes {
		return fmt.Errorf("%w: the attachments of a document may have at most %d bytes in total; it has %d and the file has %d",
			ErrAttachmentLimit, MaxDocumentAttachmentBytes, total, size)
	}
	return nil
}

// SanitizeAttachmentFilename returns the base name of a file, whichever path
// separator it uses, shortened to 255 bytes with its extension kept.
func SanitizeAttachmentFilename(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("%w: the filename is not valid UTF-8", ErrInvalidAttachment)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", fmt.Errorf("%w: the filename has control characters", ErrInvalidAttachment)
	}
	name = strings.TrimSpace(name[strings.LastIndexAny(name, `/\`)+1:])
	switch name {
	case "":
		return "", fmt.Errorf("%w: the filename is empty", ErrInvalidAttachment)
	case ".", "..":
		return "", fmt.Errorf("%w: the filename %q is not a file", ErrInvalidAttachment, name)
	}
	if len(name) > maxAttachmentFilenameBytes {
		ext := filepath.Ext(name)
		if len(ext) > 32 {
			ext = ""
		}
		name = truncateUTF8(strings.TrimSuffix(name, ext), maxAttachmentFilenameBytes-len(ext)) + ext
	}
	return name, nil
}

// truncateUTF8 cuts s to at most n bytes without splitting a character.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// extensionTypes has the types of common text files, which content detection
// only knows as plain text and which the system's MIME table may lack.
var extensionTypes = map[string]string{
	".csv":  "text/csv; charset=utf-8",
	".json": "application/json",
	".md":   "text/markdown; charset=utf-8",
	".svg":  "image/svg+xml",
	".toml": "application/toml",
	".txt":  "text/plain; charset=utf-8",
	".yaml": "application/yaml",
	".yml":  "application/yaml",
}

// declaredContentType checks the type that a client gave. It is "" when the
// type is missing or generic.
func declaredContentType(given string) (string, error) {
	given = strings.TrimSpace(given)
	if given == "" {
		return "", nil
	}
	base, _, err := mime.ParseMediaType(given)
	if err != nil || !strings.Contains(base, "/") || len(given) > maxAttachmentContentTypeBytes ||
		strings.ContainsFunc(given, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		return "", fmt.Errorf("%w: the content type is not a MIME type", ErrInvalidAttachment)
	}
	if base == defaultContentType {
		return "", nil
	}
	return given, nil
}

// attachmentContentType returns the given type, or when that is missing or
// generic, the one detected from data, or when that is generic too, the one
// of the filename's extension.
func attachmentContentType(given, filename string, data []byte) (string, error) {
	if given, err := declaredContentType(given); err != nil || given != "" {
		return given, err
	}
	detected := http.DetectContentType(data)
	isText := strings.HasPrefix(detected, "text/plain") || strings.HasPrefix(detected, "text/xml")
	if !isText && detected != defaultContentType {
		return detected, nil
	}
	byExt := contentTypeOfExtension(filename)
	// Binary data under a text extension stays binary.
	if byExt == "" || (!isText && strings.HasPrefix(byExt, "text/")) {
		return detected, nil
	}
	return byExt, nil
}
