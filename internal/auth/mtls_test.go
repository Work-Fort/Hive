// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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

func writeTestCA(t *testing.T, dir, prefix string) (*x509.Certificate, *ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen ca key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: prefix + "-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create ca cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse ca cert: %v", err)
	}
	caPath := filepath.Join(dir, prefix+"-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write ca pem: %v", err)
	}
	return caCert, key, caPath
}

func writeSignedLeaf(t *testing.T, dir, name string, caCert *x509.Certificate, caKey *ecdsa.PrivateKey, cn string, dnsNames []string, ips []net.IP, eku []x509.ExtKeyUsage) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen leaf key: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  eku,
		DNSNames:     dnsNames,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	certPath = filepath.Join(dir, name+".crt")
	keyPath = filepath.Join(dir, name+".key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write leaf cert: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write leaf key: %v", err)
	}
	return certPath, keyPath
}

func TestMTLS_SANSuffixAndDynamicReload(t *testing.T) {
	dir := t.TempDir()
	ca1, caKey1, caPath := writeTestCA(t, dir, "agent1")
	srvCert, srvKey := writeSignedLeaf(t, dir, "server", ca1, caKey1, "127.0.0.1", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	clientCert, clientKey := writeSignedLeaf(t, dir, "client1", ca1, caKey1, "ignored-cn", []string{"agent-hive-antigravity.agents.example.internal"}, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})

	reloader, err := NewMTLSReloader(MTLSConfig{
		CertFile:     srvCert,
		KeyFile:      srvKey,
		ClientCAFile: caPath,
		SANSuffix:    ".agents.example.internal",
	})
	if err != nil {
		t.Fatalf("NewMTLSReloader: %v", err)
	}

	var gotIdentity Identity
	mw := NewMiddleware(MiddlewareOptions{
		MTLSOnly:      true,
		MTLSSANSuffix: ".agents.example.internal",
	})
	srv := httptest.NewUnstartedServer(mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := IdentityFromContext(r.Context())
		gotIdentity = id
		w.WriteHeader(http.StatusOK)
	})))
	srv.TLS = reloader.TLSConfig()
	srv.StartTLS()
	defer srv.Close()

	httpClient, err := NewMTLSHTTPClient(clientCert, clientKey, caPath, 5*time.Second)
	if err != nil {
		t.Fatalf("NewMTLSHTTPClient: %v", err)
	}

	resp, err := httpClient.Get(srv.URL + "/v1/agents/me") //nolint:noctx
	if err != nil {
		t.Fatalf("mTLS GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if gotIdentity.CanonicalName() != "agent-hive-antigravity" || gotIdentity.AuthMethod != "mtls" {
		t.Errorf("got identity %+v, want agent-hive-antigravity (mtls)", gotIdentity)
	}

	// Reject multi-label DNS SAN under suffix.
	badCert, badKey := writeSignedLeaf(t, dir, "bad-client", ca1, caKey1, "bad", []string{"sub.agent-hive.agents.example.internal"}, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	badClient, err := NewMTLSHTTPClient(badCert, badKey, caPath, 5*time.Second)
	if err != nil {
		t.Fatalf("bad NewMTLSHTTPClient: %v", err)
	}
	resp2, err := badClient.Get(srv.URL + "/v1/agents/me") //nolint:noctx
	if err != nil {
		t.Fatalf("bad mTLS GET: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("multi-label SAN status = %d, want 401", resp2.StatusCode)
	}
}
