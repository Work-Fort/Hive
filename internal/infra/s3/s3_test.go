// SPDX-License-Identifier: Apache-2.0
package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/s3/s3test"
)

func testConfig(endpoint string) Config {
	return Config{Endpoint: endpoint, Bucket: s3test.Bucket, AccessKeyID: s3test.AccessKey, SecretAccessKey: s3test.SecretKey, Prefix: "forts/f1"}
}

func send(t *testing.T, method, u string, headers map[string]string, body []byte) (int, http.Header, string) {
	t.Helper()
	r, err := http.NewRequest(method, u, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		if k != "Content-Length" { // net/http takes it from the body
			r.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(out)
}

func TestStorage(t *testing.T) {
	srv := s3test.New(t)
	cfg := testConfig(srv.URL)
	cfg.IfNoneMatch = true
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	key := s.PendingKey("upl_1")
	if key != "forts/f1/hive/pending/upl_1" {
		t.Errorf("pending key = %s", key)
	}

	put, err := s.PresignPut(ctx, key, 5)
	if err != nil {
		t.Fatal(err)
	}
	if put.Method != "PUT" || put.Headers["Content-Length"] != "5" || put.Headers["Content-Type"] != "application/octet-stream" ||
		put.Headers["If-None-Match"] != "*" || time.Until(put.ExpiresAt) > DefaultPresignTTL || time.Until(put.ExpiresAt) < DefaultPresignTTL-time.Minute {
		t.Errorf("upload = %+v", put)
	}
	u, _ := url.Parse(put.URL)
	if got := u.Query().Get("X-Amz-SignedHeaders"); got != "content-length;content-type;host;if-none-match" {
		t.Errorf("signed headers = %s", got)
	}
	changed := func(k, v string) map[string]string {
		h := map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"}
		h[k] = v
		return h
	}
	for what, c := range map[string]struct {
		headers map[string]string
		url     string
		body    string
	}{
		"longer":           {put.Headers, put.URL, "123456"},
		"shorter":          {put.Headers, put.URL, "1234"},
		"other type":       {changed("Content-Type", "text/html"), put.URL, "12345"},
		"no If-None-Match": {changed("If-None-Match", ""), put.URL, "12345"},
		"other key":        {put.Headers, strings.Replace(put.URL, "upl_1", "upl_2", 1), "12345"},
		"other Fort":       {put.Headers, strings.Replace(put.URL, "/f1/", "/f2/", 1), "12345"},
	} {
		if code, _, _ := send(t, "PUT", c.url, c.headers, []byte(c.body)); code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", what, code)
		}
	}
	if _, err := s.Head(ctx, key); !errors.Is(err, domain.ErrObjectNotFound) {
		t.Errorf("head before the upload = %v", err)
	}
	if code, _, body := send(t, "PUT", put.URL, put.Headers, []byte("12345")); code != http.StatusOK {
		t.Fatalf("upload = %d %s", code, body)
	}
	if code, _, _ := send(t, "PUT", put.URL, put.Headers, []byte("54321")); code != http.StatusPreconditionFailed {
		t.Errorf("second upload = %d, want 412", code)
	}

	info, err := s.Head(ctx, key)
	if err != nil || info.SizeBytes != 5 || info.ETag == "" {
		t.Fatalf("head = %+v, %v", info, err)
	}
	if head, err := s.ReadHead(ctx, key, info.ETag, 3); err != nil || string(head) != "123" {
		t.Errorf("read = %q, %v", head, err)
	}
	if _, err := s.ReadHead(ctx, key, `"other"`, 3); !errors.Is(err, domain.ErrUploadChanged) {
		t.Errorf("read of another version = %v", err)
	}
	blob := s.BlobKey("att_1")
	if err := s.Copy(ctx, key, `"other"`, blob); !errors.Is(err, domain.ErrUploadChanged) || srv.Object(blob) != nil {
		t.Errorf("copy of another version = %v", err)
	}
	if err := s.Copy(ctx, key, info.ETag, blob); err != nil || string(srv.Object(blob)) != "12345" {
		t.Errorf("copy = %v", err)
	}
	for range 2 { // the second finds nothing
		if err := s.Delete(ctx, key); err != nil {
			t.Errorf("delete = %v", err)
		}
	}

	// The headers of a download are signed, whatever the name has in it.
	disposition := `attachment; filename="a b+c&d.png"; filename*=UTF-8''%C3%B6.png`
	get, err := s.PresignGet(ctx, blob, "text/html; charset=utf-8", disposition)
	if err != nil {
		t.Fatal(err)
	}
	code, h, body := send(t, "GET", get, nil, nil)
	if code != http.StatusOK || body != "12345" || h.Get("Content-Type") != "text/html; charset=utf-8" || h.Get("Content-Disposition") != disposition {
		t.Errorf("download = %d %q %v", code, body, h)
	}
	if code, _, _ := send(t, "GET", strings.Replace(get, "disposition=attachment", "disposition=inline", 1), nil, nil); code != http.StatusForbidden {
		t.Errorf("download made inline = %d, want 403", code)
	}

	// Keys outside the prefix are never signed.
	for _, k := range []string{"forts/f2/hive/blobs/att_1", "forts/f1/flow/blobs/x", "forts/f1/hive/blobs/../../x", "forts/f1/hive/blobs/", "forts/f1/hive/other/x", ""} {
		_, putErr := s.PresignPut(ctx, k, 1)
		_, getErr := s.PresignGet(ctx, k, "a/b", "attachment")
		for _, err := range []error{putErr, getErr, s.Delete(ctx, k), s.Copy(ctx, k, "x", blob), s.Copy(ctx, blob, info.ETag, k)} {
			if !errors.Is(err, domain.ErrObjectStorage) {
				t.Errorf("key %q = %v", k, err)
			}
		}
	}

	// A failure of the storage is not an answer about the object, and its text
	// does not name the host.
	srv.Fail("HEAD", http.StatusServiceUnavailable)
	if _, err := s.Head(ctx, blob); !errors.Is(err, domain.ErrObjectStorage) || errors.Is(err, domain.ErrObjectNotFound) {
		t.Errorf("head of a failing storage = %v", err)
	}
	srv.Server.Close()
	if err := s.Delete(ctx, blob); !errors.Is(err, domain.ErrObjectStorage) || strings.Contains(err.Error(), blob) {
		t.Errorf("delete from a stopped storage = %v", err)
	}
}

// TestCopyErrorInAnswer has a storage that fails after it has answered 200.
func TestCopyErrorInAnswer(t *testing.T) {
	srv := s3test.New(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<Error><Code>InternalError</Code></Error>")
	})
	s, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Copy(context.Background(), s.PendingKey("u"), "x", s.BlobKey("a")); !errors.Is(err, domain.ErrObjectStorage) {
		t.Errorf("copy = %v", err)
	}
}

func TestNewRefuses(t *testing.T) {
	for what, change := range map[string]func(*Config){
		"no endpoint": func(c *Config) { c.Endpoint = "" }, "no scheme": func(c *Config) { c.Endpoint = "storage.example.com" },
		"no bucket": func(c *Config) { c.Bucket = "" }, "no key": func(c *Config) { c.AccessKeyID = "" }, "no secret": func(c *Config) { c.SecretAccessKey = "" },
		"no prefix": func(c *Config) { c.Prefix = "/" }, "prefix up": func(c *Config) { c.Prefix = "a/../b" }, "prefix space": func(c *Config) { c.Prefix = "a b" },
		"long lifetime": func(c *Config) { c.PresignTTL = 8 * 24 * time.Hour }, "short lifetime": func(c *Config) { c.PresignTTL = time.Millisecond },
	} {
		cfg := testConfig("https://storage.example.com")
		change(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: no error", what)
		}
	}
}
