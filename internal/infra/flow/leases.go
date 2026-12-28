// SPDX-License-Identifier: Apache-2.0
package flow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	flowv1 "github.com/Work-Fort/Proto/gen/go/workfort/flow/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

// LeaseClient reads the leases of worker attempts from Flow (workfort.flow.v1
// worker_lease.proto). It is a domain.WorkerLeaseVerifier and caches nothing.
// Hive's service identity needs Flow's explicit right to read leases.
type LeaseClient struct{ client }

// NewLeaseClient creates a LeaseClient. Certificates depend on its answers, so
// it works over mTLS only.
func NewLeaseClient(cfg HoldConfig) (*LeaseClient, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme != "https" || cfg.ClientCert == "" || cfg.ClientKey == "" {
		return nil, errors.New("worker leases need an https URL of Flow and a client certificate")
	}
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	return &LeaseClient{*c}, nil
}

// WorkerLease implements domain.WorkerLeaseVerifier. A field that is missing in
// Flow's answer stays zero, which domain.WorkerLease.Check refuses.
func (c *LeaseClient) WorkerLease(ctx context.Context, attemptID string) (domain.WorkerLease, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	raw, status, err := c.get(ctx, "/v1/worker-attempts/"+url.PathEscape(attemptID)+"/lease")
	if status == http.StatusNotFound {
		return domain.WorkerLease{}, fmt.Errorf("%w: worker attempt", domain.ErrNotFound)
	}
	if err != nil {
		return domain.WorkerLease{}, err
	}
	var l flowv1.WorkerAttemptLease
	if status != http.StatusOK || wire.Unmarshal(raw, &l) != nil {
		return domain.WorkerLease{}, errors.New("malformed answer: not a WorkerAttemptLease")
	}
	out := domain.WorkerLease{
		WorkerAttempt: domain.WorkerAttempt{
			AttemptID: l.GetAttemptId(), AgentID: l.GetAgentId(), LeaseGeneration: l.GetLeaseGeneration(), NodeID: l.GetNodeId(), DriveID: l.GetDriveId(),
		},
		Active: l.GetActive(),
	}
	if t := l.GetLeaseExpiresAt(); t.IsValid() {
		out.ExpiresAt = t.AsTime()
	}
	return out, nil
}
