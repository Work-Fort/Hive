// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

// fakeNode behaves like one Nexus node for wakes.
type fakeNode struct {
	VMs     // drain calls are never made by a wake
	vms     map[string]*domain.VM
	images  []string
	calls   []string
	fail    map[string]error // by operation
	created []domain.CreateVMRequest
	// imageOpts are the options of each SetImage call.
	imageOpts []domain.SetImageOptions
	onCall    func(op string) // runs before each change
}

func (f *fakeNode) failed(op string) error {
	if f.onCall != nil {
		f.onCall(op)
	}
	f.calls = append(f.calls, op)
	for prefix, err := range f.fail {
		if strings.HasPrefix(op, prefix) {
			return err
		}
	}
	return nil
}

func (f *fakeNode) GetVM(_ context.Context, id string) (*domain.VM, error) {
	vm, ok := f.vms[id]
	if !ok {
		return nil, domain.ErrVMNotFound
	}
	c := *vm
	c.Env = maps.Clone(vm.Env)
	return &c, nil
}

func (f *fakeNode) Start(_ context.Context, id string) error {
	if err := f.failed("start " + id); err != nil {
		return err
	}
	f.vms[id].State, f.vms[id].ExitReason = domain.VMStateRunning, ""
	return nil
}

func (f *fakeNode) Stop(_ context.Context, id string, _ int) error {
	if err := f.failed("stop " + id); err != nil {
		return err
	}
	f.vms[id].State, f.vms[id].ExitReason = "stopped", "stopped"
	return nil
}

func (f *fakeNode) SetImage(_ context.Context, id, image string, opts domain.SetImageOptions) error {
	f.imageOpts = append(f.imageOpts, opts)
	if err := f.failed("image " + id + " " + image); err != nil {
		return err
	}
	f.vms[id].Image = image
	return nil
}

func (f *fakeNode) PatchEnv(_ context.Context, id string, set map[string]string, _ []string) error {
	keys := slices.Sorted(maps.Keys(set))
	if err := f.failed("env " + id + " " + strings.Join(keys, ",")); err != nil {
		return err
	}
	maps.Copy(f.vms[id].Env, set)
	return nil
}

func (f *fakeNode) ResizeVM(_ context.Context, id string, cores, memoryGiB int) error {
	if err := f.failed(fmt.Sprintf("resize %s %d %d", id, cores, memoryGiB)); err != nil {
		return err
	}
	f.vms[id].Cores, f.vms[id].MemoryGiB, f.vms[id].MemoryMiB = cores, memoryGiB, memoryGiB*1024
	return nil
}

func (f *fakeNode) HasImage(_ context.Context, _, ref string) (bool, error) {
	return slices.Contains(f.images, ref), nil
}

func (f *fakeNode) CreateVM(_ context.Context, req domain.CreateVMRequest) (*domain.VM, error) {
	if err := f.failed("create " + req.Name); err != nil {
		return nil, err
	}
	f.created = append(f.created, req)
	vm := &domain.VM{ID: "vm-new", NodeID: "node-1", Name: req.Name, State: "created", Image: req.Image,
		Env: maps.Clone(req.Env), Tags: req.Tags, StoppedTTLSec: req.StoppedTTLSec}
	f.vms[vm.ID] = vm
	return vm, nil
}

func (f *fakeNode) AttachDrive(_ context.Context, driveID, vmID string, readOnly bool) error {
	return f.failed(fmt.Sprintf("attach %s %s ro=%t", driveID, vmID, readOnly))
}

func (f *fakeNode) DetachDrive(_ context.Context, driveID, vmID string) error {
	return f.failed("detach " + driveID + " " + vmID)
}

func (f *fakeNode) DeleteVM(_ context.Context, id string) error {
	if err := f.failed("delete " + id); err != nil {
		return err
	}
	delete(f.vms, id)
	return nil
}

type wakeEnv struct {
	t     *testing.T
	store domain.Store
	node  *fakeNode
	svc   *Service
	logs  *bytes.Buffer
	nodes []string
}

// newWakeEnv has agent dev on VM vm1, which runs the ACP image while its
// profile wants the OpenAI runtime.
func newWakeEnv(t *testing.T) *wakeEnv {
	t.Helper()
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	if err := store.CreateTeam(ctx, &domain.Team{ID: "tm", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "dev", Name: "dev", TeamID: "tm", NexusVMID: "vm1"}); err != nil {
		t.Fatal(err)
	}
	e := &wakeEnv{t: t, store: store, logs: &bytes.Buffer{}}
	e.node = &fakeNode{
		vms: map[string]*domain.VM{"vm1": {ID: "vm1", NodeID: "node-1", State: domain.VMStateRunning, Image: acpImage,
			Env: map[string]string{AgentNameEnv: "dev", FlowHoldTargetEnv: "agent:dev"}}},
		images: []string{acpImage, openaiImage}, fail: map[string]error{},
	}
	images, err := NewImages(map[string]map[string]string{
		"adjutant-acp":    {"base": acpImage, "allot": acpAllotImage},
		"adjutant-openai": {"base": openaiImage, "allot": openaiAllotImage},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = New(Config{
		Store: store, VMs: e.node,
		Node: func(u string) (WakeVMs, error) {
			e.nodes = append(e.nodes, u)
			return e.node, nil
		},
		Resolve: func(context.Context, *domain.Agent) (*domain.ResolvedProfile, error) {
			return &domain.ResolvedProfile{Runtime: "adjutant-openai", ProfileRevision: 5}, nil
		},
		Images: images,
		Env:    map[string]map[string]string{"adjutant-openai": {"TOKEN": newSecret}},
		NewID:  func() string { return "rp_1" },
		Timing: DefaultTiming(),
		Logger: log.NewWithOptions(e.logs, log.Options{Level: log.DebugLevel}),
	})
	return e
}

func (e *wakeEnv) wake() (*WakeResult, error) {
	e.t.Helper()
	res, err := e.svc.Wake(context.Background(), "dev", "flow", WakeRequest{Reason: "mention", Channel: "hive", MessageID: "42", RequestedBy: "kaz"})
	// The lock is always released.
	if _, lerr := e.store.GetReplacementLock(context.Background(), "dev"); !errors.Is(lerr, domain.ErrNotFound) {
		e.t.Errorf("lock after wake: %v", lerr)
	}
	return res, err
}

func (e *wakeEnv) refused(err error, status string) *WakeError {
	e.t.Helper()
	var we *WakeError
	if !errors.As(err, &we) || we.Status != status {
		e.t.Fatalf("err = %v, want status %s", err, status)
	}
	return we
}

func (e *wakeEnv) calls(want ...string) {
	e.t.Helper()
	if !slices.Equal(e.node.calls, want) {
		e.t.Errorf("calls =\n%s\nwant\n%s", strings.Join(e.node.calls, "\n"), strings.Join(want, "\n"))
	}
}

func (e *wakeEnv) vmID() string {
	e.t.Helper()
	a, err := e.store.GetAgent(context.Background(), "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	return a.NexusVMID
}

func (e *wakeEnv) spec(change ...func(*domain.AgentWakeSpec)) *domain.AgentWakeSpec {
	e.t.Helper()
	w := &domain.AgentWakeSpec{
		AgentID: "dev", NodeURL: "https://node-1:8377", NodeID: "node-1", StateDrive: "dev-state", SecretsDrive: "dev-secrets",
		SecretsDriveReadOnly: true, Cores: 2, MemoryGiB: 4, Tags: []string{"agent"}, Env: map[string]string{"LOG_LEVEL": "info", "TOKEN": "spec-value"},
	}
	for _, c := range change {
		c(w)
	}
	if err := w.Normalize(); err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.PutAgentWakeSpec(context.Background(), w); err != nil {
		e.t.Fatal(err)
	}
	return w
}

func (e *wakeEnv) verified(image string) {
	e.t.Helper()
	if err := e.store.UpsertAgentVerifiedState(context.Background(), &domain.AgentVerifiedState{
		AgentID: "dev", VerifiedImage: image, LastManagedImage: image, VerifiedSource: domain.VerifiedSourceExternal,
	}); err != nil {
		e.t.Fatal(err)
	}
}

func TestWake_AlreadyRunning(t *testing.T) {
	e := newWakeEnv(t)
	res, err := e.wake()
	if err != nil || res.Status != WakeAlreadyRunning || res.NexusVMID != "vm1" || res.Recreated {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	e.calls()
	if !strings.Contains(e.logs.String(), "agent.wake") || !strings.Contains(e.logs.String(), "requested_by=kaz") {
		t.Errorf("no audit log: %s", e.logs)
	}
}

func TestWake_StartsStoppedVM(t *testing.T) {
	e := newWakeEnv(t)
	e.node.vms["vm1"].State, e.node.vms["vm1"].ExitReason = "stopped", "crashed"
	res, err := e.wake()
	if err != nil || res.Status != WakeWaking || res.NexusVMID != "vm1" || res.Recreated {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	// Held first, so Nexus does not restart it during the update.
	e.calls("stop vm1", "image vm1 "+openaiImage, "env vm1 TOKEN", "start vm1")
	if strings.Contains(e.logs.String(), newSecret) {
		t.Error("logs leak an env value")
	}
}

func TestWake_StoppedVMKeepsAnUnknownImage(t *testing.T) {
	e := newWakeEnv(t)
	vm := e.node.vms["vm1"]
	vm.State, vm.ExitReason, vm.Image = "stopped", "stopped", "localhost/custom:v1"
	res, err := e.wake()
	if err != nil || res.Status != WakeWaking {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	e.calls("env vm1 TOKEN", "start vm1")
}

func TestWake_Refusals(t *testing.T) {
	ctx := context.Background()
	t.Run("draining", func(t *testing.T) {
		e := newWakeEnv(t)
		e.node.vms["vm1"].Draining = true
		_, err := e.wake()
		e.refused(err, WakeLocked)
	})
	t.Run("switched off", func(t *testing.T) {
		e := newWakeEnv(t)
		a, _ := e.store.GetAgent(ctx, "dev")
		sw := a.Switch
		sw.Enabled, sw.Step = false, domain.SwitchOff
		if err := e.store.UpdateAgentSwitch(ctx, "dev", &sw); err != nil {
			t.Fatal(err)
		}
		_, err := e.wake()
		e.refused(err, WakeDisabled)
		e.calls()
	})
	t.Run("locked", func(t *testing.T) {
		e := newWakeEnv(t)
		if _, err := e.store.AcquireReplacementLock(ctx, "dev", "rollout", "", time.Minute); err != nil {
			t.Fatal(err)
		}
		_, err := e.svc.Wake(ctx, "dev", "flow", WakeRequest{})
		if we := e.refused(err, WakeLocked); !strings.Contains(we.Error(), "rollout") {
			t.Errorf("err = %v", we)
		}
		if l, err := e.store.GetReplacementLock(ctx, "dev"); err != nil || l.Holder != "rollout" {
			t.Errorf("someone else's lock was touched: %+v, %v", l, err)
		}
	})
	t.Run("another agent's VM", func(t *testing.T) {
		e := newWakeEnv(t)
		e.node.vms["vm1"].Env[AgentNameEnv] = "other"
		_, err := e.wake()
		e.refused(err, WakeNotWakeable)
	})
	t.Run("reaped without spec", func(t *testing.T) {
		e := newWakeEnv(t)
		delete(e.node.vms, "vm1")
		_, err := e.wake()
		if we := e.refused(err, WakeNotWakeable); !strings.Contains(we.Error(), "wake-spec") {
			t.Errorf("err = %v", we)
		}
	})
	t.Run("no Nexus", func(t *testing.T) {
		var svc *Service
		_, err := svc.Wake(ctx, "dev", "flow", WakeRequest{})
		var we *WakeError
		if !errors.As(err, &we) || we.Status != WakeNexusUnavailable {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("missing agent", func(t *testing.T) {
		e := newWakeEnv(t)
		_, err := e.svc.Wake(ctx, "nope", "flow", WakeRequest{})
		e.refused(err, WakeNotWakeable)
	})
}

func TestWake_RecreatesReapedVM(t *testing.T) {
	e := newWakeEnv(t)
	delete(e.node.vms, "vm1")
	e.spec()
	// Verified on the ACP image; the profile now wants the OpenAI variant.
	e.verified(acpImage)
	res, err := e.wake()
	if err != nil || res.Status != WakeWaking || res.NexusVMID != "vm-new" || !res.Recreated {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	e.calls("create dev", "attach dev-state vm-new ro=false", "attach dev-secrets vm-new ro=true", "start vm-new")
	if e.vmID() != "vm-new" {
		t.Errorf("nexus_vm_id = %q", e.vmID())
	}
	if len(e.nodes) == 0 || e.nodes[0] != "https://node-1:8377" {
		t.Errorf("node calls = %v", e.nodes)
	}
	req := e.node.created[0]
	want := map[string]string{"LOG_LEVEL": "info", "TOKEN": newSecret, AgentNameEnv: "dev", FlowHoldTargetEnv: "agent:dev"}
	if req.Image != openaiImage || req.Cores != 2 || req.MemoryGiB != 4 || req.StoppedTTLSec != 600 ||
		!slices.Equal(req.Tags, []string{"agent"}) || !maps.Equal(req.Env, want) {
		t.Errorf("create = %+v", req)
	}
	if vs, err := e.store.GetAgentVerifiedState(context.Background(), "dev"); err != nil || vs.LastManagedImage != openaiImage {
		t.Errorf("verified state = %+v, %v", vs, err)
	}
	for _, v := range []string{newSecret, "spec-value"} {
		if strings.Contains(e.logs.String(), v) {
			t.Errorf("logs leak %s", v)
		}
	}
}

func TestWake_RecreatesWithoutVMID(t *testing.T) {
	e := newWakeEnv(t)
	if err := e.store.SetAgentNexusVMID(context.Background(), "dev", ""); err != nil {
		t.Fatal(err)
	}
	e.spec()
	// No verified state and two OpenAI variants: the image is unknown.
	_, err := e.wake()
	e.refused(err, WakeNotWakeable)
	e.calls()

	// With one image for the runtime, it is that one.
	e.svc.Images = Images{"adjutant-openai": {"base": openaiImage}}
	res, err := e.wake()
	if err != nil || !res.Recreated || e.node.created[0].Image != openaiImage {
		t.Fatalf("wake = %+v, %v", res, err)
	}
}

// A spec without node_url (accepted for local mode) cannot be woken through
// Nexus: Hive does not know which node has the drives.
func TestWake_NexusSpecWithoutNodeURL(t *testing.T) {
	e := newWakeEnv(t)
	delete(e.node.vms, "vm1")
	e.spec(func(w *domain.AgentWakeSpec) { w.NodeURL = "" })
	e.verified(openaiImage)
	_, err := e.wake()
	if we := e.refused(err, WakeNotWakeable); !strings.Contains(we.Error(), "no node_url") {
		t.Errorf("error = %v", we)
	}
	e.calls()
}

func TestWake_RecreatedImageMustBeOnNode(t *testing.T) {
	e := newWakeEnv(t)
	delete(e.node.vms, "vm1")
	e.spec()
	e.verified(openaiImage)
	e.node.images = []string{acpImage}
	_, err := e.wake()
	e.refused(err, WakeNotWakeable)
	e.calls()
}

func TestWake_FailedRecreateLeavesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		op     string
		err    error
		status string
		calls  []string
	}{
		"drive attached": {"attach dev-secrets", &nexus.APIError{Op: "attach drive", Status: 409, Detail: "drive is attached to a VM"}, WakeDriveAttached,
			[]string{"create dev", "attach dev-state vm-new ro=false", "attach dev-secrets vm-new ro=true", "detach dev-state vm-new", "delete vm-new"}},
		"attach refused": {"attach dev-state", &nexus.APIError{Op: "attach drive", Status: 403, Detail: "not allowed"}, WakeNexusUnavailable,
			[]string{"create dev", "attach dev-state vm-new ro=false", "delete vm-new"}},
		"start fails": {"start", &nexus.APIError{Op: "start VM", Status: 500, Detail: "boom"}, WakeNexusUnavailable,
			[]string{"create dev", "attach dev-state vm-new ro=false", "attach dev-secrets vm-new ro=true", "start vm-new",
				"detach dev-state vm-new", "detach dev-secrets vm-new", "delete vm-new"}},
		"quota": {"create", &nexus.APIError{Op: "create VM", Status: 403, Detail: "cpu cores quota exceeded (9 > 8): forbidden"}, WakeCapacityExceeded,
			[]string{"create dev"}},
		"name taken": {"create", &nexus.APIError{Op: "create VM", Status: 409, Detail: "already exists"}, WakeNotWakeable,
			[]string{"create dev"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			delete(e.node.vms, "vm1")
			e.spec()
			e.verified(openaiImage)
			e.node.fail[tc.op] = tc.err
			_, err := e.wake()
			we := e.refused(err, tc.status)
			if tc.status == WakeCapacityExceeded && we.RetryAfterSec != DefaultRetryAfterSec {
				t.Errorf("retry after = %d", we.RetryAfterSec)
			}
			e.calls(tc.calls...)
			// The reaped VM's ID stays registered.
			if e.vmID() != "vm1" {
				t.Errorf("nexus_vm_id = %q", e.vmID())
			}
			if _, ok := e.node.vms["vm-new"]; ok {
				t.Error("the new VM was left behind")
			}
		})
	}
}

func withDrives(w *domain.AgentWakeSpec) {
	w.Drives = []domain.WakeDrive{{ID: "dev-workspace"}, {ID: "cache", ReadOnly: true}}
}

func TestWake_RecreateAttachesFurtherDrives(t *testing.T) {
	e := newWakeEnv(t)
	delete(e.node.vms, "vm1")
	e.spec(withDrives)
	e.verified(openaiImage)
	res, err := e.wake()
	if err != nil || res.Status != WakeWaking || !res.Recreated {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	e.calls("create dev", "attach dev-state vm-new ro=false", "attach dev-secrets vm-new ro=true",
		"attach dev-workspace vm-new ro=false", "attach cache vm-new ro=true", "start vm-new")
}

func TestWake_FailedFurtherDriveDetachesAll(t *testing.T) {
	attachAll := []string{"create dev", "attach dev-state vm-new ro=false", "attach dev-secrets vm-new ro=true",
		"attach dev-workspace vm-new ro=false", "attach cache vm-new ro=true"}
	detach := []string{"detach dev-state vm-new", "detach dev-secrets vm-new", "detach dev-workspace vm-new", "delete vm-new"}
	for name, tc := range map[string]struct {
		err    error
		status string
	}{
		"drive attached": {&nexus.APIError{Op: "attach drive", Status: 409, Detail: "drive is attached to a VM"}, WakeDriveAttached},
		"attach fails":   {&nexus.APIError{Op: "attach drive", Status: 500, Detail: "boom"}, WakeNexusUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			delete(e.node.vms, "vm1")
			e.spec(withDrives)
			e.verified(openaiImage)
			e.node.fail["attach cache"] = tc.err
			_, err := e.wake()
			we := e.refused(err, tc.status)
			if !strings.Contains(we.Error(), "cache") {
				t.Errorf("err = %v", we)
			}
			e.calls(append(slices.Clone(attachAll), detach...)...)
			if e.vmID() != "vm1" {
				t.Errorf("nexus_vm_id = %q", e.vmID())
			}
			if _, ok := e.node.vms["vm-new"]; ok {
				t.Error("the new VM was left behind")
			}
		})
	}
}

func TestNexusWakeErr(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status string
		retry  int
	}{
		{&nexus.APIError{Status: http.StatusForbidden, Detail: "Memory Quota Exceeded (9 GiB > 8 GiB)"}, WakeCapacityExceeded, 60},
		{&nexus.APIError{Status: http.StatusForbidden, Detail: "vm_scope does not allow peer forwarding"}, WakeNexusUnavailable, 0},
		{&nexus.APIError{Status: http.StatusTooManyRequests, RetryAfter: 12}, WakeCapacityExceeded, 12},
		{&nexus.APIError{Status: http.StatusServiceUnavailable}, WakeCapacityExceeded, 60},
		{&nexus.APIError{Status: http.StatusInternalServerError}, WakeNexusUnavailable, 0},
		{errors.New("connection refused"), WakeNexusUnavailable, 0},
	} {
		we := nexusWakeErr("op", tc.err)
		if we.Status != tc.status || we.RetryAfterSec != tc.retry {
			t.Errorf("%v = %s/%d, want %s/%d", tc.err, we.Status, we.RetryAfterSec, tc.status, tc.retry)
		}
	}
}

func TestWake_VMOnAnotherNode(t *testing.T) {
	e := newWakeEnv(t)
	e.spec()
	e.verified(openaiImage)
	// The spec's node does not have vm1, but the cluster does.
	other := &fakeNode{vms: map[string]*domain.VM{}, images: []string{openaiImage}, fail: map[string]error{}}
	e.svc.Node = func(string) (WakeVMs, error) { return other, nil }
	res, err := e.wake()
	if err != nil || res.Status != WakeAlreadyRunning || res.NexusVMID != "vm1" || res.Recreated {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	if len(other.calls) != 0 || len(other.created) != 0 {
		t.Errorf("spec node calls = %v", other.calls)
	}
}

func TestWake_FlowHoldTarget(t *testing.T) {
	t.Run("recreate ignores the spec's value", func(t *testing.T) {
		e := newWakeEnv(t)
		delete(e.node.vms, "vm1")
		e.spec(func(w *domain.AgentWakeSpec) { w.Env[FlowHoldTargetEnv] = "agent:other" })
		e.verified(acpImage)
		if _, err := e.wake(); err != nil {
			t.Fatal(err)
		}
		if got := e.node.created[0].Env[FlowHoldTargetEnv]; got != "agent:dev" {
			t.Errorf("%s = %q", FlowHoldTargetEnv, got)
		}
	})
	t.Run("stopped VM without it", func(t *testing.T) {
		e := newWakeEnv(t)
		vm := e.node.vms["vm1"]
		vm.State, vm.ExitReason = "stopped", "stopped"
		delete(vm.Env, FlowHoldTargetEnv)
		if _, err := e.wake(); err != nil {
			t.Fatal(err)
		}
		e.calls("image vm1 "+openaiImage, "env vm1 "+FlowHoldTargetEnv+",TOKEN", "start vm1")
		if got := vm.Env[FlowHoldTargetEnv]; got != "agent:dev" {
			t.Errorf("%s = %q", FlowHoldTargetEnv, got)
		}
	})
}

// Waking an existing stopped VM changes its image and environment and starts
// it, so the list's cached drain status of the VM is dropped, whether the
// wake goes through the cluster or the wake spec's node.
func TestWake_ExistingVMForgetsMountedCache(t *testing.T) {
	for name, withSpec := range map[string]bool{"cluster": false, "node": true} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			vm := e.node.vms["vm1"]
			if withSpec {
				e.spec()
				vm.Cores, vm.MemoryGiB = 2, 4 // the spec's size
			}
			vm.State, vm.ExitReason = "stopped", "crashed"
			// Store an entry with the fingerprint the VM has after the wake,
			// so only forgetting it, not a fingerprint change, removes it.
			after := *vm
			after.Image, after.Env = openaiImage, map[string]string{AgentNameEnv: "dev", FlowHoldTargetEnv: "agent:dev", "TOKEN": newSecret}
			c := &e.svc.mounted
			c.put("vm1", vmFingerprint(&after), &domain.DrainStatus{}, c.begin())
			res, err := e.wake()
			if err != nil || res.Status != WakeWaking || res.Recreated {
				t.Fatalf("wake = %+v, %v", res, err)
			}
			e.calls("stop vm1", "image vm1 "+openaiImage, "env vm1 TOKEN", "start vm1")
			c.mu.Lock()
			defer c.mu.Unlock()
			if _, ok := c.entries["vm1"]; ok {
				t.Error("the cached drain status of vm1 survived the wake")
			}
		})
	}
}

func withAllowRoot(w *domain.AgentWakeSpec) {
	w.AllowRoot, w.AllowRootReason = true, "adjutant starts as root"
}

func TestWake_RecreateSendsAllowRoot(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*domain.AgentWakeSpec)
		want   bool
	}{"set": {withAllowRoot, true}, "unset": {func(*domain.AgentWakeSpec) {}, false}} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			delete(e.node.vms, "vm1")
			e.spec(tc.change)
			e.verified(acpImage)
			if _, err := e.wake(); err != nil {
				t.Fatal(err)
			}
			req := e.node.created[0]
			if tc.want && (!req.AllowRoot || req.AllowRootReason != "adjutant starts as root") ||
				!tc.want && (req.AllowRoot || req.AllowRootReason != "") {
				t.Errorf("create = %+v", req)
			}
		})
	}
}

func TestWake_ExistingVMImageSendsAllowRoot(t *testing.T) {
	for name, tc := range map[string]struct {
		spec func(*wakeEnv)
		want domain.SetImageOptions
	}{
		"allow_root":      {func(e *wakeEnv) { e.spec(withAllowRoot) }, domain.SetImageOptions{AllowRoot: true, AllowRootReason: "adjutant starts as root"}},
		"spec without it": {func(e *wakeEnv) { e.spec() }, domain.SetImageOptions{}},
		"no spec":         {func(*wakeEnv) {}, domain.SetImageOptions{}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			e.node.vms["vm1"].State, e.node.vms["vm1"].ExitReason = "stopped", "crashed"
			tc.spec(e)
			if _, err := e.wake(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(e.node.imageOpts, []domain.SetImageOptions{tc.want}) {
				t.Errorf("image options = %+v, want %+v", e.node.imageOpts, tc.want)
			}
		})
	}
}
