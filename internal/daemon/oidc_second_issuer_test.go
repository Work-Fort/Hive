// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// oidcIssuer is an OIDC issuer with its own signing key, published under
// every one of its kids.
type oidcIssuer struct {
	url string
	key *rsa.PrivateKey
}

func newOIDCIssuer(t *testing.T, kids ...string) *oidcIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	var set jose.JSONWebKeySet
	for _, kid := range kids {
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: &key.PublicKey, KeyID: kid, Algorithm: string(jose.RS256), Use: "sig"})
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	serve := func(path string, body any) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(body)
		})
	}
	serve("/.well-known/openid-configuration", map[string]string{"issuer": srv.URL, "jwks_uri": srv.URL + "/jwks"})
	serve("/jwks", set)
	return &oidcIssuer{url: srv.URL, key: key}
}

// provider returns a real OIDC provider that trusts this issuer.
func (i *oidcIssuer) provider(t *testing.T) *hiveauth.OIDCProvider {
	t.Helper()
	p, err := hiveauth.NewOIDCProvider(context.Background(), hiveauth.OIDCConfig{Issuer: i.url, ClientID: "hive"})
	if err != nil {
		t.Fatalf("NewOIDCProvider: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

// signUserJWT signs an unexpired token for sub with audience hive.
func signUserJWT(t *testing.T, key *rsa.PrivateKey, kid, iss, sub string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", kid))
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	now := time.Now()
	raw, err := jwt.Signed(signer).Claims(map[string]any{
		"iss": iss, "sub": sub, "aud": "hive", "preferred_username": "granted-user",
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}).Serialize()
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return raw
}

// TestOIDC_SecondIssuerRejected checks that a token involving an issuer Hive
// does not trust gets 401, even when it names a user with grants.
func TestOIDC_SecondIssuerRejected(t *testing.T) {
	const sub, kidA, kidB = "sub-granted", "kid-a", "kid-b"
	ctx := context.Background()
	issuerA := newOIDCIssuer(t, kidA)
	issuerB := newOIDCIssuer(t, kidB, kidA) // reuses issuer A's kid for its own key
	provA, provB := issuerA.provider(t), issuerB.provider(t)

	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.grant(sub, "*", "team:read", "policy:read", "agent:read")
	if err := e.store.CreateProject(ctx, &domain.Project{ID: NewID("prj"), Name: "project-a", TeamID: e.teamA.ID}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	srv := httptest.NewServer(NewServer(ServerConfig{
		OIDCValidator: provA, Policy: e.prov, Health: NewHealthService(), Store: e.store,
	}).Handler)
	t.Cleanup(srv.Close)

	valid := signUserJWT(t, issuerA.key, kidA, issuerA.url, sub)
	foreign := signUserJWT(t, issuerB.key, kidB, issuerB.url, sub)
	sameKid := signUserJWT(t, issuerB.key, kidA, issuerB.url, sub)
	issMismatch := signUserJWT(t, issuerA.key, kidA, issuerB.url, sub)

	// The rejected tokens are sound otherwise: issuer B's own are accepted by
	// a service that trusts B, and issuer A's key does verify the last one.
	for name, tok := range map[string]string{"foreign": foreign, "same kid": sameKid} {
		if _, err := provB.Validate(ctx, tok); err != nil {
			t.Fatalf("%s token is not valid at issuer B: %v", name, err)
		}
	}
	if _, err := provA.VerifySignature(ctx, issMismatch); err != nil {
		t.Fatalf("issuer A's key does not verify the iss mismatch token: %v", err)
	}

	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"issuer A", valid, http.StatusOK},
		{"issuer B", foreign, http.StatusUnauthorized},
		{"issuer B with the kid of issuer A", sameKid, http.StatusUnauthorized},
		{"iss of issuer B signed by issuer A", issMismatch, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// marker is seeded data that only an accepted caller sees.
			for path, marker := range map[string]string{
				"/v1/teams":           e.teamA.ID,
				"/v1/policy":          sub,
				"/v1/projects":        "project-a",
				"/v1/directory/teams": e.teamA.ID,
			} {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+tc.token)
				resp, err := srv.Client().Do(req)
				if err != nil {
					t.Fatalf("GET %s: %v", path, err)
				}
				body, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil {
					t.Fatalf("read %s: %v", path, err)
				}
				if resp.StatusCode != tc.want {
					t.Errorf("GET %s = %d, want %d (%s)", path, resp.StatusCode, tc.want, body)
				}
				if got, want := strings.Contains(string(body), marker), tc.want == http.StatusOK; got != want {
					t.Errorf("GET %s contains %q = %v, want %v (%s)", path, marker, got, want, body)
				}
			}
		})
	}
}
