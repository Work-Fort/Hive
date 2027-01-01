// SPDX-License-Identifier: Apache-2.0

// Package flow reads hold records from Flow (workfort.flow.v1 Hold,
// #adjutant#1409). Flow owns holds: it stores, delegates and releases them.
// Hive only looks one up before it wakes, starts or changes an agent's VM,
// and never stores, creates or releases one. Hive's service identity needs
// agent_control:read in Flow's policy and nothing more.
package flow

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	flowv1 "github.com/Work-Fort/Proto/gen/go/workfort/flow/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// TargetKindAgent is the hold target kind of a long-lived agent.
const TargetKindAgent = "agent"

const (
	// DefaultHoldTimeout bounds one lookup.
	DefaultHoldTimeout = 3 * time.Second
	maxBody            = 1 << 20
)

// HoldConfig configures a HoldClient.
type HoldConfig struct {
	URL string
	// ClientCert and ClientKey are Hive's mTLS service identity.
	ClientCert string
	ClientKey  string
	CACert     string
	// TokenFile holds a Bearer token; it is read again for every request.
	TokenFile string
	// Timeout bounds one lookup; 0 is DefaultHoldTimeout.
	Timeout time.Duration
}

// HoldClient looks up a target's open hold in Flow. It caches nothing.
type HoldClient struct{ client }

// client reads from Flow with Hive's service identity.
type client struct {
	base      string
	tokenFile string
	timeout   time.Duration
	http      *http.Client
}

// NewHoldClient creates a HoldClient.
func NewHoldClient(cfg HoldConfig) (*HoldClient, error) {
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	return &HoldClient{*c}, nil
}

// Close closes idle connections to Flow. It does not interrupt lookups in
// progress.
func (c *HoldClient) Close() {
	if c == nil || c.http == nil {
		return
	}
	c.http.CloseIdleConnections()
}

func newClient(cfg HoldConfig) (*client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("flow url must be an http(s) URL without credentials")
	}
	if (cfg.ClientCert == "") != (cfg.ClientKey == "") {
		return nil, errors.New("flow client certificate and key must be set together")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultHoldTimeout
	}
	hc, err := hiveauth.NewHTTPClient(cfg.CACert, timeout)
	if err != nil {
		return nil, err
	}
	// A redirect could send the token elsewhere.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.ClientCert != "" {
		load := func() (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(cfg.ClientCert, cfg.ClientKey)
			if err != nil {
				return nil, fmt.Errorf("load flow client certificate: %w", err)
			}
			return &cert, nil
		}
		if _, err := load(); err != nil {
			return nil, err
		}
		// Loaded per handshake, so a renewed short-lived certificate is used.
		hc.Transport.(*http.Transport).TLSClientConfig.GetClientCertificate =
			func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return load() }
	}
	return &client{base: strings.TrimRight(cfg.URL, "/"), tokenFile: cfg.TokenFile, timeout: timeout, http: hc}, nil
}

// ActiveHold looks up the open hold of the agent with this Hive ID:
// GET /v1/holds?target=agent:<id>&active=true. Flow never answers that with
// 404, so a 404 is unavailable too.
func (c *HoldClient) ActiveHold(ctx context.Context, agentID string) domain.HoldResult {
	return c.lookup(ctx, TargetKindAgent, agentID)
}

func unavailable(format string, args ...any) domain.HoldResult {
	return domain.HoldResult{State: domain.HoldUnavailable, Err: fmt.Errorf(format, args...)}
}

func (c *HoldClient) lookup(ctx context.Context, kind, id string) domain.HoldResult {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	q := url.Values{"target": {kind + ":" + id}, "active": {"true"}}
	raw, status, err := c.get(ctx, "/v1/holds?"+q.Encode())
	if err != nil {
		r := unavailable("%w", err)
		r.HTTPStatus = status
		return r
	}
	r := decodeHold(raw, kind, id)
	r.HTTPStatus = status
	return r
}

// get returns the body of a successful answer. status is 0 without an answer.
func (c *client) get(ctx context.Context, path string) (raw []byte, status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, 0, errors.New("build request")
	}
	req.Header.Set("Accept", "application/json")
	if c.tokenFile != "" {
		tok, err := os.ReadFile(c.tokenFile)
		if err != nil {
			return nil, 0, fmt.Errorf("read token file: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Drop the URL: it names an internal host.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, resp.StatusCode, fmt.Errorf("Flow answered HTTP %d", resp.StatusCode)
	}
	return raw, resp.StatusCode, nil
}

func decodeHold(raw []byte, kind, id string) domain.HoldResult {
	var out flowv1.ActiveHoldResponse
	if err := wire.Unmarshal(raw, &out); err != nil {
		return unavailable("malformed answer: not an ActiveHoldResponse")
	}
	switch {
	case out.Active == nil:
		// "active" is always present; without it nothing is known.
		return unavailable("malformed answer: no active field")
	case !out.GetActive():
		return domain.HoldResult{State: domain.HoldClear}
	case out.GetHold() == nil || out.GetHold().GetHoldId() == "":
		return unavailable("malformed answer: active without a hold")
	}
	h := out.GetHold()
	if t := h.GetTarget(); t != nil && (t.GetKind() != kind || t.GetId() != id) {
		return unavailable("malformed answer: the hold names another target")
	}
	return domain.HoldResult{State: domain.HoldHeld, Hold: &domain.Hold{
		ID: h.GetHoldId(), Generation: h.GetGeneration(), State: h.GetState(), Reason: h.GetReason(),
	}}
}
