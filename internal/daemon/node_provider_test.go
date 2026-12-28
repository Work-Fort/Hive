// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// These tests run enrollment and drive provisioning against the fakes of
// fake_node_test.go, which know only domain types.

func TestNodeProvider_CreateDrive(t *testing.T) {
	const path = "agents/agt-1/runtime"
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"created":         {},
		"name taken":      {&fakeRemoteError{status: 409, code: domain.RefusalNameTaken}, 409, "RESOURCE_NAME_TAKEN"},
		"limit":           {&fakeRemoteError{status: 422, code: domain.RefusalLimitExceeded}, 422, "LIMIT_EXCEEDED"},
		"other refusal":   {&fakeRemoteError{status: 404}, 503, "UNAVAILABLE"},
		"unknown outcome": {&fakeRemoteError{status: 502, unknown: true}, 409, "OUTCOME_UNKNOWN"},
		"no answer":       {errors.New("connection reset"), 409, "OUTCOME_UNKNOWN"},
	} {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				e, drives := newFakeDrivesEnv(t, store)
				e.agent("k-agent", "agt-1", nil)
				body := runtimeBody("k-rt", obj{}, "state")
				if drives.createErr = c.err; c.err != nil {
					e.refused(c.status, c.code, path, body)
					// The key stays usable for the same drive.
					drives.createErr = nil
				}
				e.ok(path, body)
				for _, d := range drives.created {
					if d.IdempotencyKey != "k-rt:drive:state" || d.Name != "agt-1-state" || d.Size != "10G" || d.MountPath != "/state" ||
						!slices.Equal(d.Tags, []string{domain.WakeSpecAgentTag}) {
						t.Errorf("asked for %+v", d)
					}
				}
				w, err := store.GetAgentWakeSpec(context.Background(), "agt-1")
				must(t, err)
				if w.StateDrive != "drv-agt-1-state" {
					t.Errorf("wake spec = %+v", w)
				}
			})
		})
	}
}

func TestNodeProvider_DeleteDrive(t *testing.T) {
	for name, c := range map[string]struct {
		err     error
		reason  string // why the drive was kept, "" when it is gone
		unknown bool
	}{
		"removed":       {},
		"in use":        {err: &fakeRemoteError{status: 409, code: domain.RefusalInUse}, reason: "IN_USE"},
		"changed":       {err: &fakeRemoteError{status: 409, code: domain.RefusalChanged}, reason: "CHANGED"},
		"denied":        {err: &fakeRemoteError{status: 422, code: domain.RefusalDenied}, reason: "NOT_AUTHORIZED"},
		"forbidden":     {err: &fakeRemoteError{status: 403}, reason: "NOT_AUTHORIZED"},
		"unauthorized":  {err: &fakeRemoteError{status: 401}, reason: "NOT_AUTHORIZED"},
		"no route":      {err: &fakeRemoteError{status: 404}, reason: "CLEANUP_UNSUPPORTED"},
		"no method":     {err: &fakeRemoteError{status: 405}, reason: "CLEANUP_UNSUPPORTED"},
		"other refusal": {err: &fakeRemoteError{status: 422}, reason: "OUTCOME_UNKNOWN"},
		"server error":  {err: &fakeRemoteError{status: 502, unknown: true}, unknown: true},
		"no answer":     {err: errors.New("connection reset"), unknown: true},
	} {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				const path = "agents/agt-1/conditional-delete"
				e, drives := newFakeDrivesEnv(t, store)
				e.agent("k-agent", "agt-1", nil)
				e.ok("agents/agt-1/runtime", runtimeBody("k-rt", obj{}, "state"))
				drives.deleteErr = c.err
				b := e.cleanAgent("k-clean", "agt-1", "k-agent")
				if c.unknown {
					e.refused(http.StatusConflict, "OUTCOME_UNKNOWN", path, b)
					drives.deleteErr = nil
				}
				kept, _ := e.ok(path, b)["retained"].([]any)
				switch {
				case c.reason == "" && len(kept) != 0:
					t.Errorf("retained = %v", kept)
				case c.reason != "" && (len(kept) != 1 || kept[0].(map[string]any)["reason"] != "RETENTION_REASON_"+c.reason):
					t.Errorf("retained = %v, want %s", kept, c.reason)
				}
				want := domain.DriveDeletion{IdempotencyKey: "k-clean:drive:state", DriveID: "drv-agt-1-state", ExpectedIdempotencyKey: "k-rt:drive:state", ExpectedRevision: 7}
				for _, d := range drives.deleted {
					if d != want {
						t.Errorf("asked to delete %+v, want %+v", d, want)
					}
				}
			})
		})
	}
}

// A replayed call sends a new token unless the node still works with the old
// one or has stopped.
func TestNodeProvider_EnrollmentStates(t *testing.T) {
	for state, c := range map[domain.DriveCredentialState]struct {
		tokens int
		status string
	}{
		domain.DriveCredentialNone:    {2, "PENDING"},
		domain.DriveCredentialPending: {1, "PENDING"},
		domain.DriveCredentialStopped: {1, "FAILED"},
		domain.DriveCredentialOther:   {2, "PENDING"},
	} {
		t.Run("state "+string(state), func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				e := newEnrollEnv(t, store, false)
				e.ready()
				e.enroll("k-enr")
				e.node.set(func(n *fakeNode) { n.status = state })
				out := e.enroll("k-enr")
				if out["status"] != "AGENT_ENROLLMENT_STATUS_"+c.status || len(e.node.tokens) != c.tokens {
					t.Errorf("enrollment = %v with %d tokens", out, len(e.node.tokens))
				}
			})
		})
	}
}

// Only a node that answers that it has no such credential counts as retired
// when it reports an error.
func TestNodeProvider_Retire(t *testing.T) {
	for name, c := range map[string]struct {
		err     error
		retired bool
	}{
		"retired":      {nil, true},
		"gone":         {&fakeRemoteError{status: http.StatusNotFound}, true},
		"refused":      {&fakeRemoteError{status: http.StatusForbidden}, false},
		"server error": {&fakeRemoteError{status: 502, unknown: true}, false},
		"no answer":    {errors.New("connection reset"), false},
	} {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				ctx := context.Background()
				e := newEnrollEnv(t, store, false)
				e.ready()
				e.enroll("k-enr")
				rec, err := store.GetAgentEnrollment(ctx, e.ids["enr-1"])
				must(t, err)
				e.node.set(func(n *fakeNode) { n.retireErr = c.err })
				e.svc.retire(ctx, rec)
				rec, err = store.GetAgentEnrollment(ctx, rec.ID)
				must(t, err)
				if rec.NodeRetired != c.retired {
					t.Errorf("retired = %v, want %v", rec.NodeRetired, c.retired)
				}
			})
		})
	}
}
