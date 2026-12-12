// SPDX-License-Identifier: GPL-3.0-or-later
package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClient_BearerToken(t *testing.T) {
	gotAuth := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "oidc-jwt-token")
	_, _ = c.GetMe(context.Background())

	if gotAuth != "Bearer oidc-jwt-token" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer oidc-jwt-token")
	}
}

func TestClient_EmptyTokenOmitsAuthorizationHeader(t *testing.T) {
	hasHeader := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasHeader = r.Header["Authorization"]
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "")
	_, _ = c.GetMe(context.Background())

	if hasHeader {
		t.Error("expected Authorization header to be omitted when token is empty")
	}
}

func TestClient_NewWithMTLS(t *testing.T) {
	dir := t.TempDir()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatalf("write ca: %v", err)
	}

	writeLeaf := func(name, cn string, ips []net.IP, eku []x509.ExtKeyUsage) (string, string) {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
		tmpl := &x509.Certificate{
			SerialNumber: serial,
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  eku,
			IPAddresses:  ips,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &k.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create leaf: %v", err)
		}
		kDER, _ := x509.MarshalECPrivateKey(k)
		cp := filepath.Join(dir, name+".crt")
		kp := filepath.Join(dir, name+".key")
		_ = os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
		_ = os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kDER}), 0o600)
		return cp, kp
	}

	srvCertPath, srvKeyPath := writeLeaf("srv", "127.0.0.1", []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	cliCertPath, cliKeyPath := writeLeaf("cli", "agent-test", nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})

	srvPair, err := tls.LoadX509KeyPair(srvCertPath, srvKeyPath)
	if err != nil {
		t.Fatalf("load srv pair: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)

	gotCN := ""
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 {
			gotCN = r.TLS.VerifiedChains[0][0].Subject.CommonName
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"agent-test"}`))
	}))
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{srvPair},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}
	srv.StartTLS()
	defer srv.Close()

	c, err := NewWithMTLS(srv.URL, cliCertPath, cliKeyPath, caPath)
	if err != nil {
		t.Fatalf("NewWithMTLS: %v", err)
	}
	a, err := c.GetMe(context.Background())
	if err != nil {
		t.Fatalf("GetMe: %v", err)
	}
	if gotCN != "agent-test" || a.ID != "agent-test" {
		t.Errorf("got CN=%q ID=%q, want agent-test", gotCN, a.ID)
	}
}

func TestClient_APIKeys(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api-keys":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"ak_1","name":"ci","principal":"agent-1","key_prefix":"hvk_01234567","scopes":["task:read"],"created_at":"2026-12-12T00:00:00Z","key":"hvk_secret"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api-keys" && r.URL.Query().Get("principal") == "agent-1":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"id":"ak_1","name":"ci","principal":"agent-1","key_prefix":"hvk_01234567","scopes":["task:read"],"created_at":"2026-12-12T00:00:00Z"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api-keys/ak_1":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"ak_1","name":"ci","principal":"agent-1","key_prefix":"hvk_01234567","scopes":["task:read"],"created_at":"2026-12-12T00:00:00Z"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/api-keys/ak_1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "admin-token")
	created, err := c.CreateAPIKey(context.Background(), CreateAPIKeyInput{
		Name:      "ci",
		Principal: "agent-1",
		Scopes:    []string{"task:read"},
	})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if created.ID != "ak_1" || created.Key != "hvk_secret" {
		t.Errorf("unexpected created response: %+v", created)
	}

	listed, err := c.ListAPIKeys(context.Background(), "agent-1")
	if err != nil || len(listed) != 1 || listed[0].ID != "ak_1" {
		t.Fatalf("ListAPIKeys: err=%v listed=%+v", err, listed)
	}

	got, err := c.GetAPIKey(context.Background(), "ak_1")
	if err != nil || got.KeyPrefix != "hvk_01234567" {
		t.Fatalf("GetAPIKey: err=%v got=%+v", err, got)
	}

	if err := c.RevokeAPIKey(context.Background(), "ak_1"); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
}

func TestClient_Provisioning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/agents/me/provisioning":
			_, _ = w.Write([]byte(`{"agent":{"id":"agent-1","name":"agent-1","team_id":"tm_1"},"roles":[{"priority":1,"chain":[{"role":"dev","documents":[{"ID":"doc_1","Kind":"role","Title":"Guide","Content":"Hello","RoleID":"rl_1","AgentID":"","CreatedAt":"2026-12-12T00:00:00Z","UpdatedAt":"2026-12-12T00:00:00Z"}]}]}],"memory":[]}`))
		case "/v1/agents/agent-2/provisioning":
			_, _ = w.Write([]byte(`{"agent":{"id":"agent-2","name":"agent-2","team_id":"tm_1"},"roles":[],"memory":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	meProv, err := c.GetMyProvisioning(context.Background())
	if err != nil {
		t.Fatalf("GetMyProvisioning: %v", err)
	}
	if meProv.Agent.ID != "agent-1" || len(meProv.Roles) != 1 || len(meProv.Roles[0].Chain[0].Documents) != 1 {
		t.Fatalf("unexpected meProv: %+v", meProv)
	}

	otherProv, err := c.GetAgentProvisioning(context.Background(), "agent-2")
	if err != nil {
		t.Fatalf("GetAgentProvisioning: %v", err)
	}
	if otherProv.Agent.ID != "agent-2" {
		t.Fatalf("unexpected otherProv: %+v", otherProv)
	}
}
