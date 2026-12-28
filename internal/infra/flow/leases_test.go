// SPDX-License-Identifier: Apache-2.0
package flow

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// flowTLS starts a Flow that wants a client certificate of its own CA.
func flowTLS(t *testing.T, answer http.HandlerFunc) HoldConfig {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "hive"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(answer)
	clients := x509.NewCertPool()
	clients.AddCert(leaf)
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	write := func(name, kind string, der []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return HoldConfig{
		URL: srv.URL, CACert: write("ca.pem", "CERTIFICATE", srv.Certificate().Raw),
		ClientCert: write("cert.pem", "CERTIFICATE", der), ClientKey: write("key.pem", "PRIVATE KEY", keyDER),
	}
}

func TestWorkerLease(t *testing.T) {
	const lease = `{"attempt_id":"att a","agent_id":"dev","lease_generation":"18446744073709551615","node_id":"node-1","drive_id":"drv-a",` +
		`"active":true,"lease_expires_at":"2026-12-28T19:00:00Z","future_field":1}`
	attempt := domain.WorkerAttempt{AttemptID: "att a", AgentID: "dev", LeaseGeneration: 1<<64 - 1, NodeID: "node-1", DriveID: "drv-a"}
	now := time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		status  int
		body    string
		err     bool
		missing bool
		refused bool
	}{
		"active":            {status: 200, body: lease},
		"inactive":          {status: 200, body: strings.Replace(lease, `"active":true,`, ``, 1), refused: true},
		"without an expiry": {status: 200, body: strings.Replace(lease, `"lease_expires_at":"2026-12-28T19:00:00Z",`, ``, 1), refused: true},
		"another drive":     {status: 200, body: strings.Replace(lease, `drv-a`, `drv-b`, 1), refused: true},
		"empty":             {status: 200, body: `{}`, refused: true},
		"no such attempt":   {status: 404, body: `{}`, err: true, missing: true},
		"no right":          {status: 403, body: lease, err: true},
		"broken":            {status: 500, body: lease, err: true},
		"another success":   {status: 202, body: lease, err: true},
		"not JSON":          {status: 200, body: `lease`, err: true},
		"wrong type":        {status: 200, body: strings.Replace(lease, `"active":true`, `"active":"yes"`, 1), err: true},
		"redirect":          {status: 302, body: lease, err: true},
	} {
		t.Run(name, func(t *testing.T) {
			var path, method string
			c, err := NewLeaseClient(flowTLS(t, func(w http.ResponseWriter, r *http.Request) {
				path, method = r.URL.EscapedPath(), r.Method
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.WorkerLease(context.Background(), "att a")
			if path != "/v1/worker-attempts/att%20a/lease" || method != http.MethodGet {
				t.Errorf("request = %s %s", method, path)
			}
			if (err != nil) != tc.err || errors.Is(err, domain.ErrNotFound) != tc.missing {
				t.Fatalf("got %+v, %v", got, err)
			}
			if tc.err {
				return
			}
			if err := got.Check(attempt, now); (err != nil) != tc.refused {
				t.Errorf("check of %+v: %v", got, err)
			}
			if !tc.refused && !got.ExpiresAt.Equal(now.Add(time.Hour)) {
				t.Errorf("expires %v", got.ExpiresAt)
			}
		})
	}
}

func TestNewLeaseClient_NeedsMTLS(t *testing.T) {
	cfg := flowTLS(t, func(http.ResponseWriter, *http.Request) {})
	for name, change := range map[string]func(*HoldConfig){
		"no URL": func(c *HoldConfig) { c.URL = "" }, "http": func(c *HoldConfig) { c.URL = "http://flow.test" },
		"no certificate": func(c *HoldConfig) { c.ClientCert, c.ClientKey = "", "" }, "no key": func(c *HoldConfig) { c.ClientKey = "" },
	} {
		bad := cfg
		change(&bad)
		if _, err := NewLeaseClient(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A server of an unknown CA gives no lease.
	cfg.CACert = ""
	c, err := NewLeaseClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WorkerLease(context.Background(), "a"); err == nil {
		t.Error("the server's certificate wasn't checked")
	}
}
