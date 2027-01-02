// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

// SnapshotSource is the subset of domain.PolicyStore needed by DBProvider.
type SnapshotSource interface {
	GetPolicySnapshot(ctx context.Context) (*domain.PolicySnapshot, error)
	GetPolicyRevision(ctx context.Context) (int64, error)
}

// DBProvider serves the DB-backed policy from an in-memory atomic snapshot
// (zero DB round-trips per authorization check). It is refreshed
// synchronously after REST writes, on SIGHUP, and by a background revision
// watcher so offline CLI writes and other instances converge automatically.
type DBProvider struct {
	src      SnapshotSource
	current  atomic.Pointer[Policy]
	snap     atomic.Pointer[domain.PolicySnapshot]
	mu       sync.Mutex
	interval time.Duration
	stopCh   chan struct{}
	doneCh   chan struct{}
	closed   atomic.Bool
}

// DefaultDBPollInterval is how often the revision watcher checks for changes.
const DefaultDBPollInterval = 5 * time.Second

// NewDBProvider loads the policy snapshot from src immediately (failing on
// error) and, when interval > 0, starts a background revision watcher that
// stops when ctx is cancelled or Close is called.
func NewDBProvider(ctx context.Context, src SnapshotSource, interval time.Duration) (*DBProvider, error) {
	d := &DBProvider{
		src:      src,
		interval: interval,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	if err := d.Refresh(ctx); err != nil {
		return nil, err
	}
	if interval > 0 {
		go d.watchLoop(ctx)
	} else {
		close(d.doneCh)
	}
	return d, nil
}

// Current returns the active policy.
func (d *DBProvider) Current() *Policy {
	if d == nil {
		return nil
	}
	return d.current.Load()
}

// Snapshot returns the DB snapshot backing the active policy.
func (d *DBProvider) Snapshot() *domain.PolicySnapshot {
	if d == nil {
		return nil
	}
	return d.snap.Load()
}

// Revision returns the revision of the active snapshot.
func (d *DBProvider) Revision() int64 {
	if s := d.Snapshot(); s != nil {
		return s.Revision
	}
	return 0
}

// Refresh reloads the full snapshot from the database and swaps it in. On
// error the previous policy stays active.
//
// The read and swap are serialized so concurrent refreshes (REST writes and
// the watcher) can never install an older snapshot over a newer read.
func (d *DBProvider) Refresh(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.src.GetPolicySnapshot(ctx)
	if err != nil {
		return fmt.Errorf("load policy snapshot: %w", err)
	}
	d.current.Store(FromSnapshot(snap))
	d.snap.Store(snap)
	return nil
}

// Sync refreshes if the policy in the database has another revision.
func (d *DBProvider) Sync(ctx context.Context) error {
	rev, err := d.src.GetPolicyRevision(ctx)
	if err != nil {
		return fmt.Errorf("read policy revision: %w", err)
	}
	if rev == d.Revision() {
		return nil
	}
	return d.Refresh(ctx)
}

func (d *DBProvider) watchLoop(ctx context.Context) {
	defer close(d.doneCh)
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.stopCh:
			return
		case <-t.C:
			rev, err := d.src.GetPolicyRevision(ctx)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("policy revision check failed", "err", err)
				}
				continue
			}
			if rev == d.Revision() {
				continue
			}
			if err := d.Refresh(ctx); err != nil {
				if ctx.Err() == nil {
					log.Warn("policy refresh failed; keeping previous policy", "err", err)
				}
				continue
			}
			log.Info("policy reloaded from database", "revision", d.Revision())
		}
	}
}

// Close stops the background revision watcher.
func (d *DBProvider) Close() {
	if d == nil {
		return
	}
	if d.closed.CompareAndSwap(false, true) {
		close(d.stopCh)
		<-d.doneCh
	}
}

// FromSnapshot converts a DB snapshot into an evaluable Policy.
func FromSnapshot(snap *domain.PolicySnapshot) *Policy {
	p := &Policy{Groups: make(map[string][]string)}
	if snap == nil {
		return p
	}
	for _, g := range snap.Groups {
		p.Groups[g.Name] = append([]string{}, g.Members...)
	}
	for _, r := range snap.Rules {
		p.Hive = append(p.Hive, Rule{
			Team:         r.Team,
			Principals:   append([]string{}, r.Principals...),
			Capabilities: append([]string{}, r.Capabilities...),
		})
	}
	return p
}
