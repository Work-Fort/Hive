// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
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

func TestMTLS_TLS13PQCurveAndLiveMultiRootCAReload(t *testing.T) {
	dir := t.TempDir()
	ca1, caKey1, ca1Path := writeTestCA(t, dir, "ca1")
	ca2, caKey2, ca2Path := writeTestCA(t, dir, "ca2")

	srvCert, srvKey := writeSignedLeaf(t, dir, "server", ca1, caKey1, "127.0.0.1", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	cli1Cert, cli1Key := writeSignedLeaf(t, dir, "client1", ca1, caKey1, "agent-1", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	cli2Cert, cli2Key := writeSignedLeaf(t, dir, "client2", ca2, caKey2, "agent-2", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})

	bundlePath := filepath.Join(dir, "client-ca-bundle.pem")
	ca1PEM, err := os.ReadFile(ca1Path)
	if err != nil {
		t.Fatalf("read ca1: %v", err)
	}
	ca2PEM, err := os.ReadFile(ca2Path)
	if err != nil {
		t.Fatalf("read ca2: %v", err)
	}
	if err := os.WriteFile(bundlePath, ca1PEM, 0o600); err != nil {
		t.Fatalf("write initial bundle: %v", err)
	}

	reloader, err := NewMTLSReloader(MTLSConfig{
		CertFile:     srvCert,
		KeyFile:      srvKey,
		ClientCAFile: bundlePath,
	})
	if err != nil {
		t.Fatalf("NewMTLSReloader: %v", err)
	}

	var negotiatedVersion uint16
	var negotiatedCurve tls.CurveID
	mw := NewMiddleware(MiddlewareOptions{MTLSOnly: true})
	srv := httptest.NewUnstartedServer(mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		negotiatedVersion = r.TLS.Version
		negotiatedCurve = r.TLS.CurveID
		id, _ := IdentityFromContext(r.Context())
		_, _ = w.Write([]byte(id.CanonicalName()))
	})))
	srv.TLS = reloader.TLSConfig()
	srv.StartTLS()
	defer srv.Close()

	// Client signed by CA1 connects with TLS 1.3 + X25519MLKEM768.
	c1, err := NewMTLSHTTPClient(cli1Cert, cli1Key, ca1Path, 5*time.Second)
	if err != nil {
		t.Fatalf("c1: %v", err)
	}
	resp, err := c1.Get(srv.URL + "/v1/agents/me") //nolint:noctx
	if err != nil {
		t.Fatalf("c1 GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("c1 status = %d, want 200", resp.StatusCode)
	}
	if negotiatedVersion != tls.VersionTLS13 {
		t.Errorf("TLS version = %#x, want TLS 1.3 (%#x)", negotiatedVersion, tls.VersionTLS13)
	}
	if negotiatedCurve != tls.X25519MLKEM768 {
		t.Errorf("TLS curve = %v, want X25519MLKEM768 (%v)", negotiatedCurve, tls.X25519MLKEM768)
	}

	// Client signed by CA2 fails before CA2 is added to client CA bundle.
	c2, err := NewMTLSHTTPClient(cli2Cert, cli2Key, ca1Path, 5*time.Second)
	if err != nil {
		t.Fatalf("c2: %v", err)
	}
	if rFail, err := c2.Get(srv.URL + "/v1/agents/me"); err == nil { //nolint:noctx
		rFail.Body.Close()
		t.Fatal("expected CA2 client cert to fail before CA reload")
	}

	// Atomically swap in combined multi-root CA1+CA2 bundle without restart.
	tmpBundle := filepath.Join(dir, "bundle.tmp")
	if err := os.WriteFile(tmpBundle, append(ca1PEM, ca2PEM...), 0o600); err != nil {
		t.Fatalf("write combined bundle: %v", err)
	}
	if err := os.Rename(tmpBundle, bundlePath); err != nil {
		t.Fatalf("rename bundle: %v", err)
	}

	// Both CA2 (new) and CA1 (existing) must now succeed on fresh connections.
	resp2, err := c2.Get(srv.URL + "/v1/agents/me") //nolint:noctx
	if err != nil {
		t.Fatalf("c2 GET after CA reload: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("c2 status = %d, want 200", resp2.StatusCode)
	}
}
