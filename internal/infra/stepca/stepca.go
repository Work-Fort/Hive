// SPDX-License-Identifier: Apache-2.0

// Package stepca has certificates signed and revoked by a step-ca with an X5C
// provisioner. Hive signs one-time tokens with a certificate of its own that
// the provisioner trusts; it never has the CA's key.
package stepca

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	requestTimeout = 15 * time.Second
	tokenLifetime  = 5 * time.Minute
	maxResponse    = 1 << 20
	// cessationOfOperation is the CRL reason (RFC 5280).
	cessationOfOperation = 5
)

// Config configures an Issuer.
type Config struct {
	URL string
	// RootFile has the CA certificates that the CA's server and the issued
	// certificates chain to.
	RootFile string
	// Provisioner is the name of the X5C provisioner.
	Provisioner string
	// CertFile and KeyFile are the credential that the provisioner trusts.
	// They are read for every token, so that a renewed one is used.
	CertFile string
	KeyFile  string
}

// Issuer is a domain.CSRIssuer. step-ca can't look up an operation, so it is no
// domain.OperationLookup.
type Issuer struct {
	cfg    Config
	base   string
	rootCA string
	http   *http.Client
}

// New checks cfg without contacting the CA.
func New(cfg Config) (*Issuer, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the CA URL must be an https URL without credentials")
	}
	if cfg.Provisioner == "" {
		return nil, errors.New("the CA needs the name of an X5C provisioner")
	}
	root, err := os.ReadFile(cfg.RootFile)
	if err != nil {
		return nil, fmt.Errorf("read the CA's root certificates: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(root) {
		return nil, errors.New("no CA certificates in the CA's root file")
	}
	hc, err := hiveauth.NewHTTPClient("", requestTimeout)
	if err != nil {
		return nil, err
	}
	hc.Transport.(*http.Transport).TLSClientConfig.RootCAs = pool
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	i := &Issuer{cfg: cfg, base: strings.TrimRight(cfg.URL, "/"), rootCA: string(root), http: hc}
	_, err = i.credential()
	return i, err
}

func (i *Issuer) credential() (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(i.cfg.CertFile, i.cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load Hive's credential for the CA: %w", err)
	}
	return &cert, nil
}

// token returns a one-time token for the CA's endpoint action.
func (i *Issuer) token(action, subject string, sans []string, csr []byte) (string, error) {
	cert, err := i.credential()
	if err != nil {
		return "", err
	}
	key, ok := cert.PrivateKey.(crypto.Signer)
	if !ok {
		return "", errors.New("Hive's key for the CA can't sign")
	}
	alg := jose.EdDSA
	switch cert.Leaf.PublicKeyAlgorithm {
	case x509.ECDSA:
		alg = map[int]jose.SignatureAlgorithm{256: jose.ES256, 384: jose.ES384, 521: jose.ES512}[ecBits(key)]
	case x509.RSA:
		alg = jose.RS256
	}
	chain := make([]string, len(cert.Certificate))
	for n, der := range cert.Certificate {
		chain[n] = base64.StdEncoding.EncodeToString(der)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("x5c", chain))
	if err != nil {
		return "", errors.New("Hive's key for the CA can't sign tokens")
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	now := time.Now()
	claims := map[string]any{}
	if len(sans) > 0 {
		claims["sans"] = sans
	}
	if csr != nil {
		// The token is good for this request only.
		sum := sha256.Sum256(csr)
		claims["cnf"] = map[string]string{"x5rt#S256": base64.RawURLEncoding.EncodeToString(sum[:])}
	}
	return jwt.Signed(signer).Claims(jwt.Claims{
		Issuer: i.cfg.Provisioner, Subject: subject, Audience: jwt.Audience{i.base + "/1.0/" + action + "#x5c/" + i.cfg.Provisioner},
		ID: hex.EncodeToString(id), IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(now.Add(tokenLifetime)),
	}).Claims(claims).Serialize()
}

func ecBits(key crypto.Signer) int {
	if k, ok := key.Public().(*ecdsa.PublicKey); ok {
		return k.Curve.Params().BitSize
	}
	return 0
}

// statusError is an answer of the CA other than success.
type statusError struct {
	status  int
	message string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("the CA answered HTTP %d: %s", e.status, e.message)
}

func (i *Issuer) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return errors.New("encode the request to the CA")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, i.base+path, body)
	if err != nil {
		return errors.New("build the request to the CA")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := i.http.Do(req)
	if err != nil {
		// Drop the URL: it names an internal host.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("ask the CA: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		return &statusError{resp.StatusCode, e.Message[:min(len(e.Message), 200)]}
	}
	if err != nil {
		return fmt.Errorf("read the CA's answer: %w", err)
	}
	if json.Unmarshal(raw, out) != nil {
		return errors.New("the CA's answer can't be read")
	}
	return nil
}

// Check implements domain.CSRIssuer.
func (i *Issuer) Check(ctx context.Context) error {
	cert, err := i.credential()
	if err != nil {
		return err
	}
	if now := time.Now(); now.Before(cert.Leaf.NotBefore) || now.After(cert.Leaf.NotAfter) {
		return errors.New("Hive's credential for the CA is not valid now")
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := i.call(ctx, http.MethodGet, "/health", nil, &out); err != nil {
		return err
	}
	if out.Status != "ok" {
		return errors.New("the CA is not healthy")
	}
	return nil
}

// SignCSR implements domain.CSRIssuer. It is also used for renewals, because
// the CA has direct renewal disabled.
func (i *Issuer) SignCSR(ctx context.Context, r domain.CSRSigning) (*domain.IssuedCertificate, error) {
	block, _ := pem.Decode([]byte(r.CSRPEM))
	if block == nil {
		return nil, fmt.Errorf("%w: no signing request", domain.ErrIssuerRefused)
	}
	token, err := i.token("sign", r.CommonName, r.DNSNames, block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrIssuerRefused, err)
	}
	var out struct {
		Chain []string `json:"certChain"`
	}
	err = i.call(ctx, http.MethodPost, "/1.0/sign", map[string]any{
		"csr": r.CSRPEM, "ott": token, "notAfter": r.NotAfter.UTC().Format(time.RFC3339),
	}, &out)
	var se *statusError
	if errors.As(err, &se) && se.status >= 400 && se.status < 500 && se.status != http.StatusRequestTimeout {
		return nil, fmt.Errorf("%w: %w", domain.ErrIssuerRefused, err)
	}
	if err != nil {
		return nil, err
	}
	if len(out.Chain) == 0 {
		return nil, errors.New("the CA's answer has no certificate")
	}
	var chain strings.Builder
	for _, c := range out.Chain {
		chain.WriteString(strings.TrimSpace(c) + "\n")
	}
	return &domain.IssuedCertificate{CertificatePEM: chain.String(), CAPEM: i.rootCA}, nil
}

// RevokeSerial implements domain.CSRIssuer. step-ca revokes passively: it
// refuses the certificate itself, but services may accept it until it expires.
func (i *Issuer) RevokeSerial(ctx context.Context, serial string) error {
	n, ok := new(big.Int).SetString(serial, 16)
	if !ok {
		return errors.New("not a certificate serial")
	}
	token, err := i.token("revoke", n.String(), nil, nil)
	if err != nil {
		return err
	}
	var out struct {
		Status string `json:"status"`
	}
	err = i.call(ctx, http.MethodPost, "/1.0/revoke", map[string]any{
		"serial": n.String(), "ott": token, "reasonCode": cessationOfOperation, "reason": "enrollment ended", "passive": true,
	}, &out)
	var se *statusError
	if errors.As(err, &se) && strings.Contains(se.message, "already revoked") {
		return nil
	}
	if err == nil && out.Status != "ok" {
		return errors.New("the CA didn't confirm the revocation")
	}
	return err
}
