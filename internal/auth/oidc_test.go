// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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
