// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func startTestOIDCServer(t *testing.T) (*httptest.Server, *rsa.PrivateKey, string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	const kid = "test-kid-1"
	pubJWK := jose.JSONWebKey{
		Key:       &priv.PublicKey,
		KeyID:     kid,
		Algorithm: string(jose.RS256),
		Use:       "sig",
	}
	jwksBytes, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{pubJWK}})
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":   srv.URL,
			"jwks_uri": srv.URL + "/jwks",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBytes)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, priv, kid
}

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: priv}, (&jose.SignerOptions{}).WithHeader("kid", kid))
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatalf("serialize jwt: %v", err)
	}
	return raw
}

func TestOIDCProvider_ValidateAndDiskCache(t *testing.T) {
	srv, priv, kid := startTestOIDCServer(t)
	cacheFile := filepath.Join(t.TempDir(), "oidc-cache.json")

	ctx := context.Background()
	prov, err := NewOIDCProvider(ctx, OIDCConfig{
		Issuer:    srv.URL,
		ClientID:  "hive",
		Audiences: []string{"scope"},
		CacheFile: cacheFile,
	})
	if err != nil {
		t.Fatalf("NewOIDCProvider: %v", err)
	}
	defer prov.Close()

	now := time.Now()
	tok := signTestJWT(t, priv, kid, map[string]any{
		"iss":                srv.URL,
		"sub":                "sub-uuid-123",
		"aud":                []string{"hive"},
		"iat":                now.Unix(),
		"exp":                now.Add(time.Hour).Unix(),
		"preferred_username": "alice",
		"name":               "Alice Example",
		"groups":             []string{"admin", "human"},
	})

	id, err := prov.Validate(ctx, tok)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if id.Subject != "sub-uuid-123" {
		t.Errorf("Subject = %q, want sub-uuid-123", id.Subject)
	}
	if id.Username != "alice" {
		t.Errorf("Username = %q, want alice", id.Username)
	}
	if id.CanonicalName() != "alice" {
		t.Errorf("CanonicalName = %q, want alice", id.CanonicalName())
	}
	if !slices.Equal(id.Groups, []string{"admin", "human"}) {
		t.Errorf("Groups = %v, want [admin human]", id.Groups)
	}

	// Sub fallback when preferred_username is absent.
	tokNoPref := signTestJWT(t, priv, kid, map[string]any{
		"iss": srv.URL,
		"sub": "sub-only-user",
		"aud": "scope",
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	})
	id2, err := prov.Validate(ctx, tokNoPref)
	if err != nil {
		t.Fatalf("Validate sub-only: %v", err)
	}
	if id2.CanonicalName() != "sub-only-user" {
		t.Errorf("CanonicalName = %q, want sub-only-user", id2.CanonicalName())
	}

	// Disallowed audience rejected.
	tokBadAud := signTestJWT(t, priv, kid, map[string]any{
		"iss": srv.URL,
		"sub": "alice",
		"aud": "other-app",
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	})
	if _, err := prov.Validate(ctx, tokBadAud); err == nil {
		t.Fatal("expected bad audience to fail")
	}

	// Stop the IdP and verify a fresh provider starts from disk cache.
	srv.Close()
	prov2, err := NewOIDCProvider(ctx, OIDCConfig{
		Issuer:    srv.URL,
		ClientID:  "hive",
		CacheFile: cacheFile,
	})
	if err != nil {
		t.Fatalf("NewOIDCProvider offline: %v", err)
	}
	defer prov2.Close()

	id3, err := prov2.Validate(ctx, tok)
	if err != nil {
		t.Fatalf("Validate from disk cache: %v", err)
	}
	if id3.CanonicalName() != "alice" {
		t.Errorf("offline CanonicalName = %q, want alice", id3.CanonicalName())
	}
}

func TestOIDCProvider_DynamicMultiRootCACertReload(t *testing.T) {
	dir := t.TempDir()
	ca1, caKey1, ca1Path := writeTestCA(t, dir, "oidc-ca1")
	ca2, caKey2, ca2Path := writeTestCA(t, dir, "oidc-ca2")

	// Combined initial CA bundle so initial startup validates against CA1, and
	// later rotation to CA2 server cert + multi-root bundle succeeds live.
	srv1Cert, srv1Key := writeSignedLeaf(t, dir, "oidc-srv1", ca1, caKey1, "127.0.0.1", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	srv2Cert, srv2Key := writeSignedLeaf(t, dir, "oidc-srv2", ca2, caKey2, "127.0.0.1", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})

	ca1PEM, _ := os.ReadFile(ca1Path)
	ca2PEM, _ := os.ReadFile(ca2Path)
	caBundlePath := filepath.Join(dir, "oidc-ca.pem")
	if err := os.WriteFile(caBundlePath, ca1PEM, 0o600); err != nil {
		t.Fatalf("write initial oidc ca: %v", err)
	}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	const kid = "kid-rotate"
	jwksBytes, _ := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key:       &priv.PublicKey,
		KeyID:     kid,
		Algorithm: string(jose.RS256),
		Use:       "sig",
	}}})

	activePair, err := tls.LoadX509KeyPair(srv1Cert, srv1Key)
	if err != nil {
		t.Fatalf("load srv1 pair: %v", err)
	}
	var pairMu sync.RWMutex
	var issuerURL string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":   issuerURL,
			"jwks_uri": issuerURL + "/jwks",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBytes)
	})

	tlsSrv := httptest.NewUnstartedServer(mux)
	tlsSrv.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(_ *tls.ClientHelloInfo) (*tls.Config, error) {
			pairMu.RLock()
			cert := activePair
			pairMu.RUnlock()
			return &tls.Config{
				MinVersion:   tls.VersionTLS13,
				Certificates: []tls.Certificate{cert},
			}, nil
		},
	}
	tlsSrv.StartTLS()
	defer tlsSrv.Close()
	issuerURL = tlsSrv.URL

	prov, err := NewOIDCProvider(context.Background(), OIDCConfig{
		Issuer:     issuerURL,
		ClientID:   "hive",
		CACertPath: caBundlePath,
	})
	if err != nil {
		t.Fatalf("NewOIDCProvider over TLS: %v", err)
	}
	defer prov.Close()

	// Rotate IdP server certificate to CA2 and update CA bundle atomically with CA1+CA2.
	pair2, err := tls.LoadX509KeyPair(srv2Cert, srv2Key)
	if err != nil {
		t.Fatalf("load srv2 pair: %v", err)
	}
	pairMu.Lock()
	activePair = pair2
	pairMu.Unlock()
	tlsSrv.CloseClientConnections()

	// Confirm pre-rotation refresh fails against CA2.
	if err := prov.refresh(context.Background()); err == nil {
		t.Fatal("expected refresh against CA2 server cert to fail before CA bundle update")
	}

	tmpCA := filepath.Join(dir, "oidc-ca.tmp")
	if err := os.WriteFile(tmpCA, append(ca1PEM, ca2PEM...), 0o600); err != nil {
		t.Fatalf("write combined oidc ca: %v", err)
	}
	if err := os.Rename(tmpCA, caBundlePath); err != nil {
		t.Fatalf("rename oidc ca: %v", err)
	}

	if err := prov.refresh(context.Background()); err != nil {
		t.Fatalf("refresh after multi-root CA rotation failed: %v", err)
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

func TestOIDCProviderCloseClosesIdleConnections(t *testing.T) {
	srv, conns := trackedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jwks" {
			_, _ = w.Write([]byte(`{"keys":[]}`))
			return
		}
		issuer := "http://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/jwks"})
	}))
	prov, err := NewOIDCProvider(t.Context(), OIDCConfig{Issuer: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer prov.Close()
	conns.wantOpen(t)
	prov.Close()
	conns.wantClosed(t)
}
