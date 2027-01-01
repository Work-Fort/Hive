// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jwt"
)

// startOIDCStub starts an in-process OIDC issuer serving:
//   - GET /.well-known/openid-configuration
//   - GET /jwks
//
// Returns the issuer base URL, a stop function, and signJWT for minting RS256
// tokens with sub, preferred_username, name, and groups claims, plus any
// extra claims (agentClaims marks an agent token).
func startOIDCStub() (issuerURL string, stop func(), signJWT func(sub, preferredUsername, name string, groups []string, extra ...map[string]any) string) {
	return startOIDCStubFor("", "hive")
}

// agentClaims is the claim Hive's default --oidc-agent-claim (type=agent)
// reads as an agent token; OIDC tokens without it are people.
var agentClaims = map[string]any{"type": "agent"}

// startOIDCStubFor is startOIDCStub with tokens that name iss (when set) and
// aud instead of the stub itself.
func startOIDCStubFor(iss, aud string) (stubURL string, stop func(), signJWT func(sub, preferredUsername, name string, groups []string, extra ...map[string]any) string) {
	rawKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(fmt.Sprintf("oidc_stub: generate RSA key: %v", err))
	}

	privJWK, err := jwk.Import[jwk.Key](rawKey)
	if err != nil {
		panic(fmt.Sprintf("oidc_stub: create JWK from private key: %v", err))
	}
	_ = privJWK.Set(jwk.KeyIDKey, "test-key-1")
	_ = privJWK.Set(jwk.AlgorithmKey, jwa.RS256())

	privSet := jwk.NewSet()
	_ = privSet.AddKey(privJWK)

	pubSet, err := jwk.PublicSetOf(privSet)
	if err != nil {
		panic(fmt.Sprintf("oidc_stub: derive public key set: %v", err))
	}
	jwksBytes, err := json.Marshal(pubSet)
	if err != nil {
		panic(fmt.Sprintf("oidc_stub: marshal JWKS: %v", err))
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(fmt.Sprintf("oidc_stub: listen: %v", err))
	}
	issuer := "http://" + ln.Addr().String()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":   issuer,
			"jwks_uri": issuer + "/jwks",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBytes)
	})

	srv := &http.Server{Handler: mux}
	go srv.Serve(ln) //nolint:errcheck

	stopFn := func() {
		srv.Close()
	}

	if iss == "" {
		iss = issuer
	}
	signFn := func(sub, preferredUsername, name string, groups []string, extra ...map[string]any) string {
		now := time.Now()
		b := jwt.NewBuilder().
			Subject(sub).
			Issuer(iss).
			Audience([]string{aud}).
			IssuedAt(now).
			Expiration(now.Add(1*time.Hour)).
			Claim("preferred_username", preferredUsername).
			Claim("name", name)
		if len(groups) > 0 {
			b = b.Claim("groups", groups)
		}
		for _, claims := range extra {
			for k, v := range claims {
				b = b.Claim(k, v)
			}
		}
		tok, err := b.Build()
		if err != nil {
			panic(fmt.Sprintf("oidc_stub: build JWT: %v", err))
		}
		signedBytes, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), privJWK))
		if err != nil {
			panic(fmt.Sprintf("oidc_stub: sign JWT: %v", err))
		}
		return string(signedBytes)
	}

	return issuer, stopFn, signFn
}
