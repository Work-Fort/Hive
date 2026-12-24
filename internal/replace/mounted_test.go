// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// mountedEnv is an env with a switched-on agent whose profile needs
// claude-work, which is not mounted, and a count of drain status reads.
func mountedEnv(t *testing.T) (*env, *atomic.Int64) {
	e := newEnv(t)
	e.agent.Switch.Enabled = true
	e.withCredential(domain.AccountKindClaudeACP, "claude-work")
	e.vms.authRefs, e.vms.secretRefs = []string{}, []string{}
	var reads atomic.Int64
	e.vms.hook = func(op string) {
		if op == "status" {
			reads.Add(1)
		}
	}
	return e, &reads
}

// list runs the list's preflight and reports whether claude-work passed.
func (e *env) list() bool {
	e.t.Helper()
	errs := e.svc.PreflightCredentials(context.Background(), e.agent, []*domain.ResolvedProfile{e.prof})
	if errs[0] != nil && !errors.Is(errs[0], domain.ErrCredentialNotMounted) {
		e.t.Fatalf("err = %v", errs[0])
	}
	return errs[0] == nil
}

func (e *env) mount(refs ...string) {
	e.vms.mu.Lock()
	e.vms.authRefs = refs
	e.vms.mu.Unlock()
}

func (e *env) lastCache() string {
	e.t.Helper()
	lines := strings.Split(strings.TrimSpace(e.logs.String()), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if _, after, ok := strings.Cut(lines[i], "cache="); ok && strings.Contains(lines[i], "credential preflight") {
			return strings.Fields(after)[0]
		}
	}
	e.t.Fatal("no credential preflight line")
	return ""
}

func TestMountedCache_Hit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e, reads := mountedEnv(t)
		if e.list() {
			t.Fatal("first list passed")
		}
		if got := e.lastCache(); got != cacheMiss {
			t.Errorf("cache = %s, want miss", got)
		}
		e.mount("claude-work") // not seen: the VM did not change
		if e.list() {
			t.Error("second list read the status again")
		}
		if got := e.lastCache(); got != cacheHit {
			t.Errorf("cache = %s, want hit", got)
		}
		if n := reads.Load(); n != 1 {
			t.Errorf("status reads = %d, want 1", n)
		}
	})
}

func TestMountedCache_MissOnFingerprintChange(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(vm *nexus.VM){
		"shares":   func(vm *nexus.VM) { vm.Shares = []string{"auth/claude-work"} },
		"image":    func(vm *nexus.VM) { vm.Image = openaiImage },
		"env":      func(vm *nexus.VM) { vm.Env["NEW"] = "x" },
		"restarts": func(vm *nexus.VM) { vm.Health = &nexus.Health{Restarts: 1} },
		"exit":     func(vm *nexus.VM) { vm.ExitReason = "crashed" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e, reads := mountedEnv(t)
				e.list()
				e.mount("claude-work")
				e.vms.mu.Lock()
				change(&e.vms.vm)
				e.vms.mu.Unlock()
				if !e.list() {
					t.Error("list after the change used the cache")
				}
				if got := e.lastCache(); got != cacheMiss {
					t.Errorf("cache = %s, want miss", got)
				}
				if n := reads.Load(); n != 2 {
					t.Errorf("status reads = %d, want 2", n)
				}
			})
		})
	}
}

// Every change Hive makes to a VM drops its entry, even when the VM looks
// the same afterwards (a restart).
func TestMountedCache_ForgetOnHiveChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, call := range map[string]func(v VMs) error{
		"stop":         func(v VMs) error { return v.Stop(ctx, "vm1", 1) },
		"start":        func(v VMs) error { return v.Start(ctx, "vm1") },
		"drain":        func(v VMs) error { return v.Drain(ctx, "vm1") },
		"cancel drain": func(v VMs) error { return v.CancelDrain(ctx, "vm1") },
		"image":        func(v VMs) error { return v.SetImage(ctx, "vm1", acpImage, nexus.SetImageOptions{}) },
		"env":          func(v VMs) error { return v.PatchEnv(ctx, "vm1", nil, nil) },
		"shares":       func(v VMs) error { return v.PatchShares(ctx, "vm1", nil, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e, reads := mountedEnv(t)
				e.list()
				e.mount("claude-work")
				before := e.vms.vm
				_ = call(e.svc.mut()) // the result does not matter
				e.vms.mu.Lock()
				e.vms.vm = before
				e.vms.mu.Unlock()
				if !e.list() {
					t.Error("list after the change used the cache")
				}
				if n := reads.Load(); n != 2 {
					t.Errorf("status reads = %d, want 2", n)
				}
			})
		})
	}
}

// A read that started before Hive changed the VM does not store its result.
func TestMountedCache_PutAfterForget(t *testing.T) {
	t.Parallel()
	var c mountedCache
	vm := &nexus.VM{ID: "vm1"}
	fp := vmFingerprint(vm)
	epoch := c.begin()
	c.forget("vm1")
	c.put("vm1", fp, &nexus.DrainStatus{}, epoch)
	if _, res := c.get(vm, fp, nil); res != cacheMiss {
		t.Errorf("get = %s, want miss", res)
	}
}

func TestMountedCache_StaleWhileRefresh(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e, reads := mountedEnv(t)
		e.list()
		e.mount("claude-work")
		time.Sleep(mountedMaxAge)
		// Several calls at once: one serves stale, the refresh runs once.
		block := make(chan struct{})
		e.vms.hook = func(op string) {
			if op == "status" {
				reads.Add(1)
				<-block
			}
		}
		for range 3 {
			if e.list() {
				t.Error("stale list waited for the refresh")
			}
			if got := e.lastCache(); got != cacheStale {
				t.Errorf("cache = %s, want stale", got)
			}
		}
		synctest.Wait()
		if n := reads.Load(); n != 2 {
			t.Errorf("status reads = %d, want 2 (one refresh)", n)
		}
		close(block)
		e.svc.mounted.refreshes.Wait()
		if !e.list() {
			t.Error("list after the refresh did not see it")
		}
		if got := e.lastCache(); got != cacheHit {
			t.Errorf("cache = %s, want hit", got)
		}
		if n := reads.Load(); n != 2 {
			t.Errorf("status reads = %d, want 2", n)
		}
	})
}

// The check before a real profile change never uses the cache.
func TestMountedCache_FreshOutsideList(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e, reads := mountedEnv(t)
		e.list()
		e.mount("claude-work")
		if err := e.svc.PreflightCredential(context.Background(), e.agent, e.prof); err != nil {
			t.Errorf("PreflightCredential = %v, want a fresh read", err)
		}
		if n := reads.Load(); n != 2 {
			t.Errorf("status reads = %d, want 2", n)
		}
	})
}
