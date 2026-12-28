// SPDX-License-Identifier: Apache-2.0

// Package nexus is the small part of the Nexus VM API that Hive needs to
// replace an agent in place and to wake a persistent agent whose VM Nexus
// reaped, and to provision an agent's drives. It deliberately has no way to run
// an arbitrary command. It creates drives only with an idempotency key and
// removes them only conditionally, when nobody used or changed them (keyed.go);
// otherwise it can only attach and detach existing drives, and create and
// delete VMs, which Nexus limits to Hive's own agent-tagged VMs.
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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	adjutantv1 "github.com/Work-Fort/Proto/gen/go/workfort/adjutant/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	nexusv1 "github.com/Work-Fort/Proto/gen/go/workfort/nexus/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

// StateRunning is the state of a VM whose main process runs. A draining VM is
// still running.
const StateRunning = "running"

// StateStopped is the state of a VM that was stopped and is not stopping.
const StateStopped = "stopped"

// ErrVMNotFound is returned when Nexus has no VM with the registered ID.
var ErrVMNotFound = errors.New("nexus has no VM with this ID")

// ErrSharesUnsupported is returned by a Nexus that cannot change the shares of
// an existing VM.
var ErrSharesUnsupported = errors.New("this Nexus cannot change the shares of a VM; it needs v0.57.0 or later, with PATCH /v1/vms/{id}/shares")

// The only commands Hive ever runs in a VM. Never build these from input.
var (
	cmdDrain       = []string{"adjutant", "drain"}
	cmdDrainStatus = []string{"adjutant", "drain", "--status", "--json"}
	cmdDrainCancel = []string{"adjutant", "drain", "--cancel"}
)

const (
	requestTimeout   = 90 * time.Second
	maxResponseBytes = 8 << 20
	// maxIdleConnsPerHost is how many idle connections to one Nexus are kept
	// (see New).
	maxIdleConnsPerHost = 64
	maxDetail           = 200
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
	// Shares are the names of the attached host shares, <share> or
	// <share>/<folder>.
	Shares []string `json:"shares"`
	// StoppedTTLSec is how long Nexus keeps the stopped VM; 0 is forever.
	StoppedTTLSec int `json:"stopped_ttl_sec"`
	// Cores is the VM's CPU core limit; 0 is no limit.
	Cores int `json:"cores,omitempty"`
	// MemoryMiB is the VM's memory limit in MiB; 0 is no limit, or a Nexus
	// that only reports MemoryGiB.
	MemoryMiB int `json:"memory_mib,omitempty"`
	// MemoryGiB is the memory limit in GiB, rounded up from MemoryMiB.
	MemoryGiB int `json:"memory_gib,omitempty"`
	// Health is Nexus' restart supervision of the VM; nil for Nexus releases
	// that do not report it.
	Health *Health `json:"health,omitempty"`
	// RestartGaveUp is set when Nexus stopped restarting the VM.
	RestartGaveUp bool `json:"restart_gave_up,omitempty"`
	// Hold is the VM's Nexus hold (workfort.nexus.v1 VmHold); nil when the
	// VM was never held or Nexus does not report holds.
	Hold *VMHold `json:"hold,omitempty"`
}

// vmFromProto keeps the part of a workfort.nexus.v1 Vm that Hive reads.
func vmFromProto(pb *nexusv1.Vm) *VM {
	vm := &VM{
		ID: pb.GetId(), NodeID: pb.GetNodeId(), Name: pb.GetName(), State: pb.GetState(), Draining: pb.GetDraining(),
		ExitReason: pb.GetExitReason(), Image: pb.GetImage(), Env: pb.GetEnv(), Tags: pb.GetTags(), Shares: pb.GetShares(),
		StoppedTTLSec: int(pb.GetStoppedTtlSec()), Cores: int(pb.GetCores()), MemoryMiB: int(pb.GetMemoryMib()),
		MemoryGiB: int(pb.GetMemoryGib()), RestartGaveUp: pb.GetRestartGaveUp(),
	}
	if h := pb.GetHealth(); h != nil {
		vm.Health = &Health{State: h.GetState(), Restarts: int(h.GetRestarts()), GaveUp: h.GetGaveUp(), LastFailure: h.GetLastFailure()}
	}
	if h := pb.GetHold(); h != nil {
		vm.Hold = &VMHold{Held: h.GetHeld(), Generation: h.GetGeneration(), HoldID: h.GetHoldId(), Reason: h.GetReason()}
	}
	return vm
}

// VMHold is a Nexus VM hold. While held, Nexus starts nothing on the VM until
// an explicit release; Hive never overrides it.
type VMHold struct {
	Held       bool   `json:"held"`
	Generation uint32 `json:"generation"`
	// HoldID is the caller's opaque ID; Flow passes its own hold ID.
	HoldID string `json:"hold_id,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Held reports whether Nexus holds the VM.
func (vm *VM) Held() bool { return vm.Hold != nil && vm.Hold.Held }

// CheckHeld is the check Nexus (v0.75.0 and later) sets on a 409 when it
// refuses to start or resume a held VM.
const CheckHeld = "held"

// IsHoldRefusal reports whether Nexus refused a call because the VM is held:
// a 409 with check "held". Nexus releases before v0.75.0 set no check; for
// them it falls back to a 4xx whose detail has "held" or "hold" as a whole
// word.
func IsHoldRefusal(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Check != "" {
		return ae.Status == http.StatusConflict && ae.Check == CheckHeld
	}
	return ae.Status >= 400 && ae.Status <= 499 && holdWord.MatchString(ae.Detail)
}

var holdWord = regexp.MustCompile(`(?i)\b(held|hold)\b`)

// Health is how Nexus' restart supervision sees a VM.
type Health struct {
	State    string `json:"state,omitempty"`
	Restarts int    `json:"restarts"`
	// GaveUp is set when Nexus stopped restarting the VM after it kept failing.
	GaveUp      bool   `json:"gave_up"`
	LastFailure string `json:"last_failure,omitempty"`
}

// Asleep reports whether the VM was stopped on purpose and is down for good:
// not running, not draining, and not one that Nexus may restart.
func (vm *VM) Asleep() bool {
	return vm.State == StateStopped && !vm.Draining && !vm.StoppedItself()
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

// DrainStatus is the output of `adjutant drain --status --json`, decoded
// leniently with the wire helpers (unknown keys are ignored).
//
// Ready, ProfileRevision and Healthy are nil for Adjutant releases that cannot
// report them. Error says why the agent could not start with its profile.
// AuthRefs are the credential directories mounted under
// ADJUTANT_AUTH_SHARE_DIR (default /run/workfort-auth) and SecretRefs the
// secret files under ADJUTANT_SECRETS_DIR (default /run/secrets). A missing
// list means that none is mounted: the wire helpers leave out empty repeated
// fields, and every Adjutant since v0.51.0 reports both. UnhealthyReason says
// why the agent is not healthy: start_failed, sign_in, provider_limit,
// prompt_failed or starting.
type DrainStatus = adjutantv1.DrainStatus

// APIError is a non-2xx answer from Nexus. Transport failures are not.
type APIError struct {
	Op     string
	Status int
	Detail string
	// Code and Check are the machine-readable code and check of the error
	// body; empty when Nexus sent none.
	Code  string
	Check string
	// Provisioning is the code of a refused keyed call (see Refusal).
	Provisioning commonv1.ProvisioningErrorCode
	// RetryAfter is the Retry-After header in seconds; 0 when absent.
	RetryAfter int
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
	// Keep a connection per concurrent call open between calls. Go keeps only
	// two idle connections per host by default, so concurrent reads (the auto
	// switch list reads many VMs at once) would otherwise pay a new TCP and
	// TLS handshake for most calls, which across a VPN is several round trips.
	hc.Transport.(*http.Transport).MaxIdleConnsPerHost = maxIdleConnsPerHost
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

// ForNode returns a client for the Nexus node at nodeURL with the same
// identity. VM changes of a caller with a vm_scope must go to the node that
// owns the VM: Nexus refuses to forward them to a peer.
func (c *Client) ForNode(nodeURL string) (*Client, error) {
	u, err := url.Parse(nodeURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("nexus node url must be an http(s) URL without credentials")
	}
	return &Client{base: strings.TrimRight(nodeURL, "/"), tokenFile: c.tokenFile, http: c.http}, nil
}

// retryAfter parses a Retry-After header given in seconds.
func retryAfter(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// do sends one request. With secret set, an error never includes the response
// body, because Nexus may echo the rejected value.
//
// out, when set, is read with the generated Proto type and the wire helpers
// (workfort.nexus.v1), which ignore unknown fields.
func (c *Client) do(ctx context.Context, op, method, path string, secret bool, body any, out proto.Message) error {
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
		ae := &APIError{Op: op, Status: resp.StatusCode, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
		var problem commonv1.Problem
		if wire.Unmarshal(raw, &problem) == nil {
			// Code and check are fixed identifiers, never secrets.
			ae.Code, ae.Check = clip(problem.GetCode()), clip(problem.GetCheck())
			if !secret {
				ae.Detail = clip(problem.GetDetail())
			}
		}
		var refusal commonv1.ProvisioningError
		if wire.Unmarshal(raw, &refusal) == nil {
			ae.Provisioning = refusal.GetCode()
			if ae.Detail == "" && !secret {
				ae.Detail = clip(refusal.GetMessage())
			}
		}
		return ae
	}
	if err != nil {
		return fmt.Errorf("nexus %s: read response: %w", op, err)
	}
	if out != nil && wire.Unmarshal(raw, out) != nil {
		return fmt.Errorf("nexus %s: malformed response", op)
	}
	return nil
}

func vmPath(id, action string) string { return "/v1/vms/" + url.PathEscape(id) + action }

// GetVM returns the VM with this ID. Nexus also resolves names, so an answer
// for another ID counts as not found.
func (c *Client) GetVM(ctx context.Context, id string) (*VM, error) {
	var pb nexusv1.Vm
	err := c.do(ctx, "get VM", http.MethodGet, vmPath(id, ""), false, nil, &pb)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil, ErrVMNotFound
	}
	if err != nil {
		return nil, err
	}
	vm := vmFromProto(&pb)
	if vm.ID != id {
		return nil, ErrVMNotFound
	}
	return vm, nil
}

// exec runs one of the fixed commands above and returns its stdout. Nexus
// answers 200 even when the command fails, so the exit code is checked here.
func (c *Client) exec(ctx context.Context, id string, cmd []string) (string, error) {
	var res nexusv1.ExecVmResponse
	if err := c.do(ctx, "exec", http.MethodPost, vmPath(id, "/exec"), false, map[string]any{"cmd": cmd}, &res); err != nil {
		return "", err
	}
	name := strings.Join(cmd, " ")
	if res.ExitCode == nil {
		return "", fmt.Errorf("%q: nexus reported no exit code", name)
	}
	if res.GetExitCode() != 0 {
		return "", fmt.Errorf("%q exited with code %d: %s", name, res.GetExitCode(), clip(res.GetStderr()))
	}
	return res.GetStdout(), nil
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
	if wire.Unmarshal([]byte(out), &st) != nil {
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

// ResizeVM sets the stopped VM's CPU cores and memory; the next start applies
// them. The VM keeps its ID, drives, environment and root filesystem. Both
// values are always sent: 0 means no limit to Nexus, not unchanged. Nexus
// answers 409 while the VM runs, and refuses sizes over its policy limits or
// quota. Needs vm:launch.
func (c *Client) ResizeVM(ctx context.Context, id string, cores, memoryGiB int) error {
	return c.do(ctx, "resize VM", http.MethodPut, vmPath(id, "/resources"), false, map[string]int{"cores": cores, "memory_gib": memoryGiB}, nil)
}

// SetImageOptions are the optional parts of a workfort.nexus.v1
// SetVmImageRequest.
type SetImageOptions struct {
	// AllowRoot lets the VM run from a root (USER 0) image, which Nexus
	// refuses without it under vm-root-check=enforce; AllowRootReason must
	// be set with it. When false, neither is sent and Nexus keeps the VM's
	// setting.
	AllowRoot       bool
	AllowRootReason string
}

// setImageRequest is the body of PUT /v1/vms/{id}/image. allow_root is
// left out unless set, so that Nexus keeps the VM's setting.
type setImageRequest struct {
	Image           string `json:"image"`
	AllowRoot       bool   `json:"allow_root,omitempty"`
	AllowRootReason string `json:"allow_root_reason,omitempty"`
}

// newSetImageRequest builds the body that SetImage sends.
func newSetImageRequest(image string, opts SetImageOptions) setImageRequest {
	req := setImageRequest{Image: image}
	if opts.AllowRoot {
		req.AllowRoot, req.AllowRootReason = true, opts.AllowRootReason
	}
	return req
}

// SetImage recreates the stopped VM's container from image, keeping its drives.
func (c *Client) SetImage(ctx context.Context, id, image string, opts SetImageOptions) error {
	return c.do(ctx, "set image", http.MethodPut, vmPath(id, "/image"), false, newSetImageRequest(image, opts), nil)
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

// PatchShares attaches and detaches single host shares of a stopped VM and
// keeps the others. It applies at the next start. A Nexus without the endpoint
// fails with ErrSharesUnsupported; one that says the VM is not stopped with
// HTTP 409.
func (c *Client) PatchShares(ctx context.Context, id string, add, remove []string) error {
	body := map[string]any{}
	if len(add) > 0 {
		body["add"] = add
	}
	if len(remove) > 0 {
		body["remove"] = remove
	}
	err := c.do(ctx, "patch shares", http.MethodPatch, vmPath(id, "/shares"), false, body, nil)
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed) {
		return fmt.Errorf("%w: %w", ErrSharesUnsupported, err)
	}
	return err
}

// CheckPatchShares reports whether Hive may change the shares of the running VM
// id. It asks to detach share, which must not be attached, so it changes
// nothing even if the VM has just stopped. Nexus checks the permission before
// it refuses a running VM with 409; an empty change would get its 400 before
// that.
func (c *Client) CheckPatchShares(ctx context.Context, id, share string) error {
	err := c.PatchShares(ctx, id, nil, []string{share})
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusConflict {
		return nil
	}
	return err
}

// CreateVMRequest is the VM Hive creates to wake an agent. Owner is never
// sent, so Nexus makes Hive's identity the owner, which its vm_scope needs.
// Env may hold values that must not appear in errors.
type CreateVMRequest struct {
	Name           string            `json:"name"`
	Tags           []string          `json:"tags,omitempty"`
	Image          string            `json:"image,omitempty"`
	NetworkID      string            `json:"network_id,omitempty"`
	RootSize       string            `json:"root_size,omitempty"`
	Cores          int               `json:"cores,omitempty"`
	MemoryGiB      int               `json:"memory_gib,omitempty"`
	IdleTimeoutSec int               `json:"idle_timeout_sec,omitempty"`
	MaxDurationSec int               `json:"max_duration_sec,omitempty"`
	StoppedTTLSec  int               `json:"stopped_ttl_sec,omitempty"`
	RunsAs         string            `json:"runs_as,omitempty"`
	RestartPolicy  string            `json:"restart_policy,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Shares         []string          `json:"shares,omitempty"`
	// AllowRoot lets the VM run from a root (USER 0) image; AllowRootReason
	// must be set with it. Both are left out when AllowRoot is false.
	AllowRoot       bool   `json:"allow_root,omitempty"`
	AllowRootReason string `json:"allow_root_reason,omitempty"`
}

// CreateVM creates a stopped VM and returns it.
func (c *Client) CreateVM(ctx context.Context, req CreateVMRequest) (*VM, error) {
	var pb nexusv1.Vm
	if err := c.do(ctx, "create VM", http.MethodPost, "/v1/vms", false, req, &pb); err != nil {
		// The detail tells a full quota from other refusals, but Nexus may
		// echo a rejected environment value: those are removed.
		var ae *APIError
		if errors.As(err, &ae) {
			ae.Detail = redact(ae.Detail, req.Env)
		}
		return nil, err
	}
	vm := vmFromProto(&pb)
	if vm.ID == "" {
		return nil, errors.New("nexus create VM: no VM ID in the response")
	}
	return vm, nil
}

// DeleteVM deletes a VM. Its drives stay. A VM that is gone already counts as
// deleted.
func (c *Client) DeleteVM(ctx context.Context, id string) error {
	err := c.do(ctx, "delete VM", http.MethodDelete, vmPath(id, ""), false, nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}

func drivePath(id, action string) string { return "/v1/drives/" + url.PathEscape(id) + action }

// AttachDrive attaches an existing drive to a stopped VM.
func (c *Client) AttachDrive(ctx context.Context, driveID, vmID string, readOnly bool) error {
	body := map[string]any{"vm_id": vmID}
	if readOnly {
		body["read_only"] = true
	}
	return c.do(ctx, "attach drive", http.MethodPost, drivePath(driveID, "/attach"), false, body, nil)
}

// DetachDrive detaches a drive from a stopped VM. Other VMs keep it.
func (c *Client) DetachDrive(ctx context.Context, driveID, vmID string) error {
	return c.do(ctx, "detach drive", http.MethodPost, drivePath(driveID, "/detach")+"?vm_id="+url.QueryEscape(vmID), false, nil, nil)
}

// HasImage reports whether cluster node nodeID has image ref. GET /v1/images
// only lists the images of the node that answers, so for another node the
// request goes through Nexus's peer proxy.
func (c *Client) HasImage(ctx context.Context, nodeID, ref string) (bool, error) {
	path := "/v1/images"
	if nodeID != "" {
		var peers nexusv1.ListPeersResponse
		err := c.do(ctx, "list peers", http.MethodGet, "/v1/peers", false, nil, &peers)
		var ae *APIError
		if err != nil && (!errors.As(err, &ae) || ae.Status != http.StatusNotFound) {
			return false, err
		}
		// Without the peer route there is only this node.
		if err == nil && peers.GetSelf() != nodeID {
			path = "/v1/peers/" + url.PathEscape(nodeID) + "/v1/images"
		}
		path += "?node_id=" + url.QueryEscape(nodeID)
	}
	var list nexusv1.ListImagesResponse
	if err := c.do(ctx, "list images", http.MethodGet, path, false, nil, &list); err != nil {
		return false, err
	}
	return slices.ContainsFunc(list.GetImages(), func(i *nexusv1.NodeImage) bool {
		return i.GetRef() == ref
	}), nil
}

// redact removes the values of env from s.
func redact(s string, env map[string]string) string {
	values := make([]string, 0, len(env))
	for _, v := range env {
		if len(v) >= 4 {
			values = append(values, v)
		}
	}
	// Longest first, so that no part of a longer value remains.
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		s = strings.ReplaceAll(s, v, "[redacted]")
	}
	return s
}

// clip makes foreign text fit for a one-line error message.
func clip(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if r := []rune(s); len(r) > maxDetail {
		s = string(r[:maxDetail]) + "..."
	}
	return s
}
