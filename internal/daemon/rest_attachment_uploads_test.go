// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/charmbracelet/log"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/s3"
	"github.com/Work-Fort/Hive/internal/infra/s3/s3test"
)

// testQuota is an AttachmentQuota in memory.
type testQuota struct {
	mu       sync.Mutex
	limit    int64
	used     int64
	reserved map[string]int64
	done     map[string]bool // committed
	err      error           // answers every call
}

func (q *testQuota) Reserve(_ context.Context, id string, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	total := q.used + n
	for _, r := range q.reserved {
		total += r
	}
	if total > q.limit {
		return fmt.Errorf("%w: %d bytes are left", domain.ErrAttachmentQuota, q.limit-total+n)
	}
	q.reserved[id] = n
	return nil
}

func (q *testQuota) Commit(_ context.Context, id string, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err == nil && !q.done[id] {
		delete(q.reserved, id)
		q.done[id] = true
		q.used += n
	}
	return q.err
}

func (q *testQuota) Release(_ context.Context, id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err == nil {
		delete(q.reserved, id)
	}
	return q.err
}

func (q *testQuota) Delete(_ context.Context, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err == nil {
		q.used -= n
	}
	return q.err
}

func (q *testQuota) fail(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.err = err
}

// state is the used and the reserved bytes.
func (q *testQuota) state() [2]int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	var reserved int64
	for _, r := range q.reserved {
		reserved += r
	}
	return [2]int64{q.used, reserved}
}

// refundCall is a call of Delete, which has no id, or DeleteObject.
type refundCall struct {
	id    string
	bytes int64
}

// plainQuota records the calls of Delete.
type plainQuota struct {
	*testQuota
	calls []refundCall
}

func (q *plainQuota) Delete(ctx context.Context, n int64) error {
	q.calls = append(q.calls, refundCall{bytes: n})
	return q.testQuota.Delete(ctx, n)
}

// keyedQuota is an AttachmentQuotaDeleter that gives bytes back once per ID.
type keyedQuota struct {
	plainQuota
	refunded map[string]bool
}

func (q *keyedQuota) DeleteObject(ctx context.Context, id string, n int64) error {
	q.calls = append(q.calls, refundCall{id, n})
	if q.refunded[id] {
		return nil
	}
	q.refunded[id] = true
	return q.testQuota.Delete(ctx, n)
}

// crashStore fails to finish deletions, as if Hive had stopped before that.
type crashStore struct{ domain.Store }

var errCrash = errors.New("crash")

func (crashStore) FinishObjectDeletion(context.Context, string) error { return errCrash }

// uploadEnv is a server that keeps attachments in an object storage.
type uploadEnv struct {
	*dbPolicyEnv
	s3      *s3test.Server
	quota   *testQuota
	objects *AttachmentObjects
	doc     string // org memory
}

func newUploadEnvStorage(t *testing.T, endpoint string) *s3.Storage {
	t.Helper()
	storage, err := s3.New(s3.Config{Endpoint: endpoint, Bucket: s3test.Bucket, AccessKeyID: s3test.AccessKey, SecretAccessKey: s3test.SecretKey, Prefix: "fort-a"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)
	return storage
}

func newUploadEnv(t *testing.T, store domain.Store) *uploadEnv {
	t.Helper()
	e := &uploadEnv{dbPolicyEnv: newDBPolicyEnvOn(t, store, []string{"root-admin"}), s3: s3test.New(t),
		quota: &testQuota{limit: 1 << 30, reserved: map[string]int64{}, done: map[string]bool{}}}
	e.objects = NewAttachmentObjects(newUploadEnvStorage(t, e.s3.URL), e.quota)
	e.srv = NewServer(ServerConfig{OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: NewHealthService(), Store: store, AttachmentObjects: e.objects})
	e.doc = attachmentDocs(t, e.dbPolicyEnv)[domain.DocumentKindOrgMemory]
	return e
}

func (e *uploadEnv) path(rest string) string { return "/v1/documents/" + e.doc + "/attachments" + rest }

func (e *uploadEnv) init(name, contentType string, size int) *hivev1.InitDocumentAttachmentUploadResponse {
	e.t.Helper()
	out := e.expect(http.StatusCreated, http.MethodPost, e.path("/uploads"), "root-tok", map[string]any{"filename": name, "content_type": contentType, "size_bytes": size})
	var up hivev1.InitDocumentAttachmentUploadResponse
	if err := wire.Unmarshal(out, &up); err != nil {
		e.t.Fatal(err)
	}
	return &up
}

// put sends data as a browser would and returns the status.
func (e *uploadEnv) put(up *hivev1.InitDocumentAttachmentUploadResponse, data string) int {
	e.t.Helper()
	r, err := http.NewRequest(up.GetMethod(), up.GetUploadUrl(), strings.NewReader(data))
	if err != nil {
		e.t.Fatal(err)
	}
	for k, v := range up.GetHeaders() {
		if k != "Content-Length" {
			r.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Error(err)
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

func (e *uploadEnv) commit(want int, id string) *hivev1.DocumentAttachment {
	e.t.Helper()
	out := e.expect(want, http.MethodPost, e.path("/uploads/"+id+"/commit"), "root-tok", map[string]any{})
	var a hivev1.DocumentAttachment
	if want == http.StatusOK {
		if err := wire.Unmarshal(out, &a); err != nil {
			e.t.Fatal(err)
		}
	}
	return &a
}

func (e *uploadEnv) uploaded(name, contentType, data string) *hivev1.InitDocumentAttachmentUploadResponse {
	e.t.Helper()
	up := e.init(name, contentType, len(data))
	if code := e.put(up, data); code != http.StatusOK {
		e.t.Fatalf("PUT = %d", code)
	}
	return up
}

func (e *uploadEnv) attach(name, contentType, data string) *hivev1.DocumentAttachment {
	e.t.Helper()
	return e.commit(http.StatusOK, e.uploaded(name, contentType, data).GetUploadId())
}

// get follows the redirect of a download as a browser would.
func (e *uploadEnv) get(id, query string) (int, http.Header, string) {
	e.t.Helper()
	rr := e.download("root-tok", e.path("/"+id)+query, "")
	h := rr.Header()
	if rr.Code != http.StatusTemporaryRedirect || h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" || rr.Body.Len() != 0 {
		e.t.Fatalf("download = %d %v %q", rr.Code, h, rr.Body)
	}
	resp, err := http.Get(h.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(body)
}

func (e *uploadEnv) sweep(in time.Duration) {
	e.t.Helper()
	if err := e.objects.Sweep(context.Background(), e.store, time.Now().Add(in)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *uploadEnv) wantQuota(used, reserved int64) {
	e.t.Helper()
	if got := e.quota.state(); got != [2]int64{used, reserved} {
		e.t.Errorf("quota used, reserved = %v, want [%d %d]", got, used, reserved)
	}
}

func (e *uploadEnv) wantKeys(want ...string) {
	e.t.Helper()
	if got := e.s3.Keys(); fmt.Sprint(got) != fmt.Sprint(want) {
		e.t.Errorf("objects = %v, want %v", got, want)
	}
}

func blobKey(a *hivev1.DocumentAttachment) string { return "fort-a/hive/blobs/" + a.GetId() }

func TestDirectObjectUploadContract(t *testing.T) {
	// Each part has a database of its own.
	run := func(name string, fn func(t *testing.T, e *uploadEnv)) {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) { fn(t, newUploadEnv(t, store)) })
		})
	}

	run("init, put, commit, get, delete", func(t *testing.T, e *uploadEnv) {
		var logs bytes.Buffer
		log.SetOutput(&logs)
		t.Cleanup(func() { log.SetOutput(nil) })
		data := pngHeader + strings.Repeat("\x00\xff", 50<<10)
		size := int64(len(data))
		up := e.init("../x/Größe.png", "image/png", len(data))
		id := up.GetUploadId()
		if !strings.HasPrefix(id, "upl_") || up.GetMethod() != "PUT" || up.GetHeaders()["Content-Length"] != fmt.Sprint(size) ||
			up.GetHeaders()["Content-Type"] != "application/octet-stream" || !strings.Contains(up.GetUploadUrl(), "/fort-a/hive/pending/"+id+"?") || up.GetExpiresAt() == nil {
			t.Errorf("init = %v", up)
		}
		e.wantQuota(0, size)
		e.commit(http.StatusConflict, id) // not sent yet
		if code := e.put(up, data); code != http.StatusOK {
			t.Fatalf("PUT = %d", code)
		}
		if got := strings.TrimSpace(string(e.expect(http.StatusOK, http.MethodGet, e.path(""), "root-tok", nil))); got != "{}" {
			t.Errorf("listed before the commit: %s", got)
		}
		a := e.commit(http.StatusOK, id)
		if !strings.HasPrefix(a.GetId(), "att_") || a.GetFilename() != "Größe.png" || a.GetContentType() != "image/png" || a.GetSizeBytes() != size ||
			a.GetSha256() != "" || a.GetCreatedBy() != "root-admin" || a.GetCreatedAt() == nil {
			t.Errorf("attachment = %v", a)
		}
		e.wantQuota(size, 0)
		e.wantKeys(blobKey(a))
		if stored, err := e.store.GetDocumentAttachment(context.Background(), e.doc, a.GetId()); err != nil || stored.Data != nil || stored.StorageKey != blobKey(a) {
			t.Errorf("database row = %+v, %v", stored, err)
		}

		code, h, body := e.get(a.GetId(), "")
		if code != http.StatusOK || body != data || h.Get("Content-Type") != "image/png" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment; ") {
			t.Errorf("download = %d, %d bytes, %v", code, len(body), h)
		}
		if _, h, _ := e.get(a.GetId(), "?inline=1"); !strings.HasPrefix(h.Get("Content-Disposition"), "inline; ") {
			t.Errorf("inline = %v", h)
		}
		// Hive itself read the start of the file and nothing more.
		for _, r := range e.s3.Requests() {
			if !r.Presigned && r.Sent > domain.AttachmentSniffBytes {
				t.Errorf("Hive read %d bytes of %s", r.Sent, r.Key)
			}
		}

		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+a.GetId()), "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, e.path("/"+a.GetId()), "root-tok", nil)
		e.sweep(time.Second)
		e.wantKeys()
		e.wantQuota(0, 0)
		if l := logs.String(); !strings.Contains(l, "action=document.attachment.create") || !strings.Contains(l, "action=document.attachment.delete") || strings.Contains(l, "X-Amz-Signature") {
			t.Errorf("log:\n%s", l)
		}
	})

	run("signed length and headers", func(t *testing.T, e *uploadEnv) {
		up := e.init("a.bin", "", 4)
		for _, data := range []string{"", "123", "12345"} {
			if code := e.put(up, data); code != http.StatusForbidden {
				t.Errorf("PUT of %d bytes = %d, want 403", len(data), code)
			}
		}
		up.Headers["Content-Type"] = "text/html"
		if code := e.put(up, "1234"); code != http.StatusForbidden {
			t.Errorf("PUT with another type = %d, want 403", code)
		}
		e.wantKeys()
		// A storage that took another size anyway.
		e.s3.Put("fort-a/hive/pending/"+up.GetUploadId(), []byte("12345"))
		e.commit(http.StatusUnprocessableEntity, up.GetUploadId())
	})

	run("types are checked", func(t *testing.T, e *uploadEnv) {
		html := "<html><script>alert(1)</script></html>"
		for _, c := range []struct{ name, declared, data, want, inline string }{
			{"a.png", "image/png", pngHeader, "image/png", "inline"},
			{"a.png", "", pngHeader, "image/png", "inline"}, // by the extension
			{"a.png", "image/jpeg", pngHeader, "image/png", "inline"},
			{"a.gif", "image/gif", "GIF89a...", "image/gif", "inline"},
			{"a.jpg", "image/jpeg", "\xff\xd8\xff\xe0", "image/jpeg", "inline"},
			{"a.webp", "image/webp", "RIFF\x00\x00\x00\x00WEBPVP8 ", "image/webp", "inline"},
			{"html.png", "image/png", html, "application/octet-stream", "attachment"},
			{"svg.png", "IMAGE/PNG; a=b", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`, "application/octet-stream", "attachment"},
			{"late.png", "image/png", strings.Repeat(" ", 4096) + pngHeader, "application/octet-stream", "attachment"},
			{"a.html", "text/html", html, "text/html", "attachment"},
			{"a.svg", "image/svg+xml", "<svg/>", "image/svg+xml", "attachment"},
			{"a.xml", "application/xml", "<a/>", "application/xml", "attachment"},
			{"a.pdf", "application/pdf", "%PDF-", "application/pdf", "attachment"},
			{"a", "", pngHeader, "application/octet-stream", "attachment"},
		} {
			before := len(e.s3.Requests())
			a := e.attach(c.name, c.declared, c.data)
			if a.GetContentType() != c.want {
				t.Errorf("%s as %q = %s, want %s", c.name, c.declared, a.GetContentType(), c.want)
			}
			for _, r := range e.s3.Requests()[before:] {
				if r.Op() == "GET" && !domain.IsInlineImageType(c.declared) && c.name != "a.png" {
					t.Errorf("%s was read", c.name)
				}
			}
			_, h, _ := e.get(a.GetId(), "?inline=1")
			if kind, _, _ := strings.Cut(h.Get("Content-Disposition"), ";"); kind != c.inline || h.Get("Content-Type") != c.want {
				t.Errorf("%s: %s as %s, want %s as %s", c.name, kind, h.Get("Content-Type"), c.inline, c.want)
			}
		}
	})

	run("overwrite and replay", func(t *testing.T, e *uploadEnv) {
		good, evil := pngHeader+"good", "<html>evil!!"
		up := e.uploaded("a.png", "image/png", good)
		// The same size, sent between the check and the copy.
		e.s3.Before("COPY", func() {
			if code := e.put(up, evil); code != http.StatusOK {
				t.Errorf("overwrite = %d", code)
			}
		})
		e.commit(http.StatusConflict, up.GetUploadId())
		e.wantKeys("fort-a/hive/pending/" + up.GetUploadId())
		// And between the size and the type.
		e.put(up, good)
		e.s3.Before("GET", func() { e.put(up, evil) })
		e.commit(http.StatusConflict, up.GetUploadId())

		e.put(up, good)
		a := e.commit(http.StatusOK, up.GetUploadId())
		// The URL still works, but not for the attachment.
		if code := e.put(up, evil); code != http.StatusOK {
			t.Errorf("replay = %d", code)
		}
		if again := e.commit(http.StatusOK, up.GetUploadId()); again.GetId() != a.GetId() {
			t.Errorf("commit after the replay = %v", again)
		}
		if _, _, body := e.get(a.GetId(), ""); body != good {
			t.Errorf("attachment after the replay = %q", body)
		}
		e.wantQuota(int64(len(good)), 0)
		// What the replay and the failed copies left is removed.
		e.sweep(2 * time.Hour)
		e.wantKeys(blobKey(a))
		e.wantQuota(int64(len(good)), 0)
		e.commit(http.StatusNotFound, up.GetUploadId()) // forgotten
	})

	run("duplicate commits", func(t *testing.T, e *uploadEnv) {
		up := e.uploaded("a.txt", "text/plain", "hello")
		const n = 8
		ids := make([]string, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				code, out := e.do(http.MethodPost, e.path("/uploads/"+up.GetUploadId()+"/commit"), "root-tok", map[string]any{})
				var a hivev1.DocumentAttachment
				if err := wire.Unmarshal(out, &a); err != nil || code != http.StatusOK {
					t.Errorf("commit = %d %s", code, out)
				}
				ids[i] = a.GetId()
			})
		}
		wg.Wait()
		for _, id := range ids {
			if id == "" || id != ids[0] {
				t.Fatalf("commits made %v", ids)
			}
		}
		if list, err := e.store.ListDocumentAttachments(context.Background(), e.doc); err != nil || len(list) != 1 {
			t.Errorf("attachments = %v, %v", list, err)
		}
		e.wantQuota(5, 0)
		e.sweep(2 * time.Hour)
		e.wantKeys("fort-a/hive/blobs/" + ids[0])
		e.wantQuota(5, 0)

		// After the attachment was deleted, a commit doesn't bring it back.
		up = e.uploaded("b.txt", "text/plain", "hello")
		b := e.commit(http.StatusOK, up.GetUploadId())
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+b.GetId()), "root-tok", nil)
		e.commit(http.StatusNotFound, up.GetUploadId())
	})

	run("commit against delete", func(t *testing.T, e *uploadEnv) {
		up := e.uploaded("a.txt", "text/plain", "hello")
		e.s3.Before("COPY", func() {
			if err := e.store.DeleteDocument(context.Background(), e.doc, nil, domain.ActorNamed("ann")); err != nil {
				t.Error(err)
			}
		})
		e.commit(http.StatusNotFound, up.GetUploadId())
		e.sweep(2 * time.Hour)
		e.wantKeys()
		e.wantQuota(0, 0)
	})

	run("storage failures keep the upload", func(t *testing.T, e *uploadEnv) {
		up := e.uploaded("a.png", "image/png", pngHeader)
		size := int64(len(pngHeader))
		for _, op := range []string{"HEAD", "GET", "COPY"} {
			for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusForbidden} {
				e.s3.Fail(op, status)
				e.commit(http.StatusServiceUnavailable, up.GetUploadId())
				e.sweep(time.Second)
				e.wantKeys("fort-a/hive/pending/" + up.GetUploadId())
				e.wantQuota(0, size)
			}
			e.s3.Fail(op, 0)
		}
		// The quota and the cleanup fail after the commit: the sweeper catches up.
		e.quota.fail(errors.New("down"))
		e.s3.Fail("DELETE", http.StatusInternalServerError)
		a := e.commit(http.StatusOK, up.GetUploadId())
		e.sweep(time.Hour)
		e.quota.fail(nil)
		e.s3.Fail("DELETE", 0)
		e.wantQuota(0, size)
		e.sweep(2 * time.Hour)
		e.sweep(3 * time.Hour)
		e.wantQuota(size, 0)
		e.wantKeys(blobKey(a))

		// So it does for a deletion.
		e.s3.Fail("DELETE", http.StatusInternalServerError)
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+a.GetId()), "root-tok", nil)
		e.sweep(time.Second)
		e.wantQuota(size, 0)
		e.s3.Fail("DELETE", 0)
		e.sweep(time.Second) // not due again yet
		e.wantKeys(blobKey(a))
		e.sweep(time.Hour)
		e.wantKeys()
		e.wantQuota(0, 0)
	})

	run("limits", func(t *testing.T, e *uploadEnv) {
		start := func(size int) int {
			code, _ := e.do(http.MethodPost, e.path("/uploads"), "root-tok", map[string]any{"filename": "a", "size_bytes": size})
			return code
		}
		for what, c := range map[string]struct {
			body map[string]any
			want int
		}{
			"too large":  {map[string]any{"filename": "a", "size_bytes": domain.DefaultMaxAttachmentBytes + 1}, http.StatusRequestEntityTooLarge},
			"empty":      {map[string]any{"filename": "a", "size_bytes": 0}, http.StatusUnprocessableEntity},
			"negative":   {map[string]any{"filename": "a", "size_bytes": -1}, http.StatusUnprocessableEntity},
			"no size":    {map[string]any{"filename": "a"}, http.StatusUnprocessableEntity},
			"bad name":   {map[string]any{"filename": "..", "size_bytes": 1}, http.StatusUnprocessableEntity},
			"bad type":   {map[string]any{"filename": "a", "size_bytes": 1, "content_type": "nope"}, http.StatusUnprocessableEntity},
			"bad sha256": {map[string]any{"filename": "a", "size_bytes": 1, "sha256": "XY"}, http.StatusUnprocessableEntity},
		} {
			if code, out := e.do(http.MethodPost, e.path("/uploads"), "root-tok", c.body); code != c.want {
				t.Errorf("%s = %d, want %d (%s)", what, code, c.want, out)
			}
		}

		// Concurrent uploads share the quota.
		e.quota.limit = 3 << 20
		var mu sync.Mutex
		codes := map[int]int{}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				code := start(1 << 20)
				mu.Lock()
				defer mu.Unlock()
				codes[code]++
			})
		}
		wg.Wait()
		if codes[http.StatusCreated] != 3 || codes[http.StatusConflict] != 5 {
			t.Errorf("uploads over the quota = %v", codes)
		}
		e.wantQuota(0, 3<<20)
		e.quota.limit = 1 << 30
		e.quota.fail(errors.New("down"))
		if code := start(1); code != http.StatusServiceUnavailable {
			t.Errorf("upload without a quota service = %d", code)
		}
		e.quota.fail(nil)

		// Pending uploads count for the document: 3 MiB, then 40 MiB, then 7 MiB.
		for _, size := range []int{10 << 20, 10 << 20, 10 << 20, 10 << 20, 7 << 20} {
			if code := start(size); code != http.StatusCreated {
				t.Errorf("upload of %d = %d", size, code)
			}
		}
		if code := start(1); code != http.StatusConflict {
			t.Errorf("upload over the total = %d", code)
		}
		// Abandoned ones no longer do once they are reaped.
		e.sweep(time.Hour)
		e.wantQuota(0, 0)
		for i := range domain.MaxDocumentAttachments {
			if code := start(1); code != http.StatusCreated {
				t.Errorf("upload %d = %d", i, code)
			}
		}
		if code := start(1); code != http.StatusConflict {
			t.Errorf("51st upload = %d", code)
		}
		for range uploadRate {
			start(1)
		}
		if code := start(1); code != http.StatusTooManyRequests {
			t.Errorf("upload over the rate = %d", code)
		}
	})

	run("expired uploads are reaped", func(t *testing.T, e *uploadEnv) {
		kept := e.attach("kept.txt", "", "kept")
		up := e.uploaded("a.txt", "", "hello")
		e.sweep(20 * time.Minute) // the URL has ended, the upload not yet
		e.wantQuota(4, 5)
		e.s3.Fail("DELETE", http.StatusInternalServerError)
		e.sweep(time.Hour)
		e.wantQuota(4, 5)
		e.commit(http.StatusGone, up.GetUploadId())
		e.s3.Fail("DELETE", 0)
		e.sweep(2 * time.Hour)
		e.wantQuota(4, 0)
		e.wantKeys(blobKey(kept))
		e.commit(http.StatusNotFound, up.GetUploadId())
	})

	run("deleting a document deletes its objects", func(t *testing.T, e *uploadEnv) {
		e.attach("a.txt", "", "one")
		e.attach("b.txt", "", "two")
		e.uploaded("pending.txt", "", "three")
		if err := e.store.DeleteDocument(context.Background(), e.doc, nil, domain.ActorNamed("ann")); err != nil {
			t.Fatal(err)
		}
		e.sweep(time.Second)
		if keys := e.s3.Keys(); len(keys) != 1 || !strings.Contains(keys[0], "/pending/") {
			t.Errorf("objects = %v", keys)
		}
		e.wantQuota(0, 5)
		e.sweep(time.Hour)
		e.wantKeys()
		e.wantQuota(0, 0)
	})

	// refundAfterCrash deletes an attachment of 5 bytes and sweeps with quota,
	// first with a crash between the refund and the end of the deletion.
	refundAfterCrash := func(t *testing.T, e *uploadEnv, quota domain.AttachmentQuota) (deletionID string) {
		t.Helper()
		ctx := context.Background()
		e.objects = NewAttachmentObjects(e.objects.storage, quota)
		e.attach("kept.txt", "", "kept")
		a := e.attach("a.txt", "", "hello")
		e.wantQuota(9, 0)
		// The quota never counted this one.
		if err := e.store.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: "odel_att_uncounted", StorageKey: "fort-a/hive/blobs/att_uncounted"}, time.Now()); err != nil {
			t.Fatal(err)
		}
		e.sweep(time.Second)
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/"+a.GetId()), "root-tok", nil)
		if err := e.objects.Sweep(ctx, crashStore{e.store}, time.Now().Add(time.Second)); !errors.Is(err, errCrash) {
			t.Fatalf("sweep with a crash = %v", err)
		}
		e.wantQuota(4, 0)
		e.sweep(time.Hour)
		e.sweep(2 * time.Hour) // nothing is left to do
		return "odel_" + a.GetId()
	}

	run("quota with deletion IDs", func(t *testing.T, e *uploadEnv) {
		q := &keyedQuota{plainQuota: plainQuota{testQuota: e.quota}, refunded: map[string]bool{}}
		id := refundAfterCrash(t, e, q)
		if want := []refundCall{{id, 5}, {id, 5}}; !slices.Equal(q.calls, want) {
			t.Errorf("calls = %v, want %v", q.calls, want)
		}
		e.wantQuota(4, 0)
	})

	run("quota without deletion IDs", func(t *testing.T, e *uploadEnv) {
		q := &plainQuota{testQuota: e.quota}
		refundAfterCrash(t, e, q)
		if want := []refundCall{{"", 5}, {"", 5}}; !slices.Equal(q.calls, want) {
			t.Errorf("calls = %v, want %v", q.calls, want)
		}
		e.wantQuota(-1, 0) // Delete can't tell the retry
	})

	run("denials", func(t *testing.T, e *uploadEnv) {
		ctx := context.Background()
		e.grant("carol", "team-a", "team:memory:write")
		body := map[string]any{"filename": "a", "size_bytes": 5}
		teamDoc := "/v1/documents/doc_team_memory/attachments"
		e.expect(http.StatusForbidden, http.MethodPost, teamDoc+"/uploads", "reader-tok", body)
		e.expect(http.StatusNotFound, http.MethodPost, "/v1/documents/doc_none/attachments/uploads", "root-tok", body)

		var up hivev1.InitDocumentAttachmentUploadResponse
		if err := wire.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, teamDoc+"/uploads", "root-tok", body), &up); err != nil {
			t.Fatal(err)
		}
		e.put(&up, "hello")
		commit := "/uploads/" + up.GetUploadId() + "/commit"
		// Carol may write the document, but it isn't her upload.
		e.expect(http.StatusCreated, http.MethodPost, teamDoc+"/uploads", "carol-tok", body)
		e.expect(http.StatusNotFound, http.MethodPost, teamDoc+commit, "carol-tok", nil)
		e.expect(http.StatusForbidden, http.MethodPost, teamDoc+commit, "reader-tok", nil)
		e.expect(http.StatusNotFound, http.MethodPost, e.path(commit), "root-tok", nil) // another document
		// The rights and the memory switch count at the commit too.
		e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "root-tok", map[string]any{"memory": "disabled"})
		e.expect(http.StatusConflict, http.MethodPost, teamDoc+commit, "root-tok", nil)
		e.expect(http.StatusConflict, http.MethodPost, teamDoc+"/uploads", "root-tok", body)
		e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "root-tok", map[string]any{"memory": "enabled"})
		var a hivev1.DocumentAttachment
		if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodPost, teamDoc+commit, "root-tok", nil), &a); err != nil {
			t.Fatal(err)
		}
		if rr := e.download("reader-tok", teamDoc+"/"+a.GetId(), ""); rr.Code != http.StatusForbidden || rr.Header().Get("Location") != "" {
			t.Errorf("download without rights = %d", rr.Code)
		}
		e.grant("rita", "team-a", "memory:read", "team:read")
		if rr := e.download("reader-tok", teamDoc+"/"+a.GetId(), ""); rr.Code != http.StatusTemporaryRedirect {
			t.Errorf("download by a reader = %d", rr.Code)
		}

		// A key of another Fort is neither signed nor deleted.
		foreign := "fort-b/hive/blobs/att_x"
		e.s3.Put(foreign, []byte("x"))
		fu := &domain.AttachmentUpload{ID: "upl_x", DocumentID: e.doc, OwnerActor: "x", Filename: "x", SizeBytes: 1, StagingKey: "fort-b/hive/pending/upl_x", ExpiresAt: time.Now().Add(time.Minute)}
		fa := &domain.DocumentAttachment{ID: "att_x", DocumentID: e.doc, Filename: "x", ContentType: "a/b", SizeBytes: 1, StorageKey: foreign}
		for _, err := range []error{
			e.store.CreateAttachmentUpload(ctx, fu),
			e.store.QueueObjectDeletion(ctx, &domain.ObjectDeletion{ID: domain.PromotionDeletionID("att_x"), StorageKey: foreign}, time.Now().Add(time.Hour)),
			e.store.CommitAttachmentUpload(ctx, "upl_x", fa),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		e.expect(http.StatusServiceUnavailable, http.MethodGet, e.path("/att_x"), "root-tok", nil)
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/att_x"), "root-tok", nil)
		e.sweep(3 * time.Hour)
		if e.s3.Object(foreign) == nil {
			t.Error("the object of another Fort was deleted")
		}
	})

	run("files never pass through Hive", func(t *testing.T, e *uploadEnv) {
		if code, out := e.upload("root-tok", e.doc, "a", "", "x", nil); code != http.StatusConflict || !strings.Contains(string(out), "/attachments/uploads") {
			t.Errorf("multipart upload = %d %s", code, out)
		}
		a := e.attach("a.txt", "", "hello")
		deps := MCPDeps{Store: guardMemoryWrites(e.store), AttachmentObjects: e.objects}
		doc, err := e.store.GetDocument(context.Background(), e.doc)
		if err != nil {
			t.Fatal(err)
		}
		tool := func(fn func(context.Context, MCPDeps, *domain.Document, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) string {
			req := mcp.CallToolRequest{}
			req.Params.Arguments = args
			res, err := fn(context.Background(), deps, doc, req)
			if err != nil {
				t.Fatal(err)
			}
			return errIf(t, res)
		}
		if text := tool(uploadAttachmentTool, map[string]any{"filename": "f", "content": "x"}); !strings.Contains(text, "attachments add") {
			t.Errorf("upload tool = %q", text)
		}
		if text := tool(getAttachmentTool, map[string]any{"attachment_id": a.GetId()}); !strings.Contains(text, "attachments get "+e.doc+" "+a.GetId()) || strings.Contains(text, "X-Amz") {
			t.Errorf("get tool = %q", text)
		}

		// A file from before the object storage is still in the database.
		old := &domain.DocumentAttachmentData{DocumentAttachment: domain.DocumentAttachment{ID: "att_old", DocumentID: e.doc, Filename: "old.txt"}, Data: []byte("old")}
		if err := e.store.CreateDocumentAttachment(context.Background(), old); err != nil {
			t.Fatal(err)
		}
		if rr := e.download("root-tok", e.path("/att_old"), ""); rr.Code != http.StatusOK || rr.Body.String() != "old" || rr.Header().Get("ETag") != `"`+old.SHA256+`"` {
			t.Errorf("old file = %d %q", rr.Code, rr.Body)
		}
		e.expect(http.StatusNoContent, http.MethodDelete, e.path("/att_old"), "root-tok", nil)
		e.sweep(time.Second)
		e.wantKeys(blobKey(a))

		// Without the storage, its files can't be had, but nothing breaks.
		e.srv = NewServer(ServerConfig{OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"}, Health: NewHealthService(), Store: e.store})
		e.expect(http.StatusServiceUnavailable, http.MethodGet, e.path("/"+a.GetId()), "root-tok", nil)
	})

	t.Run("database fallback", func(t *testing.T) {
		forEachTestStore(t, func(t *testing.T, store domain.Store) {
			e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
			base := "/v1/documents/" + attachmentDocs(t, e)[domain.DocumentKindOrgMemory] + "/attachments"
			e.expect(http.StatusMethodNotAllowed, http.MethodPost, base+"/uploads", "root-tok", map[string]any{"filename": "a", "size_bytes": 1})
			e.expect(http.StatusMethodNotAllowed, http.MethodPost, base+"/uploads/upl_1/commit", "root-tok", map[string]any{})
			a := e.mustUpload("root-tok", "doc_org_memory", "a.txt", "", "hello")
			if rr := e.download("root-tok", base+"/"+a.GetId(), ""); rr.Code != http.StatusOK || rr.Body.String() != "hello" || a.GetSha256() == "" {
				t.Errorf("download = %d %q", rr.Code, rr.Body)
			}
		})
	})
}

// TestPresignedURLIsSecret checks that an upload URL is not in the error of a
// storage that can't be reached.
func TestPresignedURLIsSecret(t *testing.T) {
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	e := newUploadEnv(t, store)
	up := e.init("a", "", 1)
	host, _ := url.Parse(e.s3.URL)
	e.s3.Server.Close()
	code, out := e.do(http.MethodPost, e.path("/uploads/"+up.GetUploadId()+"/commit"), "root-tok", nil)
	if code != http.StatusServiceUnavailable || strings.Contains(string(out), host.Host) || strings.Contains(string(out), "fort-a") {
		t.Errorf("commit = %d %s", code, out)
	}
}
