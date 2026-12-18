// SPDX-License-Identifier: Apache-2.0

// Package nexus is the small part of the Nexus VM API that Hive needs to
// replace an agent in place. It deliberately has no way to run an arbitrary
// command, to touch drives, or to create or delete a VM.
package nexus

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
	"slices"
	"strings"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

// StateRunning is the state of a VM whose main process runs. A draining VM is
// still running.
const StateRunning = "running"

// ErrVMNotFound is returned when Nexus has no VM with the registered ID.
var ErrVMNotFound = errors.New("nexus has no VM with this ID")

// The only commands Hive ever runs in a VM. Never build these from input.
var (
	cmdDrain       = []string{"adjutant", "drain"}
	cmdDrainStatus = []string{"adjutant", "drain", "--status", "--json"}
	cmdDrainCancel = []string{"adjutant", "drain", "--cancel"}
)

const (
	requestTimeout   = 90 * time.Second
	maxResponseBytes = 8 << 20
	maxDetail        = 200
)

// VM is the part of a Nexus VM that Hive reads. Env may hold secrets.
type VM struct {
	ID       string `json:"id"`
	NodeID   string `json:"node_id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Draining bool   `json:"draining"`
	// ExitReason says why the VM last stopped: exited, crashed or stopped.
	ExitReason string            `json:"exit_reason"`
	Image      string            `json:"image"`
	Env        map[string]string `json:"env"`
	Tags       []string          `json:"tags"`
	// StoppedTTLSec is how long Nexus keeps the stopped VM; 0 is forever.
	StoppedTTLSec int `json:"stopped_ttl_sec"`
	// Health is Nexus' restart supervision of the VM; nil for Nexus releases
	// that do not report it.
	Health *Health `json:"health,omitempty"`
	// RestartGaveUp is set when Nexus stopped restarting the VM.
	RestartGaveUp bool `json:"restart_gave_up,omitempty"`
}

// Health is how Nexus' restart supervision sees a VM.
type Health struct {
	State    string `json:"state,omitempty"`
	Restarts int    `json:"restarts"`
	// GaveUp is set when Nexus stopped restarting the VM after it kept failing.
	GaveUp      bool   `json:"gave_up"`
	LastFailure string `json:"last_failure,omitempty"`
}

// DeletedWhenStopped reports whether Nexus would delete the VM some time after
// it stopped.
func (vm *VM) DeletedWhenStopped() bool {
	return vm.StoppedTTLSec > 0 && !slices.Contains(vm.Tags, "do-not-reap")
}

// StoppedItself reports whether the VM is down without having been told to
// stop. Nexus may then be about to restart it; Stop prevents that.
func (vm *VM) StoppedItself() bool {
	return vm.State != StateRunning && (vm.ExitReason == "exited" || vm.ExitReason == "crashed")
}

// DrainStatus is the output of `adjutant drain --status --json`.
type DrainStatus struct {
	// State is running, draining or drained.
	State string `json:"state"`
	// Ready and ProfileRevision are nil for Adjutant releases that cannot
	// report them.
	Ready           *bool  `json:"ready"`
	ProfileRevision *int64 `json:"profile_revision"`
	// Error says why the agent could not start with its profile.
	Error string `json:"error"`
	// AuthRefs are the credential directories mounted under
	// ADJUTANT_AUTH_SHARE_DIR (default /run/workfort-auth) and SecretRefs the
	// secret files under ADJUTANT_SECRETS_DIR (default /run/secrets). Nil
	// means an older Adjutant that does not report them; an empty non-nil
	// slice means that none is mounted.
	AuthRefs   []string `json:"auth_refs"`
	SecretRefs []string `json:"secret_refs"`
	// Healthy is Adjutant's own verdict; nil for releases that do not report
	// it. UnhealthyReason says why it is not healthy: start_failed, sign_in,
	// provider_limit, prompt_failed or starting.
	Healthy         *bool  `json:"healthy"`
	UnhealthyReason string `json:"unhealthy_reason"`
	UnhealthyDetail string `json:"unhealthy_detail"`
}

// APIError is a non-2xx answer from Nexus. Transport failures are not.
type APIError struct {
	Op     string
	Status int
	Detail string
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("nexus %s: HTTP %d", e.Op, e.Status)
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

// Config configures a Client.
type Config struct {
	URL string
	// ClientCert and ClientKey are the mTLS identity (service-hive).
	ClientCert string
	ClientKey  string
	CACert     string
	// TokenFile holds a Bearer token; it is read again for every request.
	TokenFile string
}

// Client calls the Nexus API.
type Client struct {
	base      string
	tokenFile string
	http      *http.Client
}

// New creates a Client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("nexus url must be an http(s) URL without credentials")
	}
	if (cfg.ClientCert == "") != (cfg.ClientKey == "") {
		return nil, errors.New("nexus client certificate and key must be set together")
	}
	hc, err := hiveauth.NewHTTPClient(cfg.CACert, requestTimeout)
	if err != nil {
		return nil, err
	}
	// A redirect could send the token elsewhere or repeat a change.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.ClientCert != "" {
		load := func() (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(cfg.ClientCert, cfg.ClientKey)
			if err != nil {
				return nil, fmt.Errorf("load nexus client certificate: %w", err)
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
	return &Client{base: strings.TrimRight(cfg.URL, "/"), tokenFile: cfg.TokenFile, http: hc}, nil
}

// do sends one request. With secret set, an error never includes the response
// body, because Nexus may echo the rejected value.
func (c *Client) do(ctx context.Context, op, method, path string, secret bool, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("nexus %s: encode request", op)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return fmt.Errorf("nexus %s: build request", op)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.tokenFile != "" {
		tok, err := os.ReadFile(c.tokenFile)
		if err != nil {
			return fmt.Errorf("nexus %s: read token file: %w", op, err)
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
		return fmt.Errorf("nexus %s: %w", op, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		ae := &APIError{Op: op, Status: resp.StatusCode}
		var problem struct {
			Detail string `json:"detail"`
		}
		if !secret && json.Unmarshal(raw, &problem) == nil {
			ae.Detail = clip(problem.Detail)
		}
		return ae
	}
	if err != nil {
		return fmt.Errorf("nexus %s: read response: %w", op, err)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return fmt.Errorf("nexus %s: malformed response", op)
	}
	return nil
}

func vmPath(id, action string) string { return "/v1/vms/" + url.PathEscape(id) + action }

// GetVM returns the VM with this ID. Nexus also resolves names, so an answer
// for another ID counts as not found.
func (c *Client) GetVM(ctx context.Context, id string) (*VM, error) {
	var vm VM
	err := c.do(ctx, "get VM", http.MethodGet, vmPath(id, ""), false, nil, &vm)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil, ErrVMNotFound
	}
	if err != nil {
		return nil, err
	}
	if vm.ID != id {
		return nil, ErrVMNotFound
	}
	return &vm, nil
}

// exec runs one of the fixed commands above and returns its stdout. Nexus
// answers 200 even when the command fails, so the exit code is checked here.
func (c *Client) exec(ctx context.Context, id string, cmd []string) (string, error) {
	var res struct {
		ExitCode *int   `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := c.do(ctx, "exec", http.MethodPost, vmPath(id, "/exec"), false, map[string]any{"cmd": cmd}, &res); err != nil {
		return "", err
	}
	name := strings.Join(cmd, " ")
	if res.ExitCode == nil {
		return "", fmt.Errorf("%q: nexus reported no exit code", name)
	}
	if *res.ExitCode != 0 {
		return "", fmt.Errorf("%q exited with code %d: %s", name, *res.ExitCode, clip(res.Stderr))
	}
	return res.Stdout, nil
}

// Drain asks the agent to finish its turn, save its handoff and stay idle.
func (c *Client) Drain(ctx context.Context, id string) error {
	_, err := c.exec(ctx, id, cmdDrain)
	return err
}

// CancelDrain returns the agent to normal work.
func (c *Client) CancelDrain(ctx context.Context, id string) error {
	_, err := c.exec(ctx, id, cmdDrainCancel)
	return err
}

// DrainStatus reads the agent's drain state and boot result.
func (c *Client) DrainStatus(ctx context.Context, id string) (*DrainStatus, error) {
	out, err := c.exec(ctx, id, cmdDrainStatus)
	if err != nil {
		return nil, err
	}
	var st DrainStatus
	if json.Unmarshal([]byte(out), &st) != nil {
		return nil, fmt.Errorf("%q printed no valid JSON", strings.Join(cmdDrainStatus, " "))
	}
	st.Error = clip(st.Error)
	st.UnhealthyDetail = clip(st.UnhealthyDetail)
	st.UnhealthyReason = clip(st.UnhealthyReason)
	return &st, nil
}

// Stop tells the VM to stop and returns once Nexus accepted that, without
// waiting: the VM is running and draining until it has exited, and is killed
// after graceSec. Because the stop is async, the VM then stays stopped until
// Start, whatever its restart policy, even if Nexus restarts. It succeeds when
// the VM is stopped already, which then stays stopped too. Needs Nexus v0.34.0.
func (c *Client) Stop(ctx context.Context, id string, graceSec int) error {
	return c.do(ctx, "stop VM", http.MethodPost, vmPath(id, "/stop"), false, map[string]any{"async": true, "grace_sec": graceSec}, nil)
}

// Start starts a stopped VM.
func (c *Client) Start(ctx context.Context, id string) error {
	return c.do(ctx, "start VM", http.MethodPost, vmPath(id, "/start"), false, nil, nil)
}

// SetImage recreates the stopped VM's container from image, keeping its drives.
func (c *Client) SetImage(ctx context.Context, id, image string) error {
	return c.do(ctx, "set image", http.MethodPut, vmPath(id, "/image"), false, map[string]string{"image": image}, nil)
}

// PatchEnv changes single environment variables and keeps the others.
func (c *Client) PatchEnv(ctx context.Context, id string, set map[string]string, unset []string) error {
	body := map[string]any{}
	if len(set) > 0 {
		body["set"] = set
	}
	if len(unset) > 0 {
		body["unset"] = unset
	}
	return c.do(ctx, "patch env", http.MethodPatch, vmPath(id, "/env"), true, body, nil)
}

// HasImage reports whether cluster node nodeID has image ref. GET /v1/images
// only lists the images of the node that answers, so for another node the
// request goes through Nexus's peer proxy.
func (c *Client) HasImage(ctx context.Context, nodeID, ref string) (bool, error) {
	path := "/v1/images"
	if nodeID != "" {
		var peers struct {
			Self string `json:"self"`
		}
		err := c.do(ctx, "list peers", http.MethodGet, "/v1/peers", false, nil, &peers)
		var ae *APIError
		if err != nil && (!errors.As(err, &ae) || ae.Status != http.StatusNotFound) {
			return false, err
		}
		// Without the peer route there is only this node.
		if err == nil && peers.Self != nodeID {
			path = "/v1/peers/" + url.PathEscape(nodeID) + "/v1/images"
		}
		path += "?node_id=" + url.QueryEscape(nodeID)
	}
	var list struct {
		Images []struct {
			Ref string `json:"ref"`
		} `json:"images"`
	}
	if err := c.do(ctx, "list images", http.MethodGet, path, false, nil, &list); err != nil {
		return false, err
	}
	return slices.ContainsFunc(list.Images, func(i struct {
		Ref string `json:"ref"`
	}) bool {
		return i.Ref == ref
	}), nil
}

// clip makes foreign text fit for a one-line error message.
func clip(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if r := []rune(s); len(r) > maxDetail {
		s = string(r[:maxDetail]) + "..."
	}
	return s
}
