// SPDX-License-Identifier: Apache-2.0

// Package s3test is an object storage in memory for tests. It checks the
// signature of every request as S3 does, so that a changed header, length,
// path or query is refused.
package s3test

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// The synthetic bucket, credentials and region of every Server.
const (
	Bucket    = "attachments"
	AccessKey = "test-access-key"
	SecretKey = "test-secret-key"
	Region    = "auto"
)

// Request is a request that the storage got.
type Request struct {
	Method    string
	Key       string
	Presigned bool
	Header    http.Header
	Query     url.Values
	Status    int
	// Sent is how many bytes of an object the answer had.
	Sent int
}

// Op names the request: PUT, GET, HEAD, DELETE or COPY.
func (r Request) Op() string {
	if r.Header.Get("X-Amz-Copy-Source") != "" {
		return "COPY"
	}
	return r.Method
}

// Server is the storage.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	objects  map[string][]byte
	requests []Request
	fail     map[string]int
	before   map[string]func()
}

// New starts a Server that stops with the test.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{objects: map[string][]byte{}, fail: map[string]int{}, before: map[string]func(){}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Keys returns the keys of all objects, sorted.
func (s *Server) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.objects))
}

// Object returns the bytes of an object, or nil.
func (s *Server) Object(key string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objects[key]
}

// Put stores an object without a request.
func (s *Server) Put(key string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = bytes.Clone(data)
}

// Requests returns the requests so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Fail answers the requests of op with status until it is called with 0.
func (s *Server) Fail(op string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[op] = status
}

// Before runs fn once, before the next request of op is worked on.
func (s *Server) Before(op string, fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.before[op] = fn
}

func etag(data []byte) string {
	sum := md5.Sum(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

type statusWriter struct {
	http.ResponseWriter
	status, sent int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (s *Server) serve(rw http.ResponseWriter, r *http.Request) {
	w := &statusWriter{ResponseWriter: rw}
	req := Request{Method: r.Method, Key: strings.TrimPrefix(r.URL.Path, "/"+Bucket+"/"), Header: r.Header.Clone(), Query: r.URL.Query()}
	req.Presigned = req.Query.Has("X-Amz-Signature")
	s.mu.Lock()
	before, status := s.before[req.Op()], s.fail[req.Op()]
	delete(s.before, req.Op())
	s.mu.Unlock()
	if before != nil {
		before()
	}
	body, err := io.ReadAll(r.Body)
	switch {
	case err != nil:
		return
	case status != 0:
		refuse(w, status, "InternalError")
	case !strings.HasPrefix(r.URL.Path, "/"+Bucket+"/"):
		refuse(w, http.StatusNotFound, "NoSuchBucket")
	case !authentic(r, req.Presigned):
		refuse(w, http.StatusForbidden, "SignatureDoesNotMatch")
	default:
		s.mu.Lock()
		s.answer(w, r, req, body)
		s.mu.Unlock()
	}
	req.Status, req.Sent = w.status, w.sent
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
}

// answer works on an authentic request. s is locked.
func (s *Server) answer(w *statusWriter, r *http.Request, req Request, body []byte) {
	data, found := s.objects[req.Key]
	switch req.Op() {
	case "PUT":
		if r.Header.Get("If-None-Match") == "*" && found {
			refuse(w, http.StatusPreconditionFailed, "PreconditionFailed")
			return
		}
		s.objects[req.Key] = body
		w.Header().Set("ETag", etag(body))
		w.WriteHeader(http.StatusOK)
	case "COPY":
		source, err := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
		src, ok := s.objects[strings.TrimPrefix(source, "/"+Bucket+"/")]
		if err != nil || !ok {
			refuse(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		if m := r.Header.Get("X-Amz-Copy-Source-If-Match"); m != "" && m != etag(src) {
			refuse(w, http.StatusPreconditionFailed, "PreconditionFailed")
			return
		}
		s.objects[req.Key] = bytes.Clone(src)
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "<CopyObjectResult></CopyObjectResult>")
	case "DELETE":
		delete(s.objects, req.Key)
		w.WriteHeader(http.StatusNoContent)
	case "HEAD", "GET":
		if !found {
			refuse(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		if m := r.Header.Get("If-Match"); m != "" && m != etag(data) {
			refuse(w, http.StatusPreconditionFailed, "PreconditionFailed")
			return
		}
		h := w.Header()
		h.Set("ETag", etag(data))
		for param, name := range map[string]string{
			"response-content-type": "Content-Type", "response-content-disposition": "Content-Disposition", "response-cache-control": "Cache-Control",
		} {
			if v := req.Query.Get(param); v != "" {
				h.Set(name, v)
			}
		}
		status := http.StatusOK
		var end int
		if n, _ := fmt.Sscanf(r.Header.Get("Range"), "bytes=0-%d", &end); n == 1 {
			data, status = data[:min(end+1, len(data))], http.StatusPartialContent
		}
		h.Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(status)
		if req.Method == http.MethodGet {
			w.sent, _ = w.Write(data)
		}
	}
}

// authentic signs the request again, with the headers and the length it came
// with, and compares the signatures.
func authentic(r *http.Request, presigned bool) bool {
	query := r.URL.Query()
	authorization := r.Header.Get("Authorization")
	date, names := r.Header.Get("X-Amz-Date"), ""
	if presigned {
		if authorization != "" { // S3 refuses two kinds of authentication
			return false
		}
		date, names = query.Get("X-Amz-Date"), query.Get("X-Amz-SignedHeaders")
	} else if _, rest, ok := strings.Cut(authorization, "SignedHeaders="); ok {
		names, _, _ = strings.Cut(rest, ",")
	}
	at, err := time.Parse("20060102T150405Z", date)
	if err != nil {
		return false
	}
	want := query.Get("X-Amz-Signature")
	u := *r.URL
	u.Scheme, u.Host = "http", r.Host
	if presigned {
		expires, err := strconv.Atoi(query.Get("X-Amz-Expires"))
		if err != nil || time.Now().After(at.Add(time.Duration(expires)*time.Second)) {
			return false
		}
		for _, k := range []string{"X-Amz-Signature", "X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date", "X-Amz-SignedHeaders"} {
			query.Del(k)
		}
		u.RawQuery = query.Encode()
	}
	again, err := http.NewRequest(r.Method, u.String(), nil)
	if err != nil {
		return false
	}
	for name := range strings.SplitSeq(names, ";") {
		switch name {
		case "host":
		case "content-length":
			again.ContentLength = r.ContentLength
		default:
			again.Header[http.CanonicalHeaderKey(name)] = r.Header.Values(name)
		}
	}
	creds := aws.Credentials{AccessKeyID: AccessKey, SecretAccessKey: SecretKey}
	signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	if presigned {
		signed, _, err := signer.PresignHTTP(context.Background(), creds, again, "UNSIGNED-PAYLOAD", "s3", Region, at)
		if err != nil {
			return false
		}
		su, err := url.Parse(signed)
		return err == nil && su.Query().Get("X-Amz-Signature") == want && su.Query().Get("X-Amz-SignedHeaders") == names
	}
	if err := signer.SignHTTP(context.Background(), creds, again, r.Header.Get("X-Amz-Content-Sha256"), "s3", Region, at); err != nil {
		return false
	}
	return again.Header.Get("Authorization") == authorization
}
