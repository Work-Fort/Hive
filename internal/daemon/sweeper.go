// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/metrics"
)

// SweeperService periodically clears expired agent leases and uncollected
// sign-in deliveries.
type SweeperService struct {
	store   domain.Store
	metrics *metrics.Metrics
}

// NewSweeperService constructs a SweeperService.
func NewSweeperService(store domain.Store) *SweeperService {
	return &SweeperService{store: store}
}

// SetMetrics records lease sweeps in m. Call it before Start.
func (s *SweeperService) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
}

// SweepOnce runs a single sweep pass. Returns the number of agents
// whose claim was cleared. Logs one line per released agent.
func (s *SweeperService) SweepOnce(ctx context.Context) (int, error) {
	released, err := s.store.SweepExpiredLeases(ctx, time.Now().UTC())
	s.metrics.LeaseSweep(len(released), err)
	if err != nil {
		return 0, err
	}
	for _, a := range released {
		log.Info("sweeper: released expired claim",
			"agent_id", a.ID,
			"agent_name", a.Name,
			"workflow_id", a.CurrentWorkflowID,
			"role", a.AssignedRole,
			"project", a.CurrentProject,
			"lease_expired_at", a.LeaseExpiresAt.Format(time.RFC3339),
		)
	}
	return len(released), nil
}

// SweepSignInDeliveries deletes sign-in deliveries the keeper did not
// collect within domain.SignInDeliveryTTL and returns how many it deleted.
// The encrypted data is never logged.
func (s *SweeperService) SweepSignInDeliveries(ctx context.Context) (int, error) {
	accounts, err := s.store.ListSignInDeliveryAccounts(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, account := range accounts {
		expired := false
		_, err := s.store.UpdateAccountSignIn(ctx, account, func(si *domain.AccountSignIn) error {
			if !si.ExpireDelivery(time.Now().UTC()) {
				return errNothingToSweep
			}
			expired = true
			return nil
		})
		if err != nil && !errors.Is(err, errNothingToSweep) && !errors.Is(err, domain.ErrNotFound) {
			return n, err
		}
		if expired {
			n++
			log.Info("sweeper: deleted uncollected sign-in delivery", "account", account)
		}
	}
	return n, nil
}

// errNothingToSweep aborts a sign-in update that has nothing to change.
var errNothingToSweep = errors.New("nothing to sweep")

// Start runs SweepOnce and SweepSignInDeliveries on `interval` until ctx is cancelled. Errors from
// individual sweeps are logged but do not stop the loop — the sweeper
// must survive transient DB issues. A sweep that the end of ctx interrupts is
// no failure.
func (s *SweeperService) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	// Run once immediately so a freshly-started daemon cleans stragglers.
	if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
		log.Warn("sweeper: initial sweep failed", "err", err)
	}
	if _, err := s.SweepSignInDeliveries(ctx); err != nil && ctx.Err() == nil {
		log.Warn("sweeper: initial sign-in sweep failed", "err", err)
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Debug("sweeper: shutting down")
			return
		case <-t.C:
			if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
				log.Warn("sweeper: sweep failed", "err", err)
			}
			if _, err := s.SweepSignInDeliveries(ctx); err != nil && ctx.Err() == nil {
				log.Warn("sweeper: sign-in sweep failed", "err", err)
			}
		}
	}
}
