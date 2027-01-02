// SPDX-License-Identifier: Apache-2.0
package embed_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/s3/s3test"
	"github.com/Work-Fort/Hive/pkg/embed"
)

// TestCloudModeZeroHostDisk runs Hive as WorkFort Cloud does, where only
// PostgreSQL may use the host's disk. Every directory that a program writes to
// by default is read-only, so that a write fails, and a failed write must show
// up as a bad response, a log line or a new file.
func TestCloudModeZeroHostDisk(t *testing.T) {
	for name, storage := range map[string]bool{"files in the database": false, "files in object storage": true} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite in memory", func(t *testing.T) { testZeroHostDisk(t, ":memory:", storage) })
			t.Run("postgres", func(t *testing.T) { testZeroHostDisk(t, postgresDSNs(t)[0], storage) })
		})
	}
}

func testZeroHostDisk(t *testing.T, dsn string, storage bool) {
	idp := startIDP(t)
	logs := captureLogs(t)
	root := readOnlyHost(t)

	cfg := embed.Config{
		Version: "cloud", DatabaseDSN: dsn, NoLocalDisk: true, BootstrapAdmins: []string{"admin"},
		OIDCIssuer: idp.URL, OIDCAudiences: []string{"hive"}, MetricsEnabled: true,
		PolicyPollInterval: 20 * time.Millisecond, SweeperInterval: 20 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	}
	if storage {
		store := s3test.New(t)
		cfg.AttachmentStorage = &embed.AttachmentStorageConfig{
			Endpoint: store.URL, Bucket: s3test.Bucket, AccessKeyID: s3test.AccessKey, SecretAccessKey: s3test.SecretKey, FortPrefix: "forts/a", IfNoneMatch: true,
		}
	}
	cfg.SetJWKSRefresh(50 * time.Millisecond)
	m := start(t, cfg)
	h := m.Handler()
	exerciseModule(t, m, idp.token(t), storage)

	// New signing keys: the next refresh has them.
	old := idp.token(t)
	idp.rotate(t)
	token := idp.token(t)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		code, body := call(t, h, "GET", "/v1/teams", token, nil)
		if code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("token of the new key = %d: %s", code, body)
		}
	}
	expect(t, h, http.StatusUnauthorized, "GET", "/v1/teams", old, nil)

	closeModule(t, m)
	wantNoGoroutines(t)
	wantEmpty(t, root)
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "WARN") || strings.Contains(line, "ERRO") || strings.Contains(line, "cache") {
			t.Errorf("log: %s", line)
		}
	}
	if !strings.Contains(logs.String(), "Hive stopped") {
		t.Error("the log was not captured")
	}
}

// exerciseModule uses the REST and MCP APIs as an admin. storage says whether
// attachments are in an object storage.
func exerciseModule(t *testing.T, m *embed.Module, token string, storage bool) {
	t.Helper()
	h := m.Handler()
	id := func(body string) string {
		t.Helper()
		var v struct {
			ID         string `json:"id"`
			Attachment struct {
				ID string `json:"id"`
			} `json:"attachment"`
		}
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if v.ID == "" {
			v.ID = v.Attachment.ID
		}
		if v.ID == "" {
			t.Fatalf("no id in %s", body)
		}
		return v.ID
	}

	expect(t, h, http.StatusOK, "GET", "/v1/health", "", nil)
	if code, body := call(t, h, "GET", "/ui/health", "", nil); code >= 300 {
		t.Errorf("/ui/health = %d: %s", code, body)
	}
	expect(t, m.MetricsHandler(), http.StatusOK, "GET", "/metrics", "", nil)
	expect(t, h, http.StatusUnauthorized, "GET", "/v1/teams", "", nil)

	team := "/v1/teams/" + id(expect(t, h, http.StatusCreated, "POST", "/v1/teams", token, map[string]any{"name": "cloud"}))
	expect(t, h, http.StatusOK, "PATCH", team, token, map[string]any{"name": "cloud-2"})

	doc := "/v1/documents/" + id(expect(t, h, http.StatusCreated, "POST", team+"/memory", token, map[string]any{"title": "Note", "content": "one"}))
	expect(t, h, http.StatusOK, "PUT", doc, token, map[string]any{"title": "Note", "content": "two"})
	expect(t, h, http.StatusOK, "GET", doc+"/revisions", token, nil)
	expect(t, h, http.StatusOK, "GET", doc+"/revisions/1", token, nil)

	// The largest file allowed, which a buffering form parser would spill.
	file := bytes.Repeat([]byte("x"), domain.DefaultMaxAttachmentBytes)
	if storage {
		transferDirectly(t, h, strings.TrimPrefix(doc, "/v1/documents/"), token, file)
	} else {
		attachment := doc + "/attachments/" + id(upload(t, h, doc+"/attachments", token, file))
		if got := expect(t, h, http.StatusOK, "GET", attachment, token, nil); got != string(file) {
			t.Errorf("downloaded %d bytes, want %d", len(got), len(file))
		}
		expect(t, h, http.StatusNoContent, "DELETE", attachment, token, nil)
	}

	prompt := "/v1/base-prompts/" + id(expect(t, h, http.StatusCreated, "POST", "/v1/base-prompts", token, map[string]any{
		"name": "cloud", "content": "one", "provider_pattern": "*", "runtime_pattern": "*", "model_pattern": "*", "priority": 7, "enabled": true,
	}))
	expect(t, h, http.StatusOK, "PATCH", prompt, token, map[string]any{"content": "two"})
	expect(t, h, http.StatusNoContent, "DELETE", prompt, token, nil)

	expect(t, h, http.StatusOK, "PUT", "/v1/me/preferences/app", token, map[string]any{"theme": "dark"})
	expect(t, h, http.StatusOK, "GET", "/v1/me/preferences/app", token, nil)

	expect(t, h, http.StatusCreated, "POST", "/v1/policy/rules", token,
		map[string]any{"team": "*", "principals": []string{"reader"}, "capabilities": []string{"team:read"}})
	if err := m.ReloadPolicy(t.Context()); err != nil {
		t.Errorf("reload the policy: %v", err)
	}

	expect(t, h, http.StatusOK, "POST", "/mcp", token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"},
	}})

	expect(t, h, http.StatusNoContent, "DELETE", doc, token, nil)
	expect(t, h, http.StatusNoContent, "DELETE", team, token, nil)
}

// transferDirectly uploads, downloads and deletes an attachment as clients of
// an object storage do.
func transferDirectly(t *testing.T, h http.Handler, docID, token string, file []byte) {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	c := client.New(srv.URL, token)
	a, err := c.UploadDocumentAttachment(t.Context(), docID, client.AttachmentUpload{Filename: "big.txt", Data: file})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DownloadDocumentAttachment(t.Context(), docID, a.GetId())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, file) {
		t.Errorf("downloaded %d bytes, want %d", len(got.Data), len(file))
	}
	expect(t, h, http.StatusNoContent, "DELETE", "/v1/documents/"+docID+"/attachments/"+a.GetId(), token, nil)
}

func upload(t *testing.T, h http.Handler, path, token string, data []byte) string {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "big.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = form.Close()
	r := httptest.NewRequest("POST", path, &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload = %d: %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// readOnlyHost points the working, temporary, home and XDG directories at
// empty read-only ones below the directory it returns.
func readOnlyHost(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, env := range []string{"TMPDIR", "HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "PWD"} {
		dir := filepath.Join(root, env)
		if err := os.Mkdir(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		if env == "PWD" {
			t.Chdir(dir)
		} else {
			t.Setenv(env, dir)
		}
	}
	return root
}

// wantEmpty fails if the directories in root have entries.
func wantEmpty(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if rel, _ := filepath.Rel(root, path); strings.Contains(rel, string(filepath.Separator)) {
			t.Errorf("written to the disk: %s", rel)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLogs collects what Hive's services log during the test.
func captureLogs(t *testing.T) *logBuffer {
	t.Helper()
	b, previous := &logBuffer{}, log.Default()
	log.SetDefault(log.NewWithOptions(b, log.Options{Level: log.DebugLevel}))
	t.Cleanup(func() { log.SetDefault(previous) })
	return b
}

// idp is an OIDC issuer with one signing key.
type idp struct {
	*httptest.Server
	mu  sync.Mutex
	key jose.JSONWebKey
}

func startIDP(t *testing.T) *idp {
	t.Helper()
	p := &idp{}
	p.rotate(t)
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jwks" {
			p.mu.Lock()
			defer p.mu.Unlock()
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{p.key.Public()}})
			return
		}
		issuer := "http://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/jwks"})
	}))
	t.Cleanup(p.Close)
	return p
}

// rotate replaces the signing key.
func (p *idp) rotate(t *testing.T) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.key = jose.JSONWebKey{Key: key, KeyID: rand.Text(), Algorithm: string(jose.RS256), Use: "sig"}
}

// token returns a token of the user admin.
func (p *idp) token(t *testing.T) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(map[string]any{
		"iss": p.URL, "aud": "hive", "sub": "sub-admin", "preferred_username": "admin", "exp": time.Now().Add(time.Hour).Unix(),
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A host that passes DataDir anyway gets no files with PostgreSQL.
func TestCloudModeIgnoresDataDir(t *testing.T) {
	dsn := postgresDSNs(t)[0]
	cfg := testConfig(t, dsn, "admin")
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.OIDCIssuer = startIDP(t).URL
	closeModule(t, start(t, cfg))
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Errorf("DataDir exists: %v", err)
	}
}

func TestNoLocalDiskRefusesDiskSettings(t *testing.T) {
	const secret = "s3cret"
	for name, change := range map[string]func(*embed.Config){
		"DataDir":       func(c *embed.Config) { c.DataDir = t.TempDir() },
		"JWKSCacheFile": func(c *embed.Config) { c.JWKSCacheFile = filepath.Join(t.TempDir(), "jwks.json") },
		"LocalMode":     func(c *embed.Config) { c.LocalMode = true },
		"DatabaseDSN":   func(c *embed.Config) { c.DatabaseDSN = filepath.Join(t.TempDir(), secret+".db") },
		"postgres://":   func(c *embed.Config) { c.DatabaseDSN = "" },
		"AttachmentBackend": func(c *embed.Config) {
			c.AttachmentBackend, c.AttachmentDir = embed.AttachmentsInFS, t.TempDir()
		},
		"AttachmentDir": func(c *embed.Config) { c.AttachmentDir = t.TempDir() },
	} {
		t.Run(name, func(t *testing.T) {
			// Port 1 refuses connections, should the check not come first.
			cfg := embed.Config{DatabaseDSN: "postgres://hive:" + secret + "@127.0.0.1:1/hive", NoLocalDisk: true, Logger: quiet}
			change(&cfg)
			m, err := embed.Start(t.Context(), cfg)
			if err == nil {
				_ = m.Close(context.Background())
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), "NoLocalDisk") || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), secret) {
				t.Errorf("error = %v", err)
			}
		})
	}
}
