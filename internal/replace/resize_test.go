// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

var errQuota = &nexus.APIError{Op: "resize VM", Status: 403, Detail: "quota exceeded: memory"}

// stoppedAt stops vm1 with the given size and an image and environment that
// need no change, so a wake only resizes and starts it.
func (e *wakeEnv) stoppedAt(cores, memoryGiB int) *domain.VM {
	e.t.Helper()
	vm := e.node.vms["vm1"]
	vm.State, vm.ExitReason, vm.Image = "stopped", "stopped", openaiImage
	vm.Env["TOKEN"] = newSecret
	vm.Cores, vm.MemoryGiB, vm.MemoryMiB = cores, memoryGiB, memoryGiB*1024
	return vm
}

func TestWake_ResizesStoppedVMToSpec(t *testing.T) {
	e := newWakeEnv(t)
	vm := e.stoppedAt(8, 16)
	e.spec() // 2 cores, 4 GiB
	res, err := e.wake()
	if err != nil || res.Status != WakeWaking || res.Recreated {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	e.calls("resize vm1 2 4", "start vm1")
	want := domain.VMResize{From: domain.VMSize{Cores: 8, MemoryGiB: 16}, To: domain.VMSize{Cores: 2, MemoryGiB: 4}}
	if res.Resize == nil || *res.Resize != want {
		t.Errorf("resize = %+v", res.Resize)
	}
	if vm.Cores != 2 || vm.MemoryGiB != 4 {
		t.Errorf("VM size = %d cores, %d GiB", vm.Cores, vm.MemoryGiB)
	}
	for _, kv := range []string{"action=agent.wake", "resize_from_cores=8", "resize_from_memory_gib=16", "resize_to_cores=2", "resize_to_memory_gib=4"} {
		if !strings.Contains(e.logs.String(), kv) {
			t.Errorf("audit log lacks %s:\n%s", kv, e.logs)
		}
	}
	if strings.Contains(e.logs.String(), "resize_failed") {
		t.Error("audit log has resize_failed")
	}
}

// rawSpec stores a wake spec without normalizing it, as an older Hive may
// have: the API now refuses a spec without cores or memory_gib.
func (e *wakeEnv) rawSpec(cores, memoryGiB int) {
	e.t.Helper()
	w := &domain.AgentWakeSpec{AgentID: "dev", NodeURL: "https://node-1:8377", NodeID: "node-1", Cores: cores, MemoryGiB: memoryGiB, Tags: []string{"agent"}}
	if err := e.store.PutAgentWakeSpec(context.Background(), w); err != nil {
		e.t.Fatal(err)
	}
}

func TestWake_NoResize(t *testing.T) {
	for name, tc := range map[string]struct {
		spec          bool
		cores, memory int // the spec's
	}{
		"no spec":        {},
		"spec sans size": {spec: true},
		"size matches":   {spec: true, cores: 2, memory: 4},
		"cores match":    {spec: true, cores: 2},
		"memory matches": {spec: true, memory: 4},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			e.stoppedAt(2, 4)
			if tc.spec {
				e.rawSpec(tc.cores, tc.memory)
			}
			res, err := e.wake()
			if err != nil || res.Status != WakeWaking || res.Resize != nil {
				t.Fatalf("wake = %+v, %v", res, err)
			}
			e.calls("start vm1")
		})
	}
}

// A field the spec leaves at 0 keeps the VM's value: 0 is "no limit" to Nexus.
func TestWake_ResizeKeepsUnsetField(t *testing.T) {
	t.Run("cores", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stoppedAt(8, 16)
		e.rawSpec(0, 4)
		if _, err := e.wake(); err != nil {
			t.Fatal(err)
		}
		e.calls("resize vm1 8 4", "start vm1")
	})
	t.Run("memory", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stoppedAt(8, 16)
		e.rawSpec(2, 0)
		if _, err := e.wake(); err != nil {
			t.Fatal(err)
		}
		e.calls("resize vm1 2 16", "start vm1")
	})
	t.Run("memory not in whole GiB", func(t *testing.T) {
		e := newWakeEnv(t)
		vm := e.stoppedAt(8, 0)
		vm.MemoryMiB, vm.MemoryGiB = 1536, 2
		e.rawSpec(2, 0)
		res, err := e.wake()
		if err != nil || res.Resize != nil {
			t.Fatalf("wake = %+v, %v", res, err)
		}
		// Sending memory_gib 2 would grow it: the VM keeps its size.
		e.calls("start vm1")
	})
}

func TestWake_ResizeRefusedStartsAtOldSize(t *testing.T) {
	for name, refusal := range map[string]error{
		"quota":   errQuota,
		"running": &nexus.APIError{Op: "resize VM", Status: 409, Detail: "VM is not stopped"},
		"policy":  &nexus.APIError{Op: "resize VM", Status: 403, Detail: "cores exceed the policy limit"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			vm := e.stoppedAt(8, 16)
			e.spec()
			e.node.fail["resize"] = refusal
			res, err := e.wake()
			if err != nil || res.Status != WakeWaking {
				t.Fatalf("wake = %+v, %v", res, err)
			}
			e.calls("resize vm1 2 4", "start vm1")
			if res.Resize == nil || res.Resize.Failed == "" || !strings.Contains(res.Resize.Failed, refusal.(*nexus.APIError).Detail) {
				t.Errorf("resize = %+v", res.Resize)
			}
			if vm.Cores != 8 || vm.MemoryGiB != 16 || vm.State != domain.VMStateRunning {
				t.Errorf("VM = %s, %d cores, %d GiB", vm.State, vm.Cores, vm.MemoryGiB)
			}
			for _, kv := range []string{"action=agent.wake", "resize_failed=", "Nexus refused"} {
				if !strings.Contains(e.logs.String(), kv) {
					t.Errorf("log lacks %s:\n%s", kv, e.logs)
				}
			}
		})
	}
}

// A VM that stopped by itself is held first, so Nexus does not restart it
// while it is resized.
func TestWake_ResizeHoldsSelfStoppedVM(t *testing.T) {
	e := newWakeEnv(t)
	vm := e.stoppedAt(8, 16)
	vm.ExitReason = "crashed"
	e.spec()
	if _, err := e.wake(); err != nil {
		t.Fatal(err)
	}
	e.calls("stop vm1", "resize vm1 2 4", "start vm1")
}

func TestWake_RunningVMIsNotResized(t *testing.T) {
	e := newWakeEnv(t)
	e.node.vms["vm1"].Cores = 8
	e.spec()
	res, err := e.wake()
	if err != nil || res.Status != WakeAlreadyRunning || res.Resize != nil {
		t.Fatalf("wake = %+v, %v", res, err)
	}
	e.calls()
}

func TestReplace_ResizesToWakeSpec(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.vm.Cores, e.vms.vm.MemoryGiB, e.vms.vm.MemoryMiB = 8, 16, 16*1024
		putSpec(t, e.store, 2, 4)
		e.request(domain.ReplacementSourceProfile)
		r := e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "image "+openaiImage, "env", "resize 2 4", "start")
		want := domain.VMResize{From: domain.VMSize{Cores: 8, MemoryGiB: 16}, To: domain.VMSize{Cores: 2, MemoryGiB: 4}}
		if r.Resize == nil || *r.Resize != want {
			t.Errorf("stored resize = %+v", r.Resize)
		}
		for _, kv := range []string{"action=agent.replacement.applied", "resize_from_cores=8", "resize_to_memory_gib=4"} {
			if !strings.Contains(e.logs.String(), kv) {
				t.Errorf("audit log lacks %s", kv)
			}
		}
	})
}

func TestReplace_ResizeRefusedStillApplies(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.vm.Cores, e.vms.vm.MemoryGiB, e.vms.vm.MemoryMiB = 8, 16, 16*1024
		putSpec(t, e.store, 2, 4)
		e.vms.fail["resize 2 4"] = errQuota
		e.request(domain.ReplacementSourceProfile)
		r := e.finished(domain.ReplacementApplied, "")
		// Refused once, never retried, and the VM starts at its old size.
		e.calls("drain", "stop", "image "+openaiImage, "env", "resize 2 4", "start")
		if r.Resize == nil || !strings.Contains(r.Resize.Failed, "quota exceeded") {
			t.Errorf("stored resize = %+v", r.Resize)
		}
		if e.vms.vm.Cores != 8 || e.vms.vm.MemoryGiB != 16 {
			t.Errorf("VM size = %d cores, %d GiB", e.vms.vm.Cores, e.vms.vm.MemoryGiB)
		}
		if !strings.Contains(e.logs.String(), "resize_failed=") {
			t.Error("audit log lacks resize_failed")
		}
	})
}

func TestReplace_NoResizeWhenSizeMatches(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.vm.Cores, e.vms.vm.MemoryGiB, e.vms.vm.MemoryMiB = 2, 4, 4096
		putSpec(t, e.store, 2, 4)
		e.request(domain.ReplacementSourceProfile)
		r := e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "image "+openaiImage, "env", "start")
		if r.Resize != nil {
			t.Errorf("stored resize = %+v", r.Resize)
		}
	})
}

func putSpec(t *testing.T, store Store, cores, memoryGiB int) {
	t.Helper()
	w := &domain.AgentWakeSpec{AgentID: "dev", NodeURL: "https://node-1:8377", NodeID: "node-1", Cores: cores, MemoryGiB: memoryGiB, Tags: []string{"agent"}}
	if err := w.Normalize(); err != nil {
		t.Fatal(err)
	}
	if err := store.PutAgentWakeSpec(context.Background(), w); err != nil {
		t.Fatal(err)
	}
}
