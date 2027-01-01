// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"errors"
	"testing"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/client"
)

// TestAuthzInvalidations runs the part of a service that lends devices: it
// follows the stream over mutual TLS and checks again after every event.
func TestAuthzInvalidations(t *testing.T) {
	h := newHarnessWithOpts(t, harnessOptions{EnableMTLS: true})
	team, err := h.Client.CreateTeam(ctx(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Client.CreateAgent(ctx(), "borrower", "borrower", team.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, r := range []client.PolicyRuleInput{
		{Team: "self", Principals: []string{"borrower"}, Capabilities: []string{"device:use", "authz:check"}},
		{Team: "*", Principals: []string{"nexus", "borrower"}, Capabilities: []string{"authz:check"}},
	} {
		if _, err := h.Client.CreatePolicyRule(ctx(), r); err != nil {
			t.Fatal(err)
		}
	}
	as := func(name string) *client.Client {
		cert, key := h.MintAgentCert(t, name)
		c, err := client.NewWithMTLS(h.MTLSURL, cert, key, h.CACertPath)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	lend := client.AuthzCheckRequest{Capability: "device:use", Principal: "borrower", OwnerLend: true,
		Resource: &client.AuthzResource{Type: "device", Kind: "android", Serial: "S1", Owner: "sub-kim"}}

	for name, c := range map[string]*client.Client{"agent": as("borrower"), "person": h.Client} {
		if _, err := c.WatchAuthzInvalidations(ctx(), nil); !errors.Is(err, client.ErrForbidden) {
			t.Errorf("%s watches: %v", name, err)
		}
		if _, err := c.CheckAuthz(ctx(), lend); !errors.Is(err, client.ErrForbidden) {
			t.Errorf("%s checks an owner-lend: %v", name, err)
		}
	}

	nexus := as("nexus")
	wait, cancel := context.WithTimeout(ctx(), 60*time.Second)
	defer cancel()
	stream, err := nexus.WatchAuthzInvalidations(wait, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close() //nolint:errcheck
	next := func(kind hivev1.AuthzInvalidationKind, agentID string) *hivev1.AuthzInvalidationEvent {
		t.Helper()
		e, err := stream.Next()
		if err != nil || e.GetKind() != kind || e.GetAgentId() != agentID {
			t.Fatalf("got %v, %v, want %v of %q", e, err, kind, agentID)
		}
		return e
	}
	check := func(allowed bool, reason string) {
		t.Helper()
		if d, err := nexus.CheckAuthz(ctx(), lend); err != nil || d.Allowed != allowed || d.Reason != reason {
			t.Errorf("check = %+v, %v, want %v, %s", d, err, allowed, reason)
		}
	}
	gap := next(hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_GAP, "")
	check(true, "owner_lend")

	// The same device, shared for one session only.
	for _, c := range []struct {
		grants client.SessionDeviceGrants
		want   client.AuthzDecision
	}{
		{client.SessionDeviceGrants{AgentIDs: []string{"borrower"}}, client.AuthzDecision{Allowed: true, Reason: "session_agent"}},
		{client.SessionDeviceGrants{TeamIDs: []string{team.ID}}, client.AuthzDecision{Allowed: true, Reason: "session_team"}},
		{client.SessionDeviceGrants{}, client.AuthzDecision{Reason: "not_granted"}},
	} {
		session := lend
		session.OwnerLend, session.SessionGrants = false, &c.grants
		if d, err := nexus.CheckAuthz(ctx(), session); err != nil || *d != c.want {
			t.Errorf("session grants %+v = %+v, %v, want %+v", c.grants, d, err, c.want)
		}
	}

	// On PostgreSQL another instance makes the change.
	other := h.Client
	if usingPostgres() {
		other = newHarnessWithOpts(t, harnessOptions{DBDSN: h.DBDSN}).Client
	}
	if _, err := other.SetAgentAccess(ctx(), "borrower", client.AgentAccessDisabled, "lost"); err != nil {
		t.Fatal(err)
	}
	e := next(hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_AGENT_ACCESS, "borrower")
	if e.GetEpoch() != gap.GetEpoch() || e.GetSeq() != gap.GetHighWaterSeq()+1 {
		t.Errorf("%v does not follow %v", e, gap)
	}
	check(false, "missing_capability")

	// The daemon stops with the stream open, and doesn't wait for it.
	start := time.Now()
	h.Close()
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("stopping took %v", d)
	}
	if e, err := stream.Next(); err == nil {
		t.Errorf("got %v from a stopped daemon", e)
	}
}
