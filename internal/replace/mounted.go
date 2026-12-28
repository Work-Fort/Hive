// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// mountedMaxAge is how long a cached drain status of a VM is served without a
// refresh. Older entries are still served once while a refresh runs in the
// background.
const mountedMaxAge = 5 * time.Minute

// mountedCache keeps, per VM, the drain status that the auto switch list read
// last, for what it says is mounted (AuthRefs and SecretRefs). Those change
// only when the VM restarts or its shares change, so an entry is kept while
// the VM's fingerprint (vmFingerprint) stays the same and Hive did not change
// the VM itself (forget). Only PreflightCredentials uses it: every check before
// a real profile change or rollout reads the status fresh.
type mountedCache struct {
	mu      sync.Mutex
	entries map[string]*mountedEntry
	// epoch counts the calls of forget; a read that started before one does
	// not store its result.
	epoch uint64
	// refreshes tracks the background refreshes (tests wait for them).
	refreshes sync.WaitGroup
}

type mountedEntry struct {
	fp         string
	st         *domain.DrainStatus
	at         time.Time
	refreshing bool
}

// Cache results of mountedCache.get.
const (
	cacheHit   = "hit"
	cacheMiss  = "miss"
	cacheStale = "stale"
)

func (c *mountedCache) init() {
	if c.entries == nil {
		c.entries = map[string]*mountedEntry{}
	}
}

// get returns the cached drain status of vm when its fingerprint matches, and
// whether it was a hit, a miss or stale. On a stale entry it starts refresh in
// the background once per VM. On a miss it returns nil: the caller reads the
// status and calls put.
func (c *mountedCache) get(vm *domain.VM, fp string, refresh func() *domain.DrainStatus) (*domain.DrainStatus, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	e := c.entries[vm.ID]
	if e == nil || e.fp != fp {
		return nil, cacheMiss
	}
	if time.Since(e.at) < mountedMaxAge {
		return e.st, cacheHit
	}
	if !e.refreshing {
		e.refreshing = true
		epoch := c.epoch
		c.refreshes.Go(func() {
			st := refresh()
			c.mu.Lock()
			defer c.mu.Unlock()
			if cur := c.entries[vm.ID]; cur == e {
				cur.refreshing = false
			}
			c.storeLocked(vm.ID, fp, st, epoch)
		})
	}
	return e.st, cacheStale
}

// begin returns the epoch to pass to put for a read that starts now.
func (c *mountedCache) begin() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch
}

// put stores st for VM vmID with fingerprint fp, unless st is nil or Hive
// changed a VM since the read started (epoch).
func (c *mountedCache) put(vmID, fp string, st *domain.DrainStatus, epoch uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	c.storeLocked(vmID, fp, st, epoch)
}

func (c *mountedCache) storeLocked(vmID, fp string, st *domain.DrainStatus, epoch uint64) {
	if st == nil || epoch != c.epoch {
		return
	}
	c.entries[vmID] = &mountedEntry{fp: fp, st: st, at: time.Now()}
}

// forget drops the entry of VM vmID, for a change Hive makes to the VM.
func (c *mountedCache) forget(vmID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	delete(c.entries, vmID)
}

// vmFingerprint sums the fields of vm that change when it restarts or is
// reconfigured: image, environment, shares, Nexus' restart count and why it
// last stopped. Nexus reports no start time or generation for a VM.
func vmFingerprint(vm *domain.VM) string {
	h := sha256.New()
	fmt.Fprintf(h, "image=%q\n", vm.Image)
	for _, k := range slices.Sorted(maps.Keys(vm.Env)) {
		fmt.Fprintf(h, "env=%q=%q\n", k, vm.Env[k])
	}
	shares := slices.Clone(vm.Shares)
	slices.Sort(shares)
	fmt.Fprintf(h, "shares=%t", vm.Shares != nil)
	for _, s := range shares {
		fmt.Fprintf(h, " %q", s)
	}
	fmt.Fprintf(h, "\nexit=%q\n", vm.ExitReason)
	if vm.Health != nil {
		fmt.Fprintf(h, "restarts=%d\n", vm.Health.Restarts)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// mut returns s.VMs for a call that changes a VM: it first drops the cached
// drain status of that VM.
func (s *Service) mut() VMs { return forgettingVMs{s.VMs, &s.mounted} }

// forgettingVMs drops a VM's cached drain status before and after each
// change, so a list that read the VM while the change ran keeps nothing.
type forgettingVMs struct {
	VMs
	c *mountedCache
}

func (v forgettingVMs) Drain(ctx context.Context, id string) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.Drain(ctx, id)
}

func (v forgettingVMs) CancelDrain(ctx context.Context, id string) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.CancelDrain(ctx, id)
}

func (v forgettingVMs) Stop(ctx context.Context, id string, graceSec int) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.Stop(ctx, id, graceSec)
}

func (v forgettingVMs) Start(ctx context.Context, id string) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.Start(ctx, id)
}

func (v forgettingVMs) ResizeVM(ctx context.Context, id string, cores, memoryGiB int) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.ResizeVM(ctx, id, cores, memoryGiB)
}

func (v forgettingVMs) SetImage(ctx context.Context, id, image string, opts domain.SetImageOptions) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.SetImage(ctx, id, image, opts)
}

func (v forgettingVMs) PatchEnv(ctx context.Context, id string, set map[string]string, unset []string) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.PatchEnv(ctx, id, set, unset)
}

func (v forgettingVMs) PatchShares(ctx context.Context, id string, add, remove []string) error {
	v.c.forget(id)
	defer v.c.forget(id)
	return v.VMs.PatchShares(ctx, id, add, remove)
}
