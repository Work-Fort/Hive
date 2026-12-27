// SPDX-License-Identifier: Apache-2.0
package stepca

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/Work-Fort/Hive/internal/domain"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// fakeCA records requests and gives answer.
type fakeCA struct {
	url    string
	status int
	answer string
	path   string
	body   map[string]any
}

func newIssuer(t *testing.T) (*Issuer, *fakeCA, *ecdsa.PublicKey) {
	t.Helper()
	ca := &fakeCA{status: http.StatusOK}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ca.path, ca.body = r.Method+" "+r.URL.Path, nil
		_ = json.NewDecoder(r.Body).Decode(&ca.body)
		w.WriteHeader(ca.status)
		fmt.Fprint(w, ca.answer)
	}))
	t.Cleanup(srv.Close)
	ca.url = srv.URL

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "hive"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	must(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	must(t, err)
	dir := t.TempDir()
	write := func(name, typ string, der []byte) string {
		p := filepath.Join(dir, name)
		must(t, os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600))
		return p
	}
	i, err := New(Config{
		URL: srv.URL, RootFile: write("root", "CERTIFICATE", srv.Certificate().Raw), Provisioner: "hive-x5c",
		CertFile: write("cert", "CERTIFICATE", der), KeyFile: write("key", "PRIVATE KEY", keyDER),
	})
	must(t, err)
	return i, ca, &key.PublicKey
}

// claims checks the token of the last request and returns its claims.
func (ca *fakeCA) claims(t *testing.T, key *ecdsa.PublicKey, action, subject string) map[string]any {
	t.Helper()
	tok, err := jwt.ParseSigned(ca.body["ott"].(string), []jose.SignatureAlgorithm{jose.ES256})
	must(t, err)
	var std jwt.Claims
	var all map[string]any
	must(t, tok.Claims(key, &std, &all))
	must(t, std.Validate(jwt.Expected{Issuer: "hive-x5c", Subject: subject, AnyAudience: jwt.Audience{ca.url + "/1.0/" + action + "#x5c/hive-x5c"}, Time: time.Now()}))
	if std.ID == "" || std.Expiry.Time().After(time.Now().Add(tokenLifetime+time.Second)) {
		t.Errorf("claims = %v", all)
	}
	header, err := base64.RawURLEncoding.DecodeString(strings.Split(ca.body["ott"].(string), ".")[0])
	must(t, err)
	if !strings.Contains(string(header), `"x5c":["`) {
		t.Errorf("header = %s", header)
	}
	return all
}

func TestSignCSR(t *testing.T) {
	// The token's subject is the certificate's common name, as given.
	for cn, dns := range map[string]string{"agt-1": "agt-1", "agt-1.agents.example.internal": "agt-1.agents.example.internal", "agt-2": "agt-2.test"} {
		t.Run(cn, func(t *testing.T) { testSignCSR(t, cn, dns) })
	}
}

func testSignCSR(t *testing.T, cn, dns string) {
	i, ca, key := newIssuer(t)
	der := []byte("a signing request")
	notAfter := time.Now().Add(time.Hour)
	req := domain.CSRSigning{OperationID: "op", CSRPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), CommonName: cn, DNSNames: []string{dns}, NotAfter: notAfter}
	ca.status, ca.answer = http.StatusCreated, `{"certChain":["leaf\n","intermediate\n"]}`
	got, err := i.SignCSR(context.Background(), req)
	must(t, err)
	if got.CertificatePEM != "leaf\nintermediate\n" || got.CAPEM != i.rootCA {
		t.Errorf("certificate = %+v", got)
	}
	claims := ca.claims(t, key, "sign", cn)
	sum := sha256.Sum256(der)
	if ca.path != "POST /1.0/sign" || ca.body["csr"] != req.CSRPEM || ca.body["notAfter"] != notAfter.UTC().Format(time.RFC3339) ||
		fmt.Sprint(claims["sans"]) != "["+dns+"]" || claims["cnf"].(map[string]any)["x5rt#S256"] != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Errorf("%s %v, claims %v", ca.path, ca.body, claims)
	}

	if _, ok := ca.body["notBefore"]; ok {
		t.Errorf("the request sets notBefore: %v", ca.body)
	}

	// Only a clear refusal means that there is no certificate.
	for _, c := range []struct {
		status  int
		answer  string
		refused bool
	}{
		{401, `{"message":"not allowed"}`, true}, {403, ``, true}, {408, ``, false},
		{500, `{}`, false}, {502, `<html>`, false}, {302, ``, false}, {201, `{}`, false}, {201, `cut o`, false},
	} {
		ca.status, ca.answer = c.status, c.answer
		if _, err := i.SignCSR(context.Background(), req); err == nil || errors.Is(err, domain.ErrIssuerRefused) != c.refused {
			t.Errorf("HTTP %d %q: %v", c.status, c.answer, err)
		}
	}
	i.base = "https://127.0.0.1:1"
	if _, err := i.SignCSR(context.Background(), req); err == nil || errors.Is(err, domain.ErrIssuerRefused) {
		t.Errorf("CA off: %v", err)
	}
}

func TestRevokeSerial(t *testing.T) {
	i, ca, key := newIssuer(t)
	ca.answer = `{"status":"ok"}`
	must(t, i.RevokeSerial(context.Background(), "0a1b"))
	ca.claims(t, key, "revoke", "2587")
	if ca.path != "POST /1.0/revoke" || ca.body["serial"] != "2587" || ca.body["passive"] != true {
		t.Errorf("%s %v", ca.path, ca.body)
	}
	ca.status, ca.answer = 400, `{"message":"certificate with serial number '2587' is already revoked"}`
	must(t, i.RevokeSerial(context.Background(), "0a1b"))
	ca.status, ca.answer = 500, `{}`
	if i.RevokeSerial(context.Background(), "0a1b") == nil || i.RevokeSerial(context.Background(), "x y") == nil {
		t.Error("a failed revocation counted as done")
	}
}

func TestCheck(t *testing.T) {
	i, ca, _ := newIssuer(t)
	ca.answer = `{"status":"ok"}`
	must(t, i.Check(context.Background()))
	ca.status = 503
	if i.Check(context.Background()) == nil {
		t.Error("an unhealthy CA passed")
	}
	bad := i.cfg
	bad.URL = "http://ca.test"
	if _, err := New(bad); err == nil {
		t.Error("a CA without TLS was accepted")
	}
}
