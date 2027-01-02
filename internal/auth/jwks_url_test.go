// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/log"
)

func claimsFor(iss, aud string) map[string]any {
	now := time.Now()
	return map[string]any{"iss": iss, "aud": aud, "sub": "sub-1", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
}

func newProvider(t *testing.T, cfg OIDCConfig) *OIDCProvider {
	t.Helper()
	p, err := NewOIDCProvider(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewOIDCProvider: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestOIDCProvider_ExplicitJWKSURL(t *testing.T) {
	keys, priv, kid := startTestOIDCServer(t)
	contacted := make(chan string, 10)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted <- r.URL.Path
		http.NotFound(w, r)
	}))
	defer issuer.Close()

	p := newProvider(t, OIDCConfig{Issuer: issuer.URL, JWKSURL: keys.URL + "/jwks", Audiences: []string{"workfort-local"}})
	for _, c := range []struct {
		name, iss, aud string
		ok             bool
	}{
		{"valid", issuer.URL, "workfort-local", true},
		{"issuer is the key server", keys.URL, "workfort-local", false},
		{"issuer with trailing slash", issuer.URL + "/", "workfort-local", false},
		{"wrong audience", issuer.URL, "other", false},
	} {
		_, err := p.Validate(context.Background(), signTestJWT(t, priv, kid, claimsFor(c.iss, c.aud)))
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
	select {
	case path := <-contacted:
		t.Errorf("the issuer was contacted: %s", path)
	default:
	}

	if _, err := NewOIDCProvider(context.Background(), OIDCConfig{JWKSURL: keys.URL + "/jwks"}); err == nil {
		t.Error("JWKS URL without issuer accepted")
	}
	if _, err := NewOIDCProvider(context.Background(), OIDCConfig{Issuer: issuer.URL, JWKSURL: "pylon/jwks"}); err == nil {
		t.Error("relative JWKS URL accepted")
	}
}

func TestOIDCProvider_CacheBelongsToIssuerAndJWKSURL(t *testing.T) {
	srv, _, _ := startTestOIDCServer(t)
	const dead = "http://127.0.0.1:1"
	explicit := OIDCConfig{Issuer: srv.URL, JWKSURL: srv.URL + "/jwks"}
	discovered := OIDCConfig{Issuer: srv.URL}

	for _, c := range []struct {
		name         string
		fill, reopen OIDCConfig
		want         bool
	}{
		{"same explicit URL", explicit, explicit, true},
		{"same discovery issuer", discovered, discovered, true},
		{"other issuer", explicit, OIDCConfig{Issuer: dead, JWKSURL: explicit.JWKSURL}, false},
		{"other JWKS URL", explicit, OIDCConfig{Issuer: srv.URL, JWKSURL: dead + "/jwks"}, false},
		{"explicit, then discovery", explicit, discovered, false},
		{"discovery, then explicit", discovered, explicit, false},
		{"other discovery issuer", discovered, OIDCConfig{Issuer: dead}, false},
	} {
		c.fill.CacheFile = filepath.Join(t.TempDir(), "cache.json")
		newProvider(t, c.fill)
		// loadCache alone shows what an unreachable server would leave us with.
		p := &OIDCProvider{cfg: c.reopen}
		p.cfg.CacheFile = c.fill.CacheFile
		if err := p.loadCache(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if p.hasKeys() != c.want {
			t.Errorf("%s: cached keys used = %v, want %v", c.name, p.hasKeys(), c.want)
		}
	}
}

type fixedValidator Identity

func (v fixedValidator) Validate(context.Context, string) (Identity, error) { return Identity(v), nil }

func TestMiddleware_ReservedSubject(t *testing.T) {
	const sub = "human-sub"
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, c := range []struct {
		name string
		id   Identity
		want int
	}{
		{"the human", Identity{Subject: sub, Username: "localuser", AuthMethod: "oidc"}, http.StatusOK},
		{"the human without a username", Identity{Subject: sub, Username: sub, AuthMethod: "oidc"}, http.StatusOK},
		{"someone else", Identity{Subject: "other", Username: "localuser", AuthMethod: "oidc"}, http.StatusOK},
		{"another user named like the sub", Identity{Subject: "other", Username: sub, AuthMethod: "oidc"}, http.StatusUnauthorized},
		{"api key", Identity{Subject: sub, Username: sub, AuthMethod: "api_key"}, http.StatusUnauthorized},
	} {
		mw := NewMiddleware(MiddlewareOptions{JWTValidator: fixedValidator(c.id), APIKeyValidator: fixedValidator(c.id), ReservedSubject: sub})
		for _, token := range []string{"jwt", APIKeyPrefix + "x"} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rr := httptest.NewRecorder()
			mw(ok).ServeHTTP(rr, req)
			if rr.Code != c.want {
				t.Errorf("%s: status = %d, want %d", c.name, rr.Code, c.want)
			}
		}
	}

	for cn, want := range map[string]int{sub: http.StatusUnauthorized, "agent-1": http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{Subject: pkix.Name{CommonName: cn}}}}}
		rr := httptest.NewRecorder()
		NewMiddleware(MiddlewareOptions{MTLSOnly: true, ReservedSubject: sub})(ok).ServeHTTP(rr, req)
		if rr.Code != want {
			t.Errorf("certificate %s: status = %d, want %d", cn, rr.Code, want)
		}
	}
}

func TestParseAPIKey(t *testing.T) {
	plain, prefix, hash, err := GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if p, h, err := ParseAPIKey(plain); err != nil || p != prefix || h != hash {
		t.Errorf("ParseAPIKey(generated) = %q, %q, %v", p, h, err)
	}
	for _, bad := range []string{"", plain[:67], plain + "0", "sfk_" + plain[4:], plain[:67] + "z"} {
		if _, _, err := ParseAPIKey(bad); err == nil || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("ParseAPIKey(%q) err = %v", bad, err)
		}
	}
}

func TestOIDCProvider_ShutdownDuringRefreshIsNoFailure(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Default()
	log.SetDefault(log.New(&logs))
	t.Cleanup(func() { log.SetDefault(previous) })

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var fetches atomic.Int32
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fetches.Add(1) > 1 {
			stop()
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"keys":[{"kty":"oct","kid":"a","k":"AAAA"}]}`))
	}))
	defer keys.Close()

	p, err := NewOIDCProvider(ctx, OIDCConfig{Issuer: keys.URL, JWKSURL: keys.URL, RefreshInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	<-p.doneCh
	if n := fetches.Load(); n != 2 {
		t.Errorf("%d fetches, want 2", n)
	}
	if logs.Len() != 0 {
		t.Errorf("log: %s", logs.String())
	}
}
