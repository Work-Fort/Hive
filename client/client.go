// SPDX-License-Identifier: Apache-2.0

// Package client provides a Go HTTP client for the Hive REST API.
// It has zero dependencies on internal Hive packages and can be imported
// freely by external consumers.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// defaultTimeout bounds a request unless WithHTTPClient sets another timeout.
const defaultTimeout = 30 * time.Second

// Option configures optional Client transport behavior.
type Option func(*Client)

// WithHTTPClient overrides the underlying *http.Client used by Client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.http = *hc
		}
	}
}

// WithTLSConfig configures TLS (such as mutual TLS client certificates and
// custom root CAs) on the client's HTTP transport.
func WithTLSConfig(tlsCfg *tls.Config) Option {
	return func(c *Client) {
		if tlsCfg == nil {
			return
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = tlsCfg
		c.http.Transport = tr
	}
}

// Client is an HTTP client for the Hive REST API. It authenticates requests
// with an OIDC Bearer token (Authorization: Bearer <token>) and/or mutual TLS
// client certificates.
type Client struct {
	http    http.Client
	baseURL string
	token   string
}

// New creates a Client targeting baseURL. When bearerToken is non-empty, every
// request sends `Authorization: Bearer <bearerToken>`.
func New(baseURL, bearerToken string, opts ...Option) *Client {
	c := &Client{
		http:    http.Client{Timeout: defaultTimeout},
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   bearerToken,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// NewWithMTLS creates a Client authenticated with a TLS 1.3 client certificate
// and key, optionally verifying the server against caCertFile (plus system roots).
func NewWithMTLS(baseURL, certFile, keyFile, caCertFile string, opts ...Option) (*Client, error) {
	if certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("mtls client requires cert and key files")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load client keypair: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if caCertFile != "" {
		pemBytes, err := os.ReadFile(caCertFile)
		if err != nil {
			return nil, fmt.Errorf("read CA bundle %s: %w", caCertFile, err)
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("no valid CA certs in %s", caCertFile)
		}
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
	}
	allOpts := append([]Option{WithTLSConfig(tlsCfg)}, opts...)
	return New(baseURL, "", allOpts...), nil
}

// do executes an HTTP request, checks the status, and decodes the JSON
// response body into out (if non-nil). Returns an *APIError for non-2xx
// responses.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doWithHeader(ctx, method, path, nil, body, out)
}

// doWithHeader is like do but adds extra request headers.
func (c *Client) doWithHeader(ctx context.Context, method, path string, header http.Header, body, out any) error {
	_, err := c.doWithHeaders(ctx, method, path, header, body, out)
	return err
}

// doWithHeaders is like doWithHeader but also returns the response headers
// of a successful response.
func (c *Client) doWithHeaders(ctx context.Context, method, path string, header http.Header, body, out any) (http.Header, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		ae := decodeAPIError(resp)
		if ae.conflict != nil {
			return nil, ae.conflict
		}
		return nil, ae
	}

	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
	}
	return resp.Header, nil
}

// doWithQuery is like do but appends query parameters to the path.
func (c *Client) doWithQuery(ctx context.Context, method, path string, params url.Values, out any) error {
	p := path
	if len(params) > 0 {
		p = path + "?" + params.Encode()
	}
	return c.do(ctx, method, p, nil, out)
}
