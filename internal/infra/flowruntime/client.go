// SPDX-License-Identifier: Apache-2.0

// Package flowruntime calls Flow's local agent runtime, which runs persistent
// agents in local mode where Nexus runs them on a cluster
// (#workfort-product#204, #workfort-product#214). Flow serves it only in
// local mode; in cluster mode it answers 404. Hive authenticates with its
// service identity, an mTLS client certificate or a Bearer token, and needs
// runtime:agents:write in Flow's policy.
package flowruntime

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Work-Fort/Proto/wire"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	flowv1 "github.com/Work-Fort/Proto/gen/go/workfort/flow/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// Statuses Flow answers a start with.
const (
	StatusStarted          = "started"
	StatusAlreadyRunning   = "already_running"
	StatusCapacityExceeded = "capacity_exceeded"
	StatusNotWakeable      = "not_wakeable"
)

const (
	requestTimeout   = 60 * time.Second
	maxResponseBytes = 1 << 20
	maxDetail        = 200
)

// WakeSpec is the agent's stored wake spec as Flow receives it. Env holds
// only the non-secret values of the wake spec; Hive never sends a secret.
type WakeSpec struct {
	NodeURL              string             `json:"node_url,omitempty"`
	NodeID               string             `json:"node_id,omitempty"`
	VMName               string             `json:"vm_name,omitempty"`
	StateDrive           string             `json:"state_drive,omitempty"`
	SecretsDrive         string             `json:"secrets_drive,omitempty"`
	SecretsDriveReadOnly bool               `json:"secrets_drive_read_only"`
	Drives               []domain.WakeDrive `json:"drives"`
	Shares               []string           `json:"shares"`
	NetworkID            string             `json:"network_id,omitempty"`
	Cores                int                `json:"cores"`
	MemoryGiB            int                `json:"memory_gib"`
	RootSize             string             `json:"root_size,omitempty"`
	Tags                 []string           `json:"tags"`
	RunsAs               string             `json:"runs_as,omitempty"`
	Env                  map[string]string  `json:"env"`
	RestartPolicy        string             `json:"restart_policy,omitempty"`
	MaxIdleMinutes       int                `json:"max_idle_minutes,omitempty"`
	MaxDurationMinutes   int                `json:"max_duration_minutes,omitempty"`
	StoppedTTLSec        int                `json:"stopped_ttl_sec"`
	AllowRoot            bool               `json:"allow_root,omitempty"`
	AllowRootReason      string             `json:"allow_root_reason,omitempty"`
}

// SpecFrom converts a stored wake spec; nil stays nil.
func SpecFrom(w *domain.AgentWakeSpec) *WakeSpec {
	if w == nil {
		return nil
	}
	drives := w.Drives
	if drives == nil {
		drives = []domain.WakeDrive{}
	}
	return &WakeSpec{
		NodeURL: w.NodeURL, NodeID: w.NodeID, VMName: w.VMName, StateDrive: w.StateDrive, SecretsDrive: w.SecretsDrive,
		SecretsDriveReadOnly: w.SecretsDriveReadOnly, Drives: drives, Shares: w.Shares, NetworkID: w.NetworkID, Cores: w.Cores,
		MemoryGiB: w.MemoryGiB, RootSize: w.RootSize, Tags: w.Tags, RunsAs: w.RunsAs, Env: w.Env,
		RestartPolicy: w.RestartPolicy, MaxIdleMinutes: w.MaxIdleMinutes, MaxDurationMinutes: w.MaxDurationMinutes,
		StoppedTTLSec: w.StoppedTTLSec, AllowRoot: w.AllowRoot, AllowRootReason: w.AllowRootReason,
	}
}

// StartRequest is the body of POST /v1/runtime/agents/{id}/start.
type StartRequest struct {
	AgentID string `json:"agent_id"`
	// WakeSpec is null when the agent has none.
	WakeSpec *WakeSpec `json:"wake_spec"`
}

// StopRequest is the body of POST /v1/runtime/agents/{id}/stop.
type StopRequest struct {
	AgentID string `json:"agent_id"`
}

// Answer is Flow's answer to a start or stop, whatever its HTTP status.
type Answer struct {
	// HTTPStatus is the HTTP status code of the answer.
	HTTPStatus int
	// Status is the status field of the body; empty when the body has none.
	Status string
	// RetryAfterSeconds is retry_after_seconds of the body, else the
	// Retry-After header; 0 when neither is set.
	RetryAfterSeconds int
	// Detail is Flow's error or detail message, clipped.
	Detail string
	// WasRunning is set by a stop only: whether the agent ran when the stop
	// was requested. Nil when Flow did not say (an older Flow).
	WasRunning *bool
}

// OK reports whether Flow answered 2xx.
func (a *Answer) OK() bool { return a.HTTPStatus >= 200 && a.HTTPStatus <= 299 }

// Config configures a Client.
type Config struct {
	URL string
	// ClientCert and ClientKey are Hive's mTLS service identity.
	ClientCert string
	ClientKey  string
	CACert     string
	// TokenFile holds a Bearer token; it is read again for every request.
	TokenFile string
	// Token is the Bearer token itself, instead of TokenFile.
	Token string
}

// Client calls Flow's local agent runtime.
type Client struct {
	base      string
	tokenFile string
	token     string
	http      *http.Client
}

// New creates a Client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("flow runtime url must be an http(s) URL without credentials")
	}
	if (cfg.ClientCert == "") != (cfg.ClientKey == "") {
		return nil, errors.New("flow runtime client certificate and key must be set together")
	}
	if cfg.Token != "" && cfg.TokenFile != "" {
		return nil, errors.New("flow runtime token and token file must not be set together")
	}
	hc, err := hiveauth.NewHTTPClient(cfg.CACert, requestTimeout)
	if err != nil {
		return nil, err
	}
	// A redirect could send the token elsewhere or repeat a start.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.ClientCert != "" {
		load := func() (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(cfg.ClientCert, cfg.ClientKey)
			if err != nil {
				return nil, fmt.Errorf("load flow runtime client certificate: %w", err)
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
	return &Client{base: strings.TrimRight(cfg.URL, "/"), tokenFile: cfg.TokenFile, token: cfg.Token, http: hc}, nil
}

// Start asks Flow to run the agent. An error is a transport failure: Flow
// could not be asked or its answer could not be read.
func (c *Client) Start(ctx context.Context, req StartRequest) (*Answer, error) {
	return c.post(ctx, "start", req.AgentID, req)
}

// Stop asks Flow to stop the agent.
func (c *Client) Stop(ctx context.Context, req StopRequest) (*Answer, error) {
	return c.post(ctx, "stop", req.AgentID, req)
}

func (c *Client) post(ctx context.Context, op, agentID string, body any) (*Answer, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("flow runtime %s: encode request", op)
	}
	path := "/v1/runtime/agents/" + url.PathEscape(agentID) + "/" + op
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("flow runtime %s: build request", op)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.tokenFile != "" {
		tok, err := os.ReadFile(c.tokenFile)
		if err != nil {
			return nil, fmt.Errorf("flow runtime %s: read token file: %w", op, err)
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
		return nil, fmt.Errorf("flow runtime %s: %w", op, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("flow runtime %s: read response: %w", op, err)
	}
	a := &Answer{HTTPStatus: resp.StatusCode}
	if len(bytes.TrimSpace(raw)) > 0 {
		// A runtime answer, or a problem body (detail) for errors Flow
		// answers before it reaches the runtime. Both are read with the
		// wire helpers, which ignore the other's fields.
		var out flowv1.RuntimeAgentResponse
		if wire.Unmarshal(raw, &out) == nil {
			a.Status = strings.TrimSpace(out.GetStatus())
			a.RetryAfterSeconds = max(int(out.GetRetryAfterSeconds()), 0)
			a.Detail = out.GetError()
			a.WasRunning = out.WasRunning
		}
		if a.Detail == "" {
			var problem commonv1.Problem
			if wire.Unmarshal(raw, &problem) == nil {
				a.Detail = problem.GetDetail()
			}
		}
		a.Detail = clip(a.Detail)
	}
	if a.RetryAfterSeconds == 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && n > 0 {
			a.RetryAfterSeconds = n
		}
	}
	return a, nil
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxDetail {
		return s[:maxDetail] + "…"
	}
	return s
}
