// SPDX-License-Identifier: Apache-2.0

// Package s3 keeps attachments in an S3-compatible object storage, such as
// Cloudflare R2. It holds at most domain.AttachmentSniffBytes of a file in
// memory and writes nothing to disk: clients transfer the files themselves
// with presigned URLs.
package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// DefaultRegion is the region of Cloudflare R2.
	DefaultRegion = "auto"
	// DefaultPresignTTL is how long a presigned URL works.
	DefaultPresignTTL = 15 * time.Minute
	// maxPresignTTL is the limit of Signature Version 4.
	maxPresignTTL = 7 * 24 * time.Hour

	// requestTimeout bounds each request of Hive itself to the storage.
	requestTimeout = 10 * time.Second
	// uploadContentType is the type of every uploaded object. Downloads get
	// their type from the presigned URL.
	uploadContentType = "application/octet-stream"
	unsignedPayload   = "UNSIGNED-PAYLOAD"
	// maxAnswerBytes bounds the XML answers that are read.
	maxAnswerBytes = 64 << 10
)

// Config is where the objects are and how to reach them.
type Config struct {
	// Endpoint is the base URL of the storage, without the bucket.
	Endpoint string
	// Region is the signing region; empty is DefaultRegion.
	Region string
	Bucket string

	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string // of temporary credentials

	// Prefix is the start of every key. Storage never touches another one.
	Prefix string
	// PresignTTL is how long presigned URLs work; zero is DefaultPresignTTL.
	PresignTTL time.Duration
	// IfNoneMatch signs "If-None-Match: *" into uploads, so that the storage
	// refuses a second upload to the same URL. Not every storage supports it.
	IfNoneMatch bool
}

// Storage is a domain.ObjectStorage.
type Storage struct {
	cfg    Config
	base   *url.URL // endpoint and bucket
	creds  aws.Credentials
	signer *v4.Signer
	http   *http.Client
}

var _ domain.ObjectStorage = (*Storage)(nil)

// New checks cfg. It doesn't contact the storage.
func New(cfg Config) (*Storage, error) {
	for _, f := range []struct{ name, value string }{
		{"endpoint", cfg.Endpoint}, {"bucket", cfg.Bucket}, {"access key ID", cfg.AccessKeyID},
		{"secret access key", cfg.SecretAccessKey}, {"prefix", strings.Trim(cfg.Prefix, "/")},
	} {
		if f.value == "" {
			return nil, fmt.Errorf("object storage: the %s is required", f.name)
		}
	}
	base, err := url.Parse(cfg.Endpoint)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("object storage: the endpoint is not an http(s) URL without credentials and query")
	}
	if strings.Contains(cfg.Bucket, "/") {
		return nil, errors.New("object storage: the bucket is a name, not a path")
	}
	cfg.Prefix = strings.Trim(cfg.Prefix, "/")
	for part := range strings.SplitSeq(cfg.Prefix, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsFunc(part, func(r rune) bool { return !isKeyRune(r) }) {
			return nil, errors.New("object storage: the prefix may only have letters, digits, '-', '_', '.' and single slashes")
		}
	}
	if cfg.PresignTTL == 0 {
		cfg.PresignTTL = DefaultPresignTTL
	}
	if cfg.PresignTTL < time.Second || cfg.PresignTTL > maxPresignTTL {
		return nil, fmt.Errorf("object storage: the lifetime of presigned URLs must be from 1s to %s", maxPresignTTL)
	}
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	return &Storage{
		cfg:    cfg,
		base:   base.JoinPath(cfg.Bucket),
		creds:  aws.Credentials{AccessKeyID: cfg.AccessKeyID, SecretAccessKey: cfg.SecretAccessKey, SessionToken: cfg.SessionToken},
		signer: v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true }),
		http: &http.Client{Transport: transport, Timeout: requestTimeout,
			// A signed request is only for the host it was signed for.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func isKeyRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
}

// Close closes idle connections. It accepts nil.
func (s *Storage) Close() {
	if s != nil {
		s.http.CloseIdleConnections()
	}
}

// PresignTTL is how long presigned URLs work.
func (s *Storage) PresignTTL() time.Duration { return s.cfg.PresignTTL }

func (s *Storage) PendingKey(uploadID string) string {
	return s.cfg.Prefix + "/hive/pending/" + uploadID
}

func (s *Storage) BlobKey(attachmentID string) string {
	return s.cfg.Prefix + "/hive/blobs/" + attachmentID
}

// objectURL is the URL of an object. It refuses keys outside Hive's own part
// of the prefix, such as one that another Fort's database row names.
func (s *Storage) objectURL(key string) (*url.URL, error) {
	rest, ok := strings.CutPrefix(key, s.cfg.Prefix+"/hive/")
	kind, id, _ := strings.Cut(rest, "/")
	if !ok || (kind != "pending" && kind != "blobs") || id == "" || id == "." || id == ".." ||
		strings.ContainsFunc(id, func(r rune) bool { return !isKeyRune(r) }) {
		return nil, fmt.Errorf("%w: the object is outside the configured prefix", domain.ErrObjectStorage)
	}
	return s.base.JoinPath(key), nil
}

// presign signs a request that someone else sends. Every header of it is
// signed.
func (s *Storage) presign(ctx context.Context, method, key string, query url.Values, header http.Header, size int64) (string, time.Time, error) {
	u, err := s.objectURL(key)
	if err != nil {
		return "", time.Time{}, err
	}
	query.Set("X-Amz-Expires", strconv.Itoa(int(s.cfg.PresignTTL/time.Second)))
	// The signer turns "+" into "%20", as the storage expects.
	u.RawQuery = query.Encode()
	r, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %w", domain.ErrObjectStorage, err)
	}
	r.Header, r.ContentLength = header, size
	now := time.Now().UTC()
	signed, _, err := s.signer.PresignHTTP(ctx, s.creds, r, unsignedPayload, "s3", s.cfg.Region, now)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: sign: %w", domain.ErrObjectStorage, err)
	}
	return signed, now.Truncate(time.Second).Add(s.cfg.PresignTTL), nil
}

func (s *Storage) PresignPut(ctx context.Context, key string, size int64) (*domain.PresignedUpload, error) {
	headers := map[string]string{"Content-Type": uploadContentType}
	if s.cfg.IfNoneMatch {
		headers["If-None-Match"] = "*"
	}
	signed := http.Header{}
	for k, v := range headers {
		signed.Set(k, v)
	}
	u, expires, err := s.presign(ctx, http.MethodPut, key, url.Values{}, signed, size)
	if err != nil {
		return nil, err
	}
	headers["Content-Length"] = strconv.FormatInt(size, 10)
	return &domain.PresignedUpload{Method: http.MethodPut, URL: u, Headers: headers, ExpiresAt: expires}, nil
}

func (s *Storage) PresignGet(ctx context.Context, key, contentType, disposition string) (string, error) {
	u, _, err := s.presign(ctx, http.MethodGet, key, url.Values{
		"response-content-type":        {contentType},
		"response-content-disposition": {disposition},
		"response-cache-control":       {"private, no-store"},
	}, http.Header{}, 0)
	return u, err
}

// answer is the answer to a request of Hive itself.
type answer struct {
	status int
	header http.Header
	length int64
	body   []byte // at most the limit that was asked for
}

// do sends a signed request without a body, and reads at most limit bytes of
// the answer. Only an answer of the storage is no error.
func (s *Storage) do(ctx context.Context, method, key string, header http.Header, limit int64) (*answer, error) {
	u, err := s.objectURL(key)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrObjectStorage, err)
	}
	r.Header = header
	empty := sha256.Sum256(nil)
	hash := hex.EncodeToString(empty[:])
	r.Header.Set("X-Amz-Content-Sha256", hash)
	// Otherwise the transport asks for gzip, and a range is one of the
	// compressed bytes.
	r.Header.Set("Accept-Encoding", "identity")
	if err := s.signer.SignHTTP(ctx, s.creds, r, hash, "s3", s.cfg.Region, time.Now().UTC()); err != nil {
		return nil, fmt.Errorf("%w: sign: %w", domain.ErrObjectStorage, err)
	}
	resp, err := s.http.Do(r)
	if err != nil {
		// Without the URL, which has the host and the key.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return nil, fmt.Errorf("%w: %s: %w", domain.ErrObjectStorage, method, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: read the answer: %w", domain.ErrObjectStorage, method, err)
	}
	return &answer{status: resp.StatusCode, header: resp.Header, length: resp.ContentLength, body: body}, nil
}

// failure is the error of an unexpected answer.
func (a *answer) failure(op string) error {
	code := errorCode(a.body)
	switch {
	case a.status == http.StatusPreconditionFailed:
		return domain.ErrUploadChanged
	case a.status == http.StatusNotFound && code != "NoSuchBucket":
		return domain.ErrObjectNotFound
	case code != "":
		return fmt.Errorf("%w: %s answered %d %s", domain.ErrObjectStorage, op, a.status, code)
	}
	return fmt.Errorf("%w: %s answered %d", domain.ErrObjectStorage, op, a.status)
}

// errorCode is the Code of an S3 error document, or "".
func errorCode(body []byte) string {
	var e struct {
		XMLName xml.Name `xml:"Error"`
		Code    string   `xml:"Code"`
	}
	if xml.Unmarshal(body, &e) != nil || strings.ContainsFunc(e.Code, func(r rune) bool { return !isKeyRune(r) }) {
		return ""
	}
	return e.Code
}

func (s *Storage) Head(ctx context.Context, key string) (domain.ObjectInfo, error) {
	a, err := s.do(ctx, http.MethodHead, key, http.Header{}, 0)
	if err != nil {
		return domain.ObjectInfo{}, err
	}
	if a.status != http.StatusOK {
		return domain.ObjectInfo{}, a.failure("HEAD")
	}
	info := domain.ObjectInfo{SizeBytes: a.length, ETag: a.header.Get("ETag")}
	if info.ETag == "" || info.SizeBytes < 0 {
		return domain.ObjectInfo{}, fmt.Errorf("%w: HEAD answered without ETag or Content-Length", domain.ErrObjectStorage)
	}
	return info, nil
}

func (s *Storage) ReadHead(ctx context.Context, key, etag string, n int64) ([]byte, error) {
	a, err := s.do(ctx, http.MethodGet, key, http.Header{
		"Range": {fmt.Sprintf("bytes=0-%d", n-1)}, "If-Match": {etag},
	}, n)
	if err != nil {
		return nil, err
	}
	if a.status != http.StatusPartialContent && a.status != http.StatusOK {
		return nil, a.failure("GET")
	}
	return a.body, nil
}

func (s *Storage) Copy(ctx context.Context, src, etag, dst string) error {
	if _, err := s.objectURL(src); err != nil {
		return err
	}
	// A key only has characters that need no escaping.
	source := "/" + url.PathEscape(s.cfg.Bucket) + "/" + src
	a, err := s.do(ctx, http.MethodPut, dst, http.Header{
		"X-Amz-Copy-Source": {source}, "X-Amz-Copy-Source-If-Match": {etag},
	}, maxAnswerBytes)
	if err != nil {
		return err
	}
	// A copy can fail after the storage has answered 200: the body tells.
	if a.status != http.StatusOK || !bytes.Contains(a.body, []byte("CopyObjectResult")) {
		return a.failure("copy")
	}
	return nil
}

func (s *Storage) Delete(ctx context.Context, key string) error {
	a, err := s.do(ctx, http.MethodDelete, key, http.Header{}, maxAnswerBytes)
	if err != nil {
		return err
	}
	if a.status == http.StatusNoContent || a.status == http.StatusOK {
		return nil
	}
	if err := a.failure("DELETE"); !errors.Is(err, domain.ErrObjectNotFound) {
		return err
	}
	return nil
}
