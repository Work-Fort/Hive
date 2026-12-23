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
)

// HoldState is the outcome of a hold lookup.
type HoldState string

const (
	// HoldClear means Flow answered explicitly that the target has no open
	// hold ("active": false). It is the only outcome that lets Hive act.
	HoldClear HoldState = "clear"
	// HoldHeld means Flow has an open hold on the target.
	HoldHeld HoldState = "held"
	// HoldUnavailable means Hive could not learn whether the target is held:
	// a transport error, a timeout, any non-2xx answer (also 401, 403 and
	// 404) or a body that is not an ActiveHoldResponse.
	HoldUnavailable HoldState = "unavailable"
)

// TargetKindAgent is the hold target kind of a long-lived agent.
const TargetKindAgent = "agent"

const (
	// DefaultHoldTimeout bounds one lookup.
	DefaultHoldTimeout = 3 * time.Second
	maxHoldBody        = 1 << 20
	maxDetail          = 200
)

// HoldResult is the outcome of one lookup.
type HoldResult struct {
	State HoldState
	// Hold is the open hold when State is HoldHeld.
	Hold *flowv1.Hold
	// Err says why State is HoldUnavailable. It never names Flow's host.
	Err error
	// HTTPStatus is Flow's HTTP status code, or 0 when Flow did not answer.
	HTTPStatus int
}

// HoldID returns the open hold's ID, or "".
func (r HoldResult) HoldID() string { return r.Hold.GetHoldId() }

// Describe is a short human-readable account of the result.
func (r HoldResult) Describe() string {
	switch r.State {
	case HoldClear:
		return "no Flow hold"
	case HoldHeld:
		h := r.Hold
		msg := fmt.Sprintf("held by Flow hold %s (generation %d, state %s", h.GetHoldId(), h.GetGeneration(), h.GetState())
		if reason := clip(h.GetReason()); reason != "" {
			msg += ", reason: " + reason
		}
		return msg + ")"
	default:
		if r.Err == nil {
			return "the Flow hold lookup is unavailable"
		}
		return "the Flow hold lookup is unavailable: " + r.Err.Error()
	}
}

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
type HoldClient struct {
	base      string
	tokenFile string
	timeout   time.Duration
	http      *http.Client
}

// NewHoldClient creates a HoldClient.
func NewHoldClient(cfg HoldConfig) (*HoldClient, error) {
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
	return &HoldClient{base: strings.TrimRight(cfg.URL, "/"), tokenFile: cfg.TokenFile, timeout: timeout, http: hc}, nil
}

// ActiveHold looks up the open hold of the agent with this Hive ID:
// GET /v1/holds?target=agent:<id>&active=true. Flow never answers that with
// 404, so a 404 is unavailable too.
func (c *HoldClient) ActiveHold(ctx context.Context, agentID string) HoldResult {
	return c.lookup(ctx, TargetKindAgent, agentID)
}

func unavailable(format string, args ...any) HoldResult {
	return HoldResult{State: HoldUnavailable, Err: fmt.Errorf(format, args...)}
}

func (c *HoldClient) lookup(ctx context.Context, kind, id string) HoldResult {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	q := url.Values{"target": {kind + ":" + id}, "active": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/holds?"+q.Encode(), nil)
	if err != nil {
		return unavailable("build request")
	}
	req.Header.Set("Accept", "application/json")
	if c.tokenFile != "" {
		tok, err := os.ReadFile(c.tokenFile)
		if err != nil {
			return unavailable("read token file: %w", err)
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
		return unavailable("%w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHoldBody))
	if err != nil {
		r := unavailable("read response: %w", err)
		r.HTTPStatus = resp.StatusCode
		return r
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		r := unavailable("Flow answered HTTP %d", resp.StatusCode)
		r.HTTPStatus = resp.StatusCode
		return r
	}
	r := decodeHold(raw, kind, id)
	r.HTTPStatus = resp.StatusCode
	return r
}

func decodeHold(raw []byte, kind, id string) HoldResult {
	var out flowv1.ActiveHoldResponse
	if err := wire.Unmarshal(raw, &out); err != nil {
		return unavailable("malformed answer: not an ActiveHoldResponse")
	}
	switch {
	case out.Active == nil:
		// "active" is always present; without it nothing is known.
		return unavailable("malformed answer: no active field")
	case !out.GetActive():
		return HoldResult{State: HoldClear}
	case out.GetHold() == nil || out.GetHold().GetHoldId() == "":
		return unavailable("malformed answer: active without a hold")
	}
	h := out.GetHold()
	if t := h.GetTarget(); t != nil && (t.GetKind() != kind || t.GetId() != id) {
		return unavailable("malformed answer: the hold names another target")
	}
	return HoldResult{State: HoldHeld, Hold: h}
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxDetail {
		return string(r[:maxDetail]) + "…"
	}
	return s
}
