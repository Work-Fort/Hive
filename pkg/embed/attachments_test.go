// SPDX-License-Identifier: Apache-2.0
package embed_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/infra/s3/s3test"
	"github.com/Work-Fort/Hive/pkg/embed"
)

// fortQuota allows limit bytes.
type fortQuota struct {
	mu       sync.Mutex
	limit    int64
	used     int64
	reserved map[string]int64
}

func (q *fortQuota) Reserve(_ context.Context, id string, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.used+n > q.limit {
		return fmt.Errorf("fort: %w", embed.ErrAttachmentQuota)
	}
	q.reserved[id] = n
	return nil
}

func (q *fortQuota) Commit(_ context.Context, id string, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.reserved[id]; ok {
		delete(q.reserved, id)
		q.used += n
	}
	return nil
}

func (q *fortQuota) Release(_ context.Context, id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.reserved, id)
	return nil
}

func (q *fortQuota) Delete(_ context.Context, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.used -= n
	return nil
}

func (q *fortQuota) state() (int64, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.used, len(q.reserved)
}

// keyedFortQuota is a fortQuota that is told which deletion gives bytes back.
type keyedFortQuota struct {
	*fortQuota
	t       *testing.T
	deleted map[string]int64 // guarded by fortQuota.mu
}

var _ embed.AttachmentQuotaDeleter = (*keyedFortQuota)(nil)

func (q *keyedFortQuota) Delete(context.Context, int64) error {
	q.t.Error("Delete was called on an AttachmentQuotaDeleter")
	return nil
}

func (q *keyedFortQuota) DeleteObject(_ context.Context, id string, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.deleted[id]; !ok {
		q.deleted[id] = n
		q.used -= n
	}
	return nil
}

// countingWriter and countingReader count what passes through Hive.
type countingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w countingWriter) Write(p []byte) (int, error) {
	w.n.Add(int64(len(p)))
	return w.ResponseWriter.Write(p)
}

type countingReader struct {
	io.ReadCloser
	n *atomic.Int64
}

func (r countingReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.n.Add(int64(n))
	return n, err
}

// wantNotOnDisk fails if a file below dirs has marker in it.
func wantNotOnDisk(t *testing.T, marker string, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			data, err := os.ReadFile(path)
			if bytes.Contains(data, []byte(marker)) {
				t.Errorf("%s has bytes of the attachment", path)
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	}
}

func TestDirectObjectUploadContract(t *testing.T) {
	for name, keyed := range map[string]bool{"quota": false, "quota with deletion IDs": true} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { testDirectUpload(t, migratedDSN(t), keyed) })
			t.Run("postgres", func(t *testing.T) { testDirectUpload(t, postgresDSNs(t)[0], keyed) })
		})
	}
}

// testDirectUpload uses a quota that is an AttachmentQuotaDeleter if keyed.
func testDirectUpload(t *testing.T, dsn string, keyed bool) {
	store := s3test.New(t)
	quota := &fortQuota{limit: 5 << 20, reserved: map[string]int64{}}
	cfg := testConfig(t, dsn, "admin")
	cfg.AttachmentStorage = &embed.AttachmentStorageConfig{
		Endpoint: store.URL, Bucket: s3test.Bucket, AccessKeyID: s3test.AccessKey, SecretAccessKey: s3test.SecretKey, FortPrefix: "forts/a", IfNoneMatch: true,
	}
	cfg.AttachmentQuota = quota
	deleted := map[string]int64{}
	if keyed {
		cfg.AttachmentQuota = &keyedFortQuota{fortQuota: quota, t: t, deleted: deleted}
	}
	m := start(t, cfg)
	key := issueKey(t, dsn, "admin")

	var proxied atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = countingReader{r.Body, &proxied}
		m.Handler().ServeHTTP(countingWriter{w, &proxied}, r)
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, key)
	ctx := t.Context()
	role, err := c.CreateRole(ctx, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := c.CreateRoleDocument(ctx, role.ID, "Guide", "text")
	if err != nil {
		t.Fatal(err)
	}

	const marker = "attachment-marker-"
	data := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat(marker, 4<<20/len(marker)))
	a, err := c.UploadDocumentAttachment(ctx, doc.ID, client.AttachmentUpload{Filename: "Größe.png", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if a.GetContentType() != "image/png" || a.GetSizeBytes() != int64(len(data)) || a.GetSha256() != "" {
		t.Errorf("attachment = %v", a)
	}
	if used, reserved := quota.state(); used != int64(len(data)) || reserved != 0 {
		t.Errorf("quota = %d, %d", used, reserved)
	}
	got, err := c.DownloadDocumentAttachment(ctx, doc.ID, a.GetId())
	if err != nil || !bytes.Equal(got.Data, data) || got.Filename != "Größe.png" || got.ContentType != "image/png" || got.SHA256 != "" {
		t.Errorf("download = %d bytes, %v", len(got.Data), err)
	}
	if n := proxied.Load(); n > 64<<10 {
		t.Errorf("%d bytes passed through Hive", n)
	}
	for _, r := range store.Requests() {
		if !r.Presigned && r.Sent > 4096 {
			t.Errorf("Hive read %d bytes of %s", r.Sent, r.Key)
		}
		if r.Presigned && (r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "") {
			t.Errorf("the client sent its credentials to the storage")
		}
	}
	dirs := []string{cfg.DataDir}
	if filepath.IsAbs(dsn) {
		dirs = append(dirs, filepath.Dir(dsn))
	}
	wantNotOnDisk(t, marker, dirs...)

	if _, err := c.UploadDocumentAttachment(ctx, doc.ID, client.AttachmentUpload{Filename: "b", Data: data}); !errors.Is(err, client.ErrConflict) {
		t.Errorf("upload over the quota = %v", err)
	}

	// The module's own sweeper deletes the object and gives the bytes back.
	if err := c.DeleteRole(ctx, role.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		used, reserved := quota.state()
		if used == 0 && reserved == 0 && len(store.Keys()) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after deleting the owner: quota %d, %d, objects %v", used, reserved, store.Keys())
		}
	}
	srv.Close()
	closeModule(t, m)
	wantNoGoroutines(t)
	if want := map[string]int64{"odel_" + a.GetId(): int64(len(data))}; keyed && !maps.Equal(deleted, want) {
		t.Errorf("deletions = %v, want %v", deleted, want)
	}
}

func TestEmbedAttachmentConfig(t *testing.T) {
	for what, change := range map[string]func(*embed.Config){
		"quota without storage": func(c *embed.Config) { c.AttachmentQuota = &fortQuota{} },
		"no prefix": func(c *embed.Config) {
			c.AttachmentStorage = &embed.AttachmentStorageConfig{Endpoint: "https://storage.example.com", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s"}
		},
	} {
		cfg := testConfig(t, migratedDSN(t), "admin")
		change(&cfg)
		if m, err := embed.Start(t.Context(), cfg); err == nil {
			closeModule(t, m)
			t.Errorf("%s: no error", what)
		}
	}
}
