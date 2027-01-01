// SPDX-License-Identifier: Apache-2.0
package embed_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/pkg/embed"
)

var quiet = slog.New(slog.DiscardHandler)

func testConfig(t *testing.T, dsn, admin string) embed.Config {
	t.Helper()
	return embed.Config{
		Version: "v-" + admin, DatabaseDSN: dsn, DataDir: t.TempDir(), FortID: admin,
		BootstrapAdmins: []string{admin}, PolicyPollInterval: 20 * time.Millisecond, SweeperInterval: 20 * time.Millisecond,
		MetricsEnabled: true, Logger: quiet,
		UIAssets: fstest.MapFS{"remoteEntry.js": {Data: []byte("// " + admin)}},
	}
}

func sqliteDSN(t *testing.T) string { return filepath.Join(t.TempDir(), "hive.db") }

// migrated is a database with the current schema. The migrations take seconds
// with -race, so that only tests of an empty database run them again.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "hive-embed")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "hive.db")
	store, err := infra.Open(path)
	if err != nil {
		return nil, err
	}
	// Closing checkpoints the WAL into the main file.
	if err := store.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func migratedDSN(t *testing.T) string {
	t.Helper()
	data, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	dsn := sqliteDSN(t)
	if err := os.WriteFile(dsn, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dsn
}

// issueKey writes an API key straight to the database, as 'hive admin' does.
func issueKey(t *testing.T, dsn, principal string) string {
	t.Helper()
	store, err := infra.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key, prefix, hash, err := hiveauth.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAPIKey(t.Context(), &domain.APIKey{
		ID: "ak_" + principal, Name: principal, Principal: principal, KeyPrefix: prefix, KeyHash: hash, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return key
}

func start(t *testing.T, cfg embed.Config) *embed.Module {
	t.Helper()
	m, err := embed.Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeModule(t, m) })
	return m
}

func closeModule(t *testing.T, m *embed.Module) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := m.Close(ctx); err != nil {
		t.Errorf("close: %v", err)
	}
}

func call(t *testing.T, h http.Handler, method, path, key string, body any) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func expect(t *testing.T, h http.Handler, want int, method, path, key string, body any) string {
	t.Helper()
	code, got := call(t, h, method, path, key, body)
	if code != want {
		t.Errorf("%s %s = %d, want %d: %s", method, path, code, want, got)
	}
	return got
}

// wantNoGoroutines fails if goroutines of Hive or its database pool remain.
func wantNoGoroutines(t *testing.T) {
	t.Helper()
	var left []string
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		buf := make([]byte, 4<<20)
		buf = buf[:runtime.Stack(buf, true)]
		left = nil
		for i, g := range strings.Split(string(buf), "\n\n") {
			if i == 0 { // this test
				continue
			}
			if strings.Contains(g, "Work-Fort/Hive/internal/") || strings.Contains(g, "database/sql.(*DB)") {
				left = append(left, g)
			}
		}
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines left:\n%s", len(left), strings.Join(left, "\n\n"))
		}
	}
}

// postgresDSNs creates two databases on the server of HIVE_TEST_POSTGRES_DSN.
func postgresDSNs(t *testing.T) []string {
	t.Helper()
	base := os.Getenv("HIVE_TEST_POSTGRES_DSN")
	if base == "" {
		t.Skip("set HIVE_TEST_POSTGRES_DSN to run with PostgreSQL")
	}
	// Keeps no pool, whose goroutine wantNoGoroutines would find.
	exec := func(query string) {
		db, err := sql.Open("pgx", base)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(query); err != nil {
			t.Error(err)
		}
	}
	var dsns []string
	for i := range 2 {
		name := fmt.Sprintf("hive_embed_test_%d_%d", os.Getpid(), i)
		exec("CREATE DATABASE " + name)
		t.Cleanup(func() { exec("DROP DATABASE " + name + " WITH (FORCE)") })
		u, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/" + name
		dsns = append(dsns, u.String())
	}
	return dsns
}

func TestEmbedConcurrentModulesIsolated(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testIsolated(t, []string{sqliteDSN(t), sqliteDSN(t)}) })
	t.Run("postgres", func(t *testing.T) { testIsolated(t, postgresDSNs(t)) })
}

func testIsolated(t *testing.T, dsns []string) {
	type fort struct {
		m                       *embed.Module
		h                       http.Handler
		admin, adminKey, reader string
	}
	forts := []*fort{{admin: "admin-a"}, {admin: "admin-b"}}
	// Both start at once on empty databases, so that the migrations overlap.
	var wg sync.WaitGroup
	for i, f := range forts {
		cfg := testConfig(t, dsns[i], f.admin)
		wg.Go(func() {
			m, err := embed.Start(t.Context(), cfg)
			if err != nil {
				t.Error(err)
				return
			}
			f.m, f.h = m, m.Handler()
		})
	}
	wg.Wait()
	for _, f := range forts {
		if f.m != nil {
			t.Cleanup(func() { closeModule(t, f.m) })
		}
	}
	if t.Failed() {
		return
	}
	a, b := forts[0], forts[1]

	for i, f := range forts {
		if f.m.Name() != "hive" || f.m.Prefix() != "/hive" {
			t.Errorf("name %q, prefix %q", f.m.Name(), f.m.Prefix())
		}
		expect(t, f.h, http.StatusOK, "GET", "/v1/health", "", nil)
		if got := expect(t, f.h, http.StatusOK, "GET", "/ui/health", "", nil); !strings.Contains(got, `"v-`+f.admin+`"`) {
			t.Errorf("/ui/health of %s = %s", f.admin, got)
		}
		if got := expect(t, f.h, http.StatusOK, "GET", "/ui/remoteEntry.js", "", nil); got != "// "+f.admin {
			t.Errorf("UI of %s = %q", f.admin, got)
		}
		if got := expect(t, f.m.MetricsHandler(), http.StatusOK, "GET", "/metrics", "", nil); !strings.Contains(got, `hive_build_info{version="v-`+f.admin+`"} 1`) {
			t.Errorf("metrics of %s have another version", f.admin)
		}
		if f.m.MTLSHandler() != nil || f.m.MTLSTLSConfig() != nil {
			t.Error("an mTLS handler without Config.MTLS")
		}
		f.adminKey = issueKey(t, dsns[i], f.admin)
		f.reader = issueKey(t, dsns[i], "reader")
	}

	// Data.
	expect(t, a.h, http.StatusCreated, "POST", "/v1/teams", a.adminKey, map[string]any{"name": "only-in-a"})
	if got := expect(t, a.h, http.StatusOK, "GET", "/v1/teams", a.adminKey, nil); !strings.Contains(got, "only-in-a") {
		t.Errorf("teams of a = %s", got)
	}
	if got := expect(t, b.h, http.StatusOK, "GET", "/v1/teams", b.adminKey, nil); strings.Contains(got, "only-in-a") {
		t.Errorf("teams of b = %s", got)
	}

	// Credentials.
	expect(t, b.h, http.StatusUnauthorized, "GET", "/v1/teams", a.adminKey, nil)
	expect(t, a.h, http.StatusUnauthorized, "GET", "/v1/teams", b.adminKey, nil)

	// Bootstrap admins: admin-a has a valid key for b, but no rights there.
	adminAInB := issueKey(t, dsns[1], a.admin)
	expect(t, b.h, http.StatusForbidden, "GET", "/v1/teams", adminAInB, nil)

	// Policies: the same principal in both, granted only in a.
	expect(t, a.h, http.StatusCreated, "POST", "/v1/policy/rules", a.adminKey,
		map[string]any{"team": "*", "principals": []string{"reader"}, "capabilities": []string{"team:read"}})
	expect(t, a.h, http.StatusOK, "GET", "/v1/teams", a.reader, nil)
	if err := b.m.ReloadPolicy(t.Context()); err != nil {
		t.Error(err)
	}
	expect(t, b.h, http.StatusForbidden, "GET", "/v1/teams", b.reader, nil)

	// Closing one leaves the other running.
	closeModule(t, a.m)
	expect(t, a.h, http.StatusServiceUnavailable, "GET", "/v1/teams", a.adminKey, nil)
	expect(t, b.h, http.StatusOK, "GET", "/v1/teams", b.adminKey, nil)
	closeModule(t, b.m)
	closeModule(t, b.m) // again
	wantNoGoroutines(t)

	// The data is still there for the next start.
	again := start(t, testConfig(t, dsns[0], a.admin))
	if got := expect(t, again.Handler(), http.StatusOK, "GET", "/v1/teams", a.adminKey, nil); !strings.Contains(got, "only-in-a") {
		t.Errorf("teams after the restart = %s", got)
	}
	closeModule(t, again)
	wantNoGoroutines(t)
}

// Open streams would otherwise keep Close and the host's server waiting.
func TestEmbedCloseEndsStreams(t *testing.T) {
	dsn := migratedDSN(t)
	m := start(t, testConfig(t, dsn, "admin"))
	key := issueKey(t, dsn, "admin")
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()

	ended := make(chan string, 2)
	paths := []string{"/v1/authz/invalidations/stream", "/mcp"}
	for _, path := range paths {
		req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "text/event-stream") {
			t.Fatalf("%s = %d, %s", path, resp.StatusCode, ct)
		}
		go func() {
			_, _ = io.Copy(io.Discard, resp.Body)
			ended <- path
		}()
	}
	closeModule(t, m)
	for range paths {
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("a stream is still open after Close")
		}
	}
	wantNoGoroutines(t)
}

func TestEmbedCloseHonorsContext(t *testing.T) {
	m, err := embed.Start(t.Context(), testConfig(t, migratedDSN(t), "admin"))
	if err != nil {
		t.Fatal(err)
	}
	// A client that takes no data keeps its request open.
	w := &stuckWriter{ResponseWriter: httptest.NewRecorder(), writing: make(chan struct{}), release: make(chan struct{})}
	defer close(w.release)
	go m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/v1/health", nil))
	<-w.writing
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := m.Close(ctx); err == nil || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Errorf("Close = %v", err)
	}
}

type stuckWriter struct {
	http.ResponseWriter
	once             sync.Once
	writing, release chan struct{}
}

func (w *stuckWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.writing) })
	<-w.release
	return len(p), nil
}

func TestEmbedStartFailureCleansUp(t *testing.T) {
	for name, change := range map[string]func(*embed.Config){
		"no database":        func(c *embed.Config) { c.DatabaseDSN, c.DataDir = "", "" },
		"bad database":       func(c *embed.Config) { c.DatabaseDSN = filepath.Join(c.DataDir, "none", "hive.db") },
		"public URL":         func(c *embed.Config) { c.PublicURL = "hive" },
		"JWKS URL alone":     func(c *embed.Config) { c.OIDCJWKSURL = "http://127.0.0.1:1/jwks" },
		"permission":         func(c *embed.Config) { c.PrivilegedPermissions = []string{"nonsense"} },
		"Flow URL":           func(c *embed.Config) { c.FlowURL = "flow" },
		"seed without local": func(c *embed.Config) { c.SeedFile = "seed.json" },
		"local with admins":  func(c *embed.Config) { c.LocalMode = true },
		"local without seed": func(c *embed.Config) {
			c.LocalMode, c.BootstrapAdmins, c.SeedFile = true, nil, filepath.Join(c.DataDir, "none.json")
		},
		// Fails last, when everything is open.
		"mTLS files": func(c *embed.Config) {
			c.OIDCIssuer, c.OIDCJWKSURL = "http://127.0.0.1:1", "http://127.0.0.1:1/jwks"
			c.MTLS = &embed.MTLSConfig{CertFile: "none", KeyFile: "none", ClientCAFile: "none"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t, migratedDSN(t), "admin")
			change(&cfg)
			if m, err := embed.Start(t.Context(), cfg); err == nil {
				closeModule(t, m)
				t.Fatal("no error")
			}
			wantNoGoroutines(t)
		})
	}
}

func TestEmbedLocalMode(t *testing.T) {
	key := "hvk_" + strings.Repeat("0a1b2c3d", 8)
	seed, err := json.Marshal(map[string]any{
		"schema": "workfort.local-seed/v1", "service": "hive",
		"oidc":          map[string]any{"issuer": "http://127.0.0.1:1", "jwks_url": "http://127.0.0.1:1/jwks", "audience": "workfort-local"},
		"human":         map[string]any{"sub": "human-sub", "username": "localuser", "role": "super_admin"},
		"identities":    []any{map[string]any{"username": "flow", "type": "service", "role": "admin", "keys": []any{key}}},
		"worker_policy": map[string]any{"principal_prefix": "local-worker-", "role": "local-worker"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, "", "")
	cfg.LocalMode, cfg.BootstrapAdmins, cfg.DisableUI = true, nil, true
	cfg.SeedFile = filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(cfg.SeedFile, seed, 0o400); err != nil {
		t.Fatal(err)
	}
	m := start(t, cfg)
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "hive.db")); err != nil {
		t.Errorf("default database: %v", err)
	}
	expect(t, m.Handler(), http.StatusOK, "GET", "/v1/teams", key, nil)
	expect(t, m.Handler(), 267, "GET", "/ui/health", "", nil)
}

func TestEmbedMTLS(t *testing.T) {
	dir := t.TempDir()
	// One certificate is the CA, the server and the client.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "admin"}, DNSNames: []string{"hive.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for path, data := range map[string][]byte{certFile: certPEM, keyFile: keyPEM} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cfg := testConfig(t, migratedDSN(t), "admin")
	cfg.MTLS = &embed.MTLSConfig{CertFile: certFile, KeyFile: keyFile, ClientCAFile: certFile}
	m := start(t, cfg)
	srv := httptest.NewUnstartedServer(m.MTLSHandler())
	srv.TLS = m.MTLSTLSConfig()
	srv.StartTLS()
	defer srv.Close()

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	get := func(certs ...tls.Certificate) (int, error) {
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "hive.test", Certificates: certs, MinVersion: tls.VersionTLS13}}
		defer tr.CloseIdleConnections()
		resp, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Get(srv.URL + "/v1/teams")
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return resp.StatusCode, nil
	}
	if code, err := get(pair); err != nil || code != http.StatusOK {
		t.Errorf("with a certificate: %d, %v", code, err)
	}
	if code, err := get(); err == nil {
		t.Errorf("without a certificate: %d", code)
	}
}

// connTracker records the state of every connection to a test server.
type connTracker struct {
	mu     sync.Mutex
	states map[net.Conn]http.ConnState
}

// trackedServer starts a server whose connections the tracker follows.
func trackedServer(t *testing.T, h http.Handler) (*httptest.Server, *connTracker) {
	t.Helper()
	c := &connTracker{states: make(map[net.Conn]http.ConnState)}
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ConnState = func(conn net.Conn, s http.ConnState) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.states[conn] = s
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, c
}

func (c *connTracker) counts() (total, open int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.states {
		if s != http.StateClosed {
			open++
		}
	}
	return len(c.states), open
}

// wantOpen fails unless a keep-alive connection is open.
func (c *connTracker) wantOpen(t *testing.T) {
	t.Helper()
	if total, open := c.counts(); open == 0 {
		t.Fatalf("no connection is open (%d seen), want a keep-alive connection", total)
	}
}

// wantClosed fails unless there were connections and all of them close well
// before the 90s idle timeout.
func (c *connTracker) wantClosed(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		total, open := c.counts()
		if total > 0 && open == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d connections are still open", open, total)
		}
	}
}

// A host that recycles modules would otherwise collect connections.
func TestEmbedCloseClosesIdleConnections(t *testing.T) {
	setup := func(t *testing.T) (cfg embed.Config, oidc, flow *connTracker) {
		oidcSrv, oidc := trackedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/jwks" {
				_, _ = io.WriteString(w, `{"keys":[]}`)
				return
			}
			issuer := "http://" + r.Host
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/jwks"})
		}))
		flowSrv, flow := trackedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"active":false}`)
		}))
		cfg = testConfig(t, migratedDSN(t), "admin")
		cfg.OIDCIssuer, cfg.FlowURL = oidcSrv.URL, flowSrv.URL
		return cfg, oidc, flow
	}

	t.Run("close", func(t *testing.T) {
		cfg, oidc, flow := setup(t)
		m := start(t, cfg)
		oidc.wantOpen(t)
		flow.wantOpen(t)
		closeModule(t, m)
		oidc.wantClosed(t)
		flow.wantClosed(t)
		wantNoGoroutines(t)
	})
	t.Run("failed start", func(t *testing.T) {
		cfg, oidc, flow := setup(t)
		// Fails after both connections were made.
		cfg.MTLS = &embed.MTLSConfig{CertFile: "none", KeyFile: "none", ClientCAFile: "none"}
		if m, err := embed.Start(t.Context(), cfg); err == nil {
			closeModule(t, m)
			t.Fatal("no error")
		}
		oidc.wantClosed(t)
		flow.wantClosed(t)
	})
}
