// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// The fakes in this file stand in for a compute node behind NodeCredentials
// and NexusDrives. They use no Nexus types on purpose: the enrollment and
// drive logic must work with any provider.

// fakeRemoteError is a domain.RemoteAPIError.
type fakeRemoteError struct {
	status  int
	code    domain.RefusalCode
	unknown bool
}

func (e *fakeRemoteError) Error() string   { return fmt.Sprintf("node: HTTP %d %s", e.status, e.code) }
func (e *fakeRemoteError) HTTPStatus() int { return e.status }
func (e *fakeRemoteError) Refusal() (domain.RefusalCode, bool) {
	return e.code, !e.unknown
}
func (e *fakeRemoteError) Answer() domain.RemoteAnswer { return domain.RemoteAnswer{Status: e.status} }

// fakeNode is the credential API of a verified node.
type fakeNode struct {
	mu        sync.Mutex
	off       bool
	shared    bool
	refuse    bool
	retireErr error
	status    domain.DriveCredentialState
	tokens    []string
	requests  []domain.DriveEnrollment
	retired   int
	retires   []domain.DriveRetirement
}

func (n *fakeNode) set(change func(*fakeNode)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change(n)
}

func (n *fakeNode) token() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.tokens) == 0 {
		return ""
	}
	return n.tokens[len(n.tokens)-1]
}

func (n *fakeNode) lock() (func(), error) {
	n.mu.Lock()
	if n.off {
		n.mu.Unlock()
		return func() {}, errors.New("no route to host")
	}
	return n.mu.Unlock, nil
}

func (n *fakeNode) CSRIssuer(context.Context) (domain.NodeCSRIssuer, error) {
	unlock, err := n.lock()
	defer unlock()
	if n.shared {
		return domain.NodeCSRIssuer{UnavailableReason: "shared_certificate"}, err
	}
	return domain.NodeCSRIssuer{Available: true, NodeID: "node-1"}, err
}

func (n *fakeNode) EnrollDriveCredential(_ context.Context, req domain.DriveEnrollment) error {
	unlock, err := n.lock()
	defer unlock()
	if err != nil {
		return err
	}
	if n.refuse {
		return &fakeRemoteError{status: http.StatusForbidden}
	}
	n.tokens, n.requests, n.status = append(n.tokens, req.Token), append(n.requests, req), domain.DriveCredentialPending
	return nil
}

func (n *fakeNode) DriveCredentialStatus(context.Context, string, string) (domain.DriveCredentialState, error) {
	unlock, err := n.lock()
	defer unlock()
	if err != nil {
		return domain.DriveCredentialNone, err
	}
	return n.status, nil
}

func (n *fakeNode) RetireDriveCredential(_ context.Context, r domain.DriveRetirement) error {
	unlock, err := n.lock()
	defer unlock()
	if err != nil {
		return err
	}
	n.retired++
	n.retires = append(n.retires, r)
	return n.retireErr
}

// fakeDrives is the keyed drive API of a node.
type fakeDrives struct {
	createErr, deleteErr error
	created              []domain.NewDrive
	deleted              []domain.DriveDeletion
}

func (d *fakeDrives) CreateDrive(_ context.Context, n domain.NewDrive) (domain.CreatedDrive, error) {
	d.created = append(d.created, n)
	if d.createErr != nil {
		return domain.CreatedDrive{}, d.createErr
	}
	return domain.CreatedDrive{ID: "drv-" + n.Name, Revision: 7}, nil
}

func (d *fakeDrives) ConditionalDeleteDrive(_ context.Context, r domain.DriveDeletion) error {
	d.deleted = append(d.deleted, r)
	return d.deleteErr
}

func newFakeDrivesEnv(t *testing.T, store domain.Store) (*provEnv, *fakeDrives) {
	t.Helper()
	d := &fakeDrives{}
	e := newProvEnv(t, store, func(c *ServerConfig) {
		c.Drives = func(string) (NexusDrives, error) { return d, nil }
	})
	return e, d
}
