// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Wake statuses. Every answer of POST /v1/agents/{id}/wake carries one.
const (
	WakeWaking           = "waking"
	WakeAlreadyRunning   = "already_running"
	WakeDisabled         = "disabled"
	WakeLocked           = "locked"
	WakeNotWakeable      = "not_wakeable"
	WakeCapacityExceeded = "capacity_exceeded"
	WakeDriveAttached    = "drive_attached"
	WakeNexusUnavailable = "nexus_unavailable"
	// WakeRuntimeUnavailable is a wake whose agent runtime other than Nexus
	// (Flow's local runtime) could not be reached.
	WakeRuntimeUnavailable = "runtime_unavailable"
)

const (
	// wakeHolder holds the agent's replacement lock during a wake.
	wakeHolder = "hive:wake"
	// DefaultRetryAfterSec is how long a caller waits after a full Nexus,
	// unless Nexus says otherwise.
	DefaultRetryAfterSec = 60
	// cleanupTimeout bounds removing a VM that could not be woken.
	cleanupTimeout = 30 * time.Second
)

// WakeVMs is the Nexus API of one node that a wake needs (see nexus.Client).
type WakeVMs interface {
	VMs
	CreateVM(ctx context.Context, req domain.CreateVMRequest) (*domain.VM, error)
	AttachDrive(ctx context.Context, driveID, vmID string, readOnly bool) error
	DetachDrive(ctx context.Context, driveID, vmID string) error
	DeleteVM(ctx context.Context, id string) error
}

// NodeFunc returns the Nexus API of the node at nodeURL. A wake talks to the
// node directly: Nexus does not forward VM changes of a caller with a
// vm_scope to its peers.
type NodeFunc func(nodeURL string) (WakeVMs, error)

// AgentRuntime runs persistent agents. On a cluster Nexus runs them (the
// default, see nexusRuntime); in local mode Flow's local runtime plays
// Nexus's part (see FlowRuntime). Service.Wake takes the agent's replacement
// lock and checks its switch before it calls Start.
type AgentRuntime interface {
	// Start makes sure the agent runs. spec is the agent's stored wake
	// spec, nil without one. It returns the image the agent runs, if known,
	// for the audit log. Errors other than *WakeError are Hive's own
	// failures.
	Start(ctx context.Context, agent *domain.Agent, spec *domain.AgentWakeSpec) (*WakeResult, string, error)
	// Stop stops the agent. An agent that does not run is stopped.
	Stop(ctx context.Context, agent *domain.Agent) (*StopResult, error)
}

// StopResult is a stop that the agent runtime carried out.
type StopResult struct {
	// WasRunning says whether the agent ran when the stop was requested. Nil
	// when the runtime does not tell.
	WasRunning *bool
}

// WakeRequest says who asked to wake an agent and why. It is only logged.
type WakeRequest struct {
	Reason      string
	Channel     string
	MessageID   string
	RequestedBy string
}

// WakeResult is a successful wake.
type WakeResult struct {
	// Status is WakeWaking or WakeAlreadyRunning.
	Status    string
	AgentID   string
	NexusVMID string
	// Recreated is set when Hive created a new VM from the wake spec.
	Recreated bool
	// Resize is set when Hive resized the stopped VM to the wake spec's size
	// before it started it, or tried to (see domain.VMResize.Failed).
	Resize *domain.VMResize
}

// WakeError is a wake that did not happen. Its message never holds an
// environment value.
type WakeError struct {
	// Status is one of the Wake* statuses other than waking and
	// already_running.
	Status string
	// RetryAfterSec is set for WakeCapacityExceeded.
	RetryAfterSec int
	// HoldCheck and HoldID are set for WakeHeld and WakeHoldUnavailable
	// (see HoldCheck*).
	HoldCheck string
	HoldID    string
	Err       error
}

func (e *WakeError) Error() string { return e.Err.Error() }
func (e *WakeError) Unwrap() error { return e.Err }

// holdWakeErr turns a *HoldBlock into a *WakeError with status held or
// hold_unavailable; other errors are returned as they are.
func holdWakeErr(err error) error {
	b, ok := asHoldBlock(err)
	if !ok {
		return err
	}
	return &WakeError{Status: b.WakeStatus(), HoldCheck: b.Check, HoldID: b.HoldID, Err: b}
}

func wakeErr(status string, format string, args ...any) *WakeError {
	return &WakeError{Status: status, Err: fmt.Errorf(format, args...)}
}

// nexusWakeErr classifies a failed Nexus call (locked contract,
// #workfort#1396 and #workfort#1401). Only a 403 that says that a quota is
// exceeded means a full Nexus; other refusals are configuration errors.
func nexusWakeErr(what string, err error) *WakeError {
	if a, ok := domain.AsRemoteAnswer(err); ok {
		retry := a.RetryAfterSec
		if retry <= 0 {
			retry = DefaultRetryAfterSec
		}
		switch {
		case a.Status == http.StatusForbidden && strings.Contains(strings.ToLower(a.Detail), "quota exceeded"):
			return &WakeError{Status: WakeCapacityExceeded, RetryAfterSec: DefaultRetryAfterSec, Err: fmt.Errorf("%s: %w", what, err)}
		case a.Status == http.StatusTooManyRequests || a.Status == http.StatusServiceUnavailable:
			return &WakeError{Status: WakeCapacityExceeded, RetryAfterSec: retry, Err: fmt.Errorf("%s: %w", what, err)}
		}
	}
	return &WakeError{Status: WakeNexusUnavailable, Err: fmt.Errorf("%s: %w", what, err)}
}

// driveAttached reports whether Nexus refused a drive because another VM
// has it.
func driveAttached(err error) bool {
	a, ok := domain.AsRemoteAnswer(err)
	return ok && (a.Status == http.StatusConflict || strings.Contains(strings.ToLower(a.Detail), "drive is attached"))
}

// Wake makes sure the persistent agent runs. Under the agent's replacement
// lock it checks the agent's switch, reads its wake spec and hands both to
// the agent runtime (see AgentRuntime): Nexus starts a stopped VM, or
// recreates one that it reaped from the wake spec, on the agent's last image
// and with its current profile; in local mode Flow's local runtime starts
// it. It never waits for the agent to be ready. Errors other than *WakeError
// are Hive's own failures.
func (s *Service) Wake(ctx context.Context, agentID, actor string, req WakeRequest) (res *WakeResult, err error) {
	if s == nil {
		return nil, &WakeError{Status: WakeNexusUnavailable, Err: ErrDisabled}
	}
	var image string
	defer func() { s.auditWake(agentID, actor, req, image, res, err) }()

	if lock, lerr := s.Store.AcquireReplacementLock(ctx, agentID, wakeHolder, "waking the agent", s.Timing.LockTTL); lerr != nil {
		switch {
		case errors.Is(lerr, domain.ErrReplacementLocked) && lock != nil:
			return nil, wakeErr(WakeLocked, "the agent's replacement lock is held by %s until %s", lock.Holder, lock.ExpiresAt.UTC().Format(time.RFC3339))
		case errors.Is(lerr, domain.ErrReplacementLocked):
			return nil, &WakeError{Status: WakeLocked, Err: lerr}
		case errors.Is(lerr, domain.ErrNotFound):
			return nil, wakeErr(WakeNotWakeable, "agent %q does not exist", agentID)
		}
		return nil, lerr
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if rerr := s.Store.ReleaseReplacementLock(rctx, agentID, wakeHolder, false); rerr != nil && !errors.Is(rerr, domain.ErrReplacementLocked) {
			s.log().Warn("wake: release lock (it expires by itself)", "agent_id", agentID, "err", rerr)
		}
	}()

	// Read again under the lock.
	agent, err := s.Store.GetAgent(ctx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, wakeErr(WakeNotWakeable, "agent %q does not exist", agentID)
	}
	if err != nil {
		return nil, err
	}
	if switchBlocker(agent) != "" {
		if !agent.Switch.Enabled {
			return nil, wakeErr(WakeDisabled, "the agent is switched off; switch it on to bring it back")
		}
		return nil, wakeErr(WakeLocked, "the agent is being switched on (step %s)", agent.Switch.Step)
	}
	// Also when it runs already: it would take no work.
	if err := s.checkPause(ctx, agent.ID); err != nil {
		return nil, holdWakeErr(err)
	}
	spec, err := s.Store.GetAgentWakeSpec(ctx, agent.ID)
	if errors.Is(err, domain.ErrNotFound) {
		spec, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	rt := s.agentRuntime()
	if _, ok := rt.(nexusRuntime); !ok {
		// Another runtime does not tell Hive beforehand whether it will
		// start anything, so check the hold before asking it to. Nexus
		// checks it only on the paths that start or recreate a VM, so that
		// waking a running agent stays already_running.
		if err := s.checkHold(ctx, agent.ID, "wake"); err != nil {
			return nil, holdWakeErr(err)
		}
	}
	// From here a VM may start: conditional cleanup must not remove the agent
	// any more, also when the start fails halfway.
	if agent.NexusVMID != "" || spec != nil {
		if err := s.Store.MarkAgentUsed(ctx, agent.ID); err != nil {
			if errors.Is(err, domain.ErrHasDependencies) {
				return nil, &WakeError{Status: WakeNotWakeable, Err: err}
			}
			return nil, err
		}
	}
	res, image, err = rt.Start(ctx, agent, spec)
	return res, err
}

// agentRuntime returns the agent runtime that wakes agents: Config.Runtime, else
// Nexus.
func (s *Service) agentRuntime() AgentRuntime {
	if s.Runtime != nil {
		return s.Runtime
	}
	return nexusRuntime{s}
}

// nexusRuntime wakes agents through Nexus: it starts the agent's stopped VM,
// or recreates the VM that Nexus reaped from the wake spec.
type nexusRuntime struct{ s *Service }

// Start implements AgentRuntime.
func (r nexusRuntime) Start(ctx context.Context, agent *domain.Agent, spec *domain.AgentWakeSpec) (res *WakeResult, image string, err error) {
	s := r.s
	var node WakeVMs
	if spec != nil {
		switch r.specBlocker(s, spec) {
		case WakeBlockerNoNodeURL:
			return nil, "", &WakeError{Status: WakeNotWakeable, Err: errors.New("the wake spec has no node_url")}
		case WakeBlockerBackendUnconfigured:
			return nil, "", &WakeError{Status: WakeNexusUnavailable, Err: errors.New("Hive cannot reach Nexus nodes directly")}
		}
		if node, err = s.Node(spec.NodeURL); err != nil {
			return nil, "", wakeErr(WakeNotWakeable, "the wake spec's node_url cannot be used: %w", err)
		}
	}

	if agent.NexusVMID != "" {
		// Changes go through mut so the list's cached drain status of the
		// VM is dropped, whichever node the wake talks to.
		vms := s.mut()
		if node != nil {
			vms = forgettingVMs{node, &s.mounted}
		}
		vm, err := vms.GetVM(ctx, agent.NexusVMID)
		if errors.Is(err, domain.ErrVMNotFound) && node != nil {
			// The VM may live on another node than the spec's; never create
			// a second one then.
			vms = s.mut()
			vm, err = vms.GetVM(ctx, agent.NexusVMID)
		}
		switch {
		case errors.Is(err, domain.ErrVMNotFound):
			// Reaped: recreate it below.
		case err != nil:
			return nil, "", nexusWakeErr("read the agent's VM", err)
		default:
			res, err := s.wakeExisting(ctx, vms, agent, vm, spec)
			if err != nil {
				err = holdWakeErr(err)
			}
			return res, vm.Image, err
		}
	}

	if spec == nil {
		if agent.NexusVMID == "" {
			return nil, "", wakeErr(WakeNotWakeable, "the agent has no VM and no wake spec; an operator must set one with PUT /v1/agents/%s/wake-spec", agent.ID)
		}
		return nil, "", wakeErr(WakeNotWakeable, "VM %s of the agent no longer exists and the agent has no wake spec; an operator must set one with PUT /v1/agents/%s/wake-spec", agent.NexusVMID, agent.ID)
	}
	return s.recreate(ctx, node, agent, spec)
}

// Stop implements AgentRuntime: it stops the agent's VM. An agent without a
// VM, or whose VM Nexus already reaped, is stopped.
func (r nexusRuntime) Stop(ctx context.Context, agent *domain.Agent) (*StopResult, error) {
	if agent.NexusVMID == "" {
		return &StopResult{}, nil
	}
	err := r.s.mut().Stop(ctx, agent.NexusVMID, stopGraceSec)
	if errors.Is(err, domain.ErrVMNotFound) {
		return &StopResult{}, nil
	}
	if err != nil {
		return nil, nexusWakeErr("stop the agent's VM", err)
	}
	return &StopResult{}, nil
}

// wakeExisting starts the agent's stopped VM after applying what changed
// while it was down, as switching it on would, and resizes it to the wake
// spec's size (spec may be nil).
func (s *Service) wakeExisting(ctx context.Context, vms VMs, agent *domain.Agent, vm *domain.VM, spec *domain.AgentWakeSpec) (*WakeResult, error) {
	if err := CheckVMAgent(vm, agent.ID); err != nil {
		return nil, &WakeError{Status: WakeNotWakeable, Err: err}
	}
	res := &WakeResult{AgentID: agent.ID, NexusVMID: vm.ID}
	switch {
	case vm.State == domain.VMStateRunning && !vm.Draining:
		res.Status = WakeAlreadyRunning
		return res, nil
	case vm.Draining:
		return nil, wakeErr(WakeLocked, "VM %s is stopping; wake the agent once it stopped", vm.ID)
	}
	// Never override a direct Nexus hold, whatever Flow says.
	if err := nexusHeld(vm); err != nil {
		return nil, err
	}
	// Something will change or start: ask Flow first.
	if err := s.checkHold(ctx, agent.ID, "wake"); err != nil {
		return nil, err
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return nil, &WakeError{Status: WakeNotWakeable, Err: fmt.Errorf("the agent's profile does not resolve: %w", err)}
	}
	runtime := s.runtime(ctx, agent, prof)
	image, err := s.wakeTarget(ctx, vms, agent, runtime, vm)
	if err != nil {
		return nil, err
	}
	set := map[string]string{}
	want := s.wantEnv(ctx, runtime, agent.ID)
	for k := range changedEnv(want, vm.Env) {
		set[k] = want[k]
	}
	_, _, resize, _ := specSize(spec, vm)
	if (image != "" || len(set) > 0 || resize) && vm.StoppedItself() {
		// Keep Nexus from restarting it during the update.
		if err := vms.Stop(ctx, vm.ID, stopGraceSec); err != nil {
			return nil, nexusWakeErr("hold the stopped VM", err)
		}
	}
	if image != "" {
		if err := vms.SetImage(ctx, vm.ID, image, setImageOptions(spec)); err != nil {
			return nil, nexusWakeErr("change the VM's image", err)
		}
		s.recordManagedImage(ctx, agent.ID, image)
	}
	if len(set) > 0 {
		if err := vms.PatchEnv(ctx, vm.ID, set, nil); err != nil {
			return nil, nexusWakeErr("change the VM's environment", err)
		}
	}
	if resize {
		res.Resize = s.resizeToSpec(ctx, vms, agent.ID, spec, vm, func(m string) string { return scrubValues(m, nil) })
	}
	if image != "" || len(set) > 0 || res.Resize != nil {
		// Recheck right before the start: the changes took a while.
		if err := s.checkHold(ctx, agent.ID, "wake start"); err != nil {
			return nil, err
		}
	}
	if err := vms.Start(ctx, vm.ID); err != nil {
		if b, ok := asHoldBlock(nexusRefusal(err, "start the VM")); ok {
			return nil, b
		}
		return nil, nexusWakeErr("start the VM", err)
	}
	res.Status = WakeWaking
	return res, nil
}

// wakeTarget returns the image a stopped VM moves to before it starts, or ""
// to keep its own. A wake brings the agent back rather than refuse it, so an
// image that cannot be decided or is not on the node keeps the current one.
func (s *Service) wakeTarget(ctx context.Context, vms VMs, agent *domain.Agent, runtime string, vm *domain.VM) (string, error) {
	image, _, err := s.target(ctx, agent, runtime, vm)
	if errors.Is(err, errReports) {
		return "", err
	}
	if err != nil {
		s.log().Warn("wake: the VM keeps its image", "agent_id", agent.ID, "nexus_vm_id", vm.ID, "image", vm.Image, "err", err)
		return "", nil
	}
	if image == "" {
		return "", nil
	}
	ok, err := vms.HasImage(ctx, vm.NodeID, image)
	if err != nil {
		return "", nexusWakeErr("check the image", err)
	}
	if !ok {
		s.log().Warn("wake: the VM keeps its image, the new one is not on its node", "agent_id", agent.ID, "nexus_vm_id", vm.ID,
			"image", image, "node_id", vm.NodeID)
		return "", nil
	}
	return image, nil
}

// wakeImage returns the image a recreated VM runs: the current image of the
// agent's tool set on the node, else its verified or last managed image
// (moved to its runtime's variant), else the only image of its runtime in
// --runtime-images.
func (s *Service) wakeImage(ctx context.Context, agent *domain.Agent, runtime, nodeID string) (string, error) {
	if agent.ToolSet != "" {
		image, err := s.currentImage(ctx, agent.ToolSet, runtime, nodeID)
		if err != nil {
			return "", err
		}
		if image != "" {
			return image, nil
		}
	}
	vs, err := s.Store.GetAgentVerifiedState(ctx, agent.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	if vs != nil {
		for _, image := range []string{vs.VerifiedImage, vs.LastManagedImage} {
			if image == "" {
				continue
			}
			if moved, err := s.images(ctx).target(runtime, image); err == nil && moved != "" {
				return moved, nil
			}
			return image, nil
		}
	}
	variants, ok := lookupFold(s.images(ctx), runtime)
	if !ok {
		if alias, found := domain.PairedRuntime(runtime); found {
			variants, ok = lookupFold(s.images(ctx), alias)
		}
	}
	if ok && len(variants) == 1 {
		return slices.Collect(maps.Values(variants))[0], nil
	}
	if len(variants) > 1 {
		return "", wakeErr(WakeNotWakeable, "the agent's image is unknown: it has no verified state and runtime %q has several runtime images", runtime)
	}
	return "", wakeErr(WakeNotWakeable, "the agent's image is unknown: no tool set image, no verified state and no runtime image of runtime %q", runtime)
}

// recreate creates the agent's VM from spec on its node, attaches its drives,
// registers it and starts it. Whatever fails, the new VM is removed again, so
// that no stopped VM holds quota.
func (s *Service) recreate(ctx context.Context, node WakeVMs, agent *domain.Agent, spec *domain.AgentWakeSpec) (*WakeResult, string, error) {
	if err := s.CheckWakeShares(spec); err != nil {
		return nil, "", &WakeError{Status: WakeNotWakeable, Err: err}
	}
	// Ask Flow before a VM is created.
	if err := s.checkHold(ctx, agent.ID, "wake recreate"); err != nil {
		return nil, "", holdWakeErr(err)
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return nil, "", &WakeError{Status: WakeNotWakeable, Err: fmt.Errorf("the agent's profile does not resolve: %w", err)}
	}
	runtime := s.runtime(ctx, agent, prof)
	image, err := s.wakeImage(ctx, agent, runtime, spec.NodeID)
	if err != nil {
		return nil, "", err
	}
	ok, err := node.HasImage(ctx, spec.NodeID, image)
	if err != nil {
		return nil, image, nexusWakeErr("check the image", err)
	}
	if !ok {
		return nil, image, wakeErr(WakeNotWakeable, "image %s is not on the agent's node", image)
	}

	env := map[string]string{}
	maps.Copy(env, spec.Env)
	maps.Copy(env, s.wantEnv(ctx, runtime, agent.ID))
	env[AgentNameEnv] = agent.ID
	req := domain.CreateVMRequest{
		Name: spec.Name(agent.ID), Tags: spec.Tags, Image: image, NetworkID: spec.NetworkID, RootSize: spec.RootSize,
		Cores: spec.Cores, MemoryGiB: spec.MemoryGiB, IdleTimeoutSec: spec.MaxIdleMinutes * 60,
		MaxDurationSec: spec.MaxDurationMinutes * 60, StoppedTTLSec: spec.StoppedTTLSec, RunsAs: spec.RunsAs,
		RestartPolicy: spec.RestartPolicy, Env: env, Shares: spec.Shares,
	}
	if spec.AllowRoot {
		req.AllowRoot, req.AllowRootReason = true, spec.AllowRootReason
	}
	if req.StoppedTTLSec <= 0 {
		req.StoppedTTLSec = domain.DefaultWakeStoppedTTLSec
	}
	vm, err := node.CreateVM(ctx, req)
	if err != nil {
		if domain.RemoteStatus(err) == http.StatusConflict {
			return nil, image, wakeErr(WakeNotWakeable, "a VM named %s exists already on the node; register it as the agent's nexus_vm_id or delete it: %w", req.Name, err)
		}
		return nil, image, nexusWakeErr("create the VM", err)
	}

	var attached []string
	prev, registered := agent.NexusVMID, false
	fail := func(w error) (*WakeResult, string, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if registered {
			if err := s.Store.SetAgentNexusVMID(cctx, agent.ID, prev); err != nil {
				s.log().Error("ALERT wake: the agent's previous nexus_vm_id could not be restored", "agent_id", agent.ID,
					"nexus_vm_id", vm.ID, "prev_nexus_vm_id", prev, "err", err)
			}
		}
		for _, d := range attached {
			if err := node.DetachDrive(cctx, d, vm.ID); err != nil {
				s.log().Warn("wake: detach drive from the failed VM", "agent_id", agent.ID, "nexus_vm_id", vm.ID, "drive", d, "err", err)
			}
		}
		if err := node.DeleteVM(cctx, vm.ID); err != nil {
			s.log().Error("ALERT wake: the failed VM could not be deleted and may hold quota", "agent_id", agent.ID, "nexus_vm_id", vm.ID, "err", err)
		}
		return nil, image, w
	}
	// The state and secrets drives first, then the further drives in the
	// spec's order.
	drives := []domain.WakeDrive{{ID: spec.StateDrive}, {ID: spec.SecretsDrive, ReadOnly: spec.SecretsDriveReadOnly}}
	for _, d := range append(drives, spec.Drives...) {
		if d.ID == "" {
			continue
		}
		if err := node.AttachDrive(ctx, d.ID, vm.ID, d.ReadOnly); err != nil {
			if driveAttached(err) {
				return fail(&WakeError{Status: WakeDriveAttached, Err: fmt.Errorf("drive %s is attached to another VM: %w", d.ID, err)})
			}
			return fail(nexusWakeErr("attach drive "+d.ID, err))
		}
		attached = append(attached, d.ID)
	}
	if err := s.Store.SetAgentNexusVMID(ctx, agent.ID, vm.ID); err != nil {
		return fail(fmt.Errorf("register the new VM: %w", err))
	}
	registered = true
	if err := node.Start(ctx, vm.ID); err != nil {
		if b, ok := asHoldBlock(nexusRefusal(err, "start the new VM")); ok {
			return fail(holdWakeErr(b))
		}
		return fail(nexusWakeErr("start the new VM", err))
	}
	s.recordManagedImage(ctx, agent.ID, image)
	return &WakeResult{Status: WakeWaking, AgentID: agent.ID, NexusVMID: vm.ID, Recreated: true}, image, nil
}

// auditWake logs a wake. It never logs the environment.
func (s *Service) auditWake(agentID, actor string, req WakeRequest, image string, res *WakeResult, err error) {
	kv := []any{
		"actor", actor, "action", "agent.wake", "agent_id", agentID, "image", image,
		"reason", req.Reason, "channel", req.Channel, "message_id", req.MessageID, "requested_by", req.RequestedBy,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}
	if res != nil {
		kv = append(kv, "outcome", res.Status, "nexus_vm_id", res.NexusVMID, "recreated", res.Recreated)
		s.log().Info("audit", append(kv, resizeAudit(res.Resize)...)...)
		return
	}
	outcome := "error"
	var we *WakeError
	if errors.As(err, &we) {
		outcome = we.Status
		if we.HoldCheck != "" {
			kv = append(kv, "hold_check", we.HoldCheck, "hold_id", we.HoldID)
		}
	}
	s.log().Warn("audit", append(kv, "outcome", outcome, "error", scrubValues(err.Error(), nil))...)
}
