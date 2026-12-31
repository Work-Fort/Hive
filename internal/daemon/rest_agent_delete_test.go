// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

// vmNode is a Nexus node with VMs. Any call but GetVM and DeleteVM, such as one
// that detaches or stops, panics: a deletion needs no other.
type vmNode struct {
	replace.WakeVMs
	mu       sync.Mutex
	vms      map[string]string // VM ID -> agent it names
	err      error             // of every call
	delErr   error
	calls    int
	deleted  []string
	onDelete func()
}

func (n *vmNode) set(change func(*vmNode)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change(n)
}

func (n *vmNode) GetVM(_ context.Context, id string) (*domain.VM, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls++
	if n.err != nil {
		return nil, n.err
	}
	agent, ok := n.vms[id]
	if !ok {
		return nil, domain.ErrVMNotFound
	}
	return &domain.VM{ID: id, State: domain.VMStateRunning, Env: map[string]string{replace.AgentNameEnv: agent}}, nil
}

func (n *vmNode) DeleteVM(_ context.Context, id string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls++
	if err := errors.Join(n.err, n.delErr); err != nil {
		return err
	}
	if n.onDelete != nil {
		n.onDelete()
	}
	delete(n.vms, id)
	n.deleted = append(n.deleted, id)
	return nil
}

// deleteEnv is an enrollEnv whose Hive reaches the VMs of its node.
type deleteEnv struct {
	*enrollEnv
	vm    *vmNode
	svc   *replace.Service
	nodes []string // node URLs that Hive asked for
}

func newDeleteEnv(t *testing.T, e *enrollEnv) *deleteEnv {
	t.Helper()
	d := &deleteEnv{enrollEnv: e, vm: &vmNode{vms: map[string]string{"vm-1": "agt-1", "vm-other": "agt-other"}}}
	d.svc = replace.New(replace.Config{
		Store: e.store, VMs: d.vm, Timing: replace.DefaultTiming(), NewID: func() string { return NewID("rp") },
		Node: func(u string) (replace.WakeVMs, error) { d.nodes = append(d.nodes, u); return d.vm, nil },
	})
	e.srv = serveProvisioning(t, e.provEnv, func(c *ServerConfig) { c.Enrollment, c.Replacements = e.svc, d.svc })
	return d
}

// running gives agt-1 the VM vm-1 and a certificate, and returns its serial.
func (d *deleteEnv) running() string {
	d.t.Helper()
	cert := d.enrolled()
	must(d.t, d.store.SetAgentNexusVMID(context.Background(), "agt-1", "vm-1"))
	return cert["cert_serial"].(string)
}

func (d *deleteEnv) del(caller, query string, want int) string {
	d.t.Helper()
	status, out := d.call(caller, http.MethodDelete, "/v1/agents/agt-1"+query, nil)
	if status != want {
		d.t.Fatalf("delete%s as %s: HTTP %d %v, want %d", query, caller, status, out, want)
	}
	code, _ := out["code"].(string)
	return code
}

func (d *deleteEnv) wantGone(gone bool) {
	d.t.Helper()
	_, err := d.store.GetAgent(context.Background(), "agt-1")
	if errors.Is(err, domain.ErrNotFound) != gone || (err != nil && !gone) {
		d.t.Fatalf("agent: %v, want gone %v", err, gone)
	}
	_, err = d.store.GetAgentDeleteFence(context.Background(), "agt-1")
	if gone && !errors.Is(err, domain.ErrNotFound) {
		d.t.Fatalf("the fence is left: %v", err)
	}
}

func (d *deleteEnv) wantCalls(n int, deleted ...string) {
	d.t.Helper()
	d.vm.mu.Lock()
	defer d.vm.mu.Unlock()
	if (n >= 0 && d.vm.calls != n) || !slices.Equal(d.vm.deleted, deleted) {
		d.t.Fatalf("%d calls to Nexus, deleted %v; want %d, %v", d.vm.calls, d.vm.deleted, n, deleted)
	}
}

func (d *deleteEnv) enrollment() *domain.AgentEnrollment {
	d.t.Helper()
	e, err := d.store.GetAgentEnrollment(context.Background(), d.ids["enr-1"])
	must(d.t, err)
	return e
}

func (d *deleteEnv) wantCertRevoked(serial string) {
	d.t.Helper()
	d.ca.mu.Lock()
	defer d.ca.mu.Unlock()
	if !slices.Equal(d.ca.revoked, []string{serial}) {
		d.t.Fatalf("revoked %v, want %s", d.ca.revoked, serial)
	}
}

func forEachDeleteEnv(t *testing.T, fn func(t *testing.T, d *deleteEnv)) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) { fn(t, newDeleteEnv(t, newEnrollEnv(t, store, false))) })
}

func TestDeniedOrBusyDeleteNoSideEffects(t *testing.T) {
	forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
		ctx := context.Background()
		d.running()
		before := d.enrollment()
		untouched := func(what string) {
			t.Helper()
			d.wantGone(false)
			d.wantCalls(0)
			if _, err := d.store.GetAgentDeleteFence(ctx, "agt-1"); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("%s: fence: %v", what, err)
			}
			if after := d.enrollment(); *after != *before || len(d.ca.revoked) != 0 || d.node.retired != 0 {
				t.Fatalf("%s: enrollment %+v, revoked %v, retired %d", what, after, d.ca.revoked, d.node.retired)
			}
			must(t, d.store.MarkAgentUsed(ctx, "agt-1"))
		}

		d.del("service-flow", "", 403)
		d.del("agt-1", "", 403) // itself
		d.del("user:person-1", "?force=true", 403)
		untouched("denied")

		must(t, d.store.CreateTask(ctx, &domain.Task{ID: "tk-1", TeamID: "team-a", AgentID: "agt-1", Title: "t", Status: "pending"}))
		d.del("user:admin", "", 409)
		d.del("user:admin", "?force=true", 409)
		untouched("task")
		must(t, d.store.DeleteTask(ctx, "tk-1"))

		// A wake that runs holds the lock.
		_, err := d.store.AcquireReplacementLock(ctx, "agt-1", "hive:wake", "", time.Minute)
		must(t, err)
		d.del("user:admin", "", 409)
		untouched("wake")
		must(t, d.store.ReleaseReplacementLock(ctx, "agt-1", "hive:wake", false))

		r, err := d.store.CreateAgentReplacement(ctx, &domain.AgentReplacement{ID: "rp-1", AgentID: "agt-1", NexusVMID: "vm-1", State: domain.ReplacementPending})
		must(t, err)
		r.State = domain.ReplacementUpdating
		must(t, d.store.UpdateAgentReplacement(ctx, r))
		d.del("user:admin", "", 409)
		untouched("replacement")
		r.State = domain.ReplacementApplied
		must(t, d.store.UpdateAgentReplacement(ctx, r))

		a, err := d.store.GetAgent(ctx, "agt-1")
		must(t, err)
		sw := a.Switch
		sw.Enabled, sw.Step = false, domain.SwitchQueued
		must(t, d.store.UpdateAgentSwitch(ctx, a.ID, &sw))
		d.del("user:admin", "", 409)
		untouched("switch")
		sw.Enabled, sw.Step = true, domain.SwitchOn
		must(t, d.store.UpdateAgentSwitch(ctx, a.ID, &sw))

		// Who manages the team may delete it, only not by force.
		d.del("user:person-1", "", 204)
		d.wantGone(true)
	})
}

func TestLegacyDeleteWithoutNexus(t *testing.T) {
	forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
		d.vm.err = errors.New("no route to host")
		must(t, d.store.CreateAgent(context.Background(), &domain.Agent{ID: "agt-1", Name: "old", TeamID: "team-a"}))
		before, err := d.store.ReadAuthzInvalidations(context.Background(), 0, 100)
		must(t, err)
		d.del("user:admin", "", 204)
		d.wantGone(true)
		d.wantCalls(0)
		if after, err := d.store.ReadAuthzInvalidations(context.Background(), 0, 100); err != nil || len(after.Events) != len(before.Events)+1 {
			t.Errorf("invalidations = %+v, %v; before %+v", after, err, before)
		}
		d.del("user:admin", "", 404)
		// The ID is free again.
		must(t, d.store.CreateAgent(context.Background(), &domain.Agent{ID: "agt-1", Name: "new", TeamID: "team-a"}))
		// Hive without any Nexus deletes it as well.
		d.srv = serveProvisioning(t, d.provEnv)
		d.del("user:admin", "", 204)
		d.wantGone(true)
	})
}

func TestDeleteFencePreventsWakeAndRetarget(t *testing.T) {
	forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
		ctx := context.Background()
		serial := d.running()
		_, err := d.store.ClaimAgent(ctx, "dev", "p", "wf-1", time.Now().Add(-time.Minute))
		must(t, err)
		_, err = d.store.CreateAgentReplacement(ctx, &domain.AgentReplacement{ID: "rp-1", AgentID: "agt-1", NexusVMID: "vm-1", State: domain.ReplacementPending})
		must(t, err)
		// Nexus moves the VM now.
		d.vm.set(func(n *vmNode) { n.delErr = &fakeRemoteError{status: http.StatusConflict} })
		d.del("user:admin", "", 409)
		d.del("user:admin", "?force=true", 409) // it is reachable
		d.wantGone(false)
		d.wantCertRevoked(serial)
		fence, err := d.store.GetAgentDeleteFence(ctx, "agt-1")
		must(t, err)
		if fence.NexusVMID != "vm-1" || fence.NodeURL != d.nodeURL || !slices.Equal(fence.EnrollmentIDs, []string{d.ids["enr-1"]}) ||
			!slices.Equal(fence.DriveIDs, []string{d.ids["drv-sec"]}) || fence.RequestedBy == "" || fence.CreatedAt.IsZero() {
			t.Errorf("fence = %+v", fence)
		}

		// Nothing starts the VM.
		var we *replace.WakeError
		if _, err := d.svc.Wake(ctx, "agt-1", "t", replace.WakeRequest{}); !errors.As(err, &we) || we.Status != replace.WakeLocked {
			t.Errorf("wake = %v", err)
		}
		fenced := func(what string, err error) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), domain.AgentFencedMessage) {
				t.Errorf("%s = %v", what, err)
			}
		}
		_, err = d.store.CreateAgentReplacement(ctx, &domain.AgentReplacement{ID: "rp-2", AgentID: "agt-1", NexusVMID: "vm-1", State: domain.ReplacementPending})
		fenced("replace", err)
		if open, err := d.store.ListOpenReplacements(ctx); err != nil || len(open) != 0 {
			t.Errorf("open replacements = %v, %v", open, err)
		}
		a, err := d.store.GetAgent(ctx, "agt-1")
		must(t, err)
		sw := a.Switch
		sw.Enabled, sw.Step = false, domain.SwitchQueued
		fenced("switch", d.store.UpdateAgentSwitch(ctx, a.ID, &sw))
		fenced("new VM", d.store.SetAgentNexusVMID(ctx, "agt-1", "vm-other"))
		if status, out := d.call("user:admin", http.MethodPut, "/v1/agents/agt-1", obj{"name": "x", "team_id": "team-a", "nexus_vm_id": "vm-other"}); status != 409 {
			t.Errorf("update: HTTP %d %v", status, out)
		}
		if _, err := d.store.ClaimAgent(ctx, "dev", "p", "wf-2", time.Now().Add(time.Minute)); !errors.Is(err, domain.ErrPoolExhausted) {
			t.Errorf("claim = %v", err)
		}
		// The sweep of the other agents' leases still works.
		if _, err := d.store.SweepExpiredLeases(ctx, time.Now()); err != nil {
			t.Errorf("sweep = %v", err)
		}

		// A retry keeps its targets, whatever the records say now.
		must(t, d.store.SetAgentNexusVMID(ctx, "agt-1", ""))
		spec, err := d.store.GetAgentWakeSpec(ctx, "agt-1")
		must(t, err)
		spec.NodeURL = "http://elsewhere.test"
		must(t, d.store.PutAgentWakeSpec(ctx, spec))
		d.nodes = nil
		d.vm.set(func(n *vmNode) { n.delErr = nil })
		d.del("user:admin", "", 204)
		d.wantGone(true)
		d.wantCalls(-1, "vm-1")
		if !slices.Equal(d.nodes, []string{d.nodeURL}) || d.vm.vms["vm-other"] == "" {
			t.Errorf("nodes = %v, VMs %v", d.nodes, d.vm.vms)
		}
	})
}

func TestDeleteRetriesRetirementAfterVMGone(t *testing.T) {
	forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
		serial := d.running()
		d.vm.onDelete = func() {
			d.node.set(func(n *fakeNode) {
				if n.retired != 0 {
					t.Error("the credential was retired before the VM was gone")
				}
			})
		}
		d.node.set(func(n *fakeNode) { n.off = true })
		if code := d.del("user:admin", "", 502); code != codeNexusUnreachable {
			t.Errorf("code = %q", code)
		}
		d.wantCalls(2, "vm-1")
		d.wantCertRevoked(serial)
		d.wantGone(false)

		// The VM is gone; its credential is still known.
		d.node.set(func(n *fakeNode) { n.off, n.retireErr = false, &fakeRemoteError{status: http.StatusForbidden} })
		if code := d.del("user:admin", "", 502); code != "" {
			t.Errorf("code of a refusal = %q", code)
		}
		d.node.set(func(n *fakeNode) { n.retireErr = &fakeRemoteError{status: http.StatusNotFound} })
		d.del("user:admin", "", 204)
		d.wantGone(true)
		d.wantCalls(-1, "vm-1")
		want := domain.DriveRetirement{IdempotencyKey: "retire:" + d.ids["enr-1"], DriveID: d.ids["drv-sec"], EnrollmentID: d.ids["enr-1"]}
		if last := d.node.retires[len(d.node.retires)-1]; last != want {
			t.Errorf("retired %+v, want %+v", last, want)
		}
		if !d.enrollment().NodeRetired {
			t.Error("the retirement was not recorded")
		}
	})
}

func TestDeleteAgentNeverDeletesSharedDrives(t *testing.T) {
	forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
		ctx := context.Background()
		d.running()
		spec, err := d.store.GetAgentWakeSpec(ctx, "agt-1")
		must(t, err)
		spec.StateDrive, spec.Drives, spec.Shares = "agt-1-state", []domain.WakeDrive{{ID: "agt-1-workspace"}, {ID: "cache", ReadOnly: true}}, []string{"tools"}
		must(t, d.store.PutAgentWakeSpec(ctx, spec))
		drives := d.nexus.created()
		if len(drives) == 0 {
			t.Fatal("no drive")
		}
		// A detach or drive deletion through vmNode panics.
		d.del("user:admin", "", 204)
		d.wantGone(true)
		d.wantCalls(2, "vm-1")
		if left := d.nexus.created(); len(d.nexus.removed()) != 0 || !maps.Equal(left, drives) {
			t.Errorf("drives %v, deleted %v, want %v", left, d.nexus.removed(), drives)
		}
	})
}

func TestDeleteDefunctAgentWithoutVMAndForceOnUnreachableNexus(t *testing.T) {
	t.Run("without VM", func(t *testing.T) {
		forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
			serial := d.enrolled()["cert_serial"].(string)
			d.vm.err = errors.New("no route to host")
			d.node.set(func(n *fakeNode) { n.off = true })
			d.del("user:admin", "", 204)
			d.wantGone(true)
			d.wantCalls(0)
			d.wantCertRevoked(serial)
		})
	})
	for name, down := range map[string]error{"no answer": errors.New("no route to host"), "gateway": &fakeRemoteError{status: http.StatusBadGateway}} {
		t.Run(name, func(t *testing.T) {
			forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
				serial := d.running()
				d.vm.set(func(n *vmNode) { n.err = down })
				d.node.set(func(n *fakeNode) { n.off = true })
				if code := d.del("user:admin", "", 502); code != codeNexusUnreachable {
					t.Errorf("code = %q", code)
				}
				d.wantGone(false)
				d.wantCertRevoked(serial)
				if s := d.enrollment().Status; s != domain.EnrollmentRevoking {
					t.Errorf("enrollment is %s", s)
				}
				if code := d.del("user:admin", "?force=false", 502); code != codeNexusUnreachable {
					t.Errorf("code = %q", code)
				}
				d.del("user:person-1", "?force=true", 403)
				d.wantGone(false)
				d.del("user:admin", "?force=true", 204)
				d.wantGone(true)
				d.wantCalls(-1)
			})
		})
	}
	// Hive must not delete another agent's VM; force only removes the record.
	t.Run("another agent's VM", func(t *testing.T) {
		forEachDeleteEnv(t, func(t *testing.T, d *deleteEnv) {
			d.running()
			must(t, d.store.SetAgentNexusVMID(context.Background(), "agt-1", "vm-other"))
			d.del("user:admin", "", 409)
			d.wantGone(false)
			d.del("user:admin", "?force=true", 204)
			d.wantGone(true)
			d.wantCalls(-1)
			if d.node.retired != 1 {
				t.Errorf("the credential was retired %d times", d.node.retired)
			}
		})
	})
}

func TestEmbeddedDeleteAndEphemeralWorkerIsolation(t *testing.T) {
	// An embedded fort has no Nexus: Flow runs the agents with local keys.
	t.Run("embedded", func(t *testing.T) {
		forEachTestStore(t, func(t *testing.T, store domain.Store) {
			keys := memoryKeys{}
			svc := NewEnrollmentService(store, EnrollmentOptions{Local: keys})
			e := newProvEnv(t, store, func(c *ServerConfig) {
				c.Enrollment, c.LocalWorkers = svc, &domain.LocalMode{WorkerTeamID: "team-a"}
				c.Wake = replace.New(replace.Config{Store: store, Runtime: replace.FlowRuntime{}, Timing: replace.DefaultTiming()})
			})
			for _, id := range []string{"agt-1", "agt-2"} {
				e.agent("k-"+id, id, nil)
				e.ok("agents/"+id+"/enrollment", obj{"idempotency_key": "e-" + id, "agent_id": id})
			}
			gone, kept := keys["agt-1"], keys["agt-2"]
			if status, out := e.call("user:admin", http.MethodDelete, "/v1/agents/agt-1", nil); status != 204 {
				t.Fatalf("delete: HTTP %d %v", status, out)
			}
			validator := hiveauth.NewAPIKeyValidator(store)
			if _, err := validator.Validate(context.Background(), gone); err == nil || keys["agt-1"] != "" {
				t.Errorf("the key of the deleted agent works: %v", err)
			}
			if _, err := validator.Validate(context.Background(), kept); err != nil || keys["agt-2"] != kept {
				t.Errorf("the key of the other agent: %v", err)
			}
		})
	})
	// The attempts of ephemeral workers have their own VMs and credentials.
	t.Run("workers", func(t *testing.T) {
		forEachTestStore(t, func(t *testing.T, store domain.Store) {
			w := newWorkerEnv(t, store, false)
			d := newDeleteEnv(t, w.enrollEnv)
			d.vm.vms["vm-worker"] = "example-dev"
			w.ready()
			w.enroll("k-enr")
			w.signed("att-a")
			must(t, store.SetAgentNexusVMID(context.Background(), "agt-1", "vm-1"))
			d.del("user:admin", "", 204)
			d.wantGone(true)
			d.wantCalls(2, "vm-1")
			w.want("att-a", "ENROLLED")
			w.wantRevoked()
			if len(w.node.retires) != 1 || w.node.retires[0].EnrollmentID != w.ids["enr-1"] || d.vm.vms["vm-worker"] == "" {
				t.Errorf("retired %+v, VMs %v", w.node.retires, d.vm.vms)
			}
			w.signed("att-b") // the pool goes on
		})
	})
}
