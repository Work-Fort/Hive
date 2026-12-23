// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// wakeableCase sets up the wake env of agent dev, whose VM Nexus reaped, so
// that a wake has to bring it back from its spec.
type wakeableCase struct {
	name  string
	setup func(e *wakeEnv)
	// blocker is what WakeBlocker says, "" when wakeable.
	blocker string
	// wake is the status the wake answers: WakeWaking or a refusal.
	wake string
}

func setSwitch(e *wakeEnv, enabled bool, step domain.SwitchStep) {
	e.t.Helper()
	ctx := context.Background()
	a, err := e.store.GetAgent(ctx, "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	sw := a.Switch
	sw.Enabled, sw.Step = enabled, step
	if err := e.store.UpdateAgentSwitch(ctx, "dev", &sw); err != nil {
		e.t.Fatal(err)
	}
}

func wakeableCases() []wakeableCase {
	return []wakeableCase{
		{name: "wakeable", setup: func(e *wakeEnv) { e.spec() }, wake: WakeWaking},
		{name: "switched off", blocker: WakeBlockerSwitchedOff, wake: WakeDisabled, setup: func(e *wakeEnv) {
			e.spec()
			setSwitch(e, false, domain.SwitchOff)
		}},
		{name: "being switched on", blocker: WakeBlockerSwitchedOff, wake: WakeLocked, setup: func(e *wakeEnv) {
			e.spec()
			setSwitch(e, true, domain.SwitchStarting)
		}},
		{name: "no wake spec", blocker: WakeBlockerNoWakeSpec, wake: WakeNotWakeable, setup: func(*wakeEnv) {}},
		{name: "no node_url", blocker: WakeBlockerNoNodeURL, wake: WakeNotWakeable, setup: func(e *wakeEnv) {
			e.spec(func(w *domain.AgentWakeSpec) { w.NodeURL = "" })
		}},
		{name: "no --nexus-url", blocker: WakeBlockerBackendUnconfigured, wake: WakeNexusUnavailable, setup: func(e *wakeEnv) {
			e.spec()
			e.svc.Node = nil
		}},
		{name: "flow runtime unconfigured", blocker: WakeBlockerBackendUnconfigured, wake: WakeRuntimeUnavailable, setup: func(e *wakeEnv) {
			e.spec()
			e.svc.Runtime = FlowRuntime{}
		}},
		{name: "bare login-folder parent", blocker: WakeBlockerSpecNotWakeable, wake: WakeNotWakeable, setup: func(e *wakeEnv) {
			e.spec(func(w *domain.AgentWakeSpec) { w.Shares = []string{"auth"} })
			e.svc.AuthShare = "auth"
		}},
	}
}

func TestWakeBlocker(t *testing.T) {
	for _, c := range wakeableCases() {
		t.Run(c.name, func(t *testing.T) {
			e := newWakeEnv(t)
			c.setup(e)
			if got := e.blocker(); got != c.blocker {
				t.Errorf("WakeBlocker = %q, want %q", got, c.blocker)
			}
		})
	}
}

// The helper and the wake agree: a wakeable agent wakes, and a blocked one
// is refused with the matching status.
func TestWakeBlocker_AgreesWithWake(t *testing.T) {
	for _, c := range wakeableCases() {
		t.Run(c.name, func(t *testing.T) {
			e := newWakeEnv(t)
			delete(e.node.vms, "vm1")
			e.verified(openaiImage)
			c.setup(e)
			blocker := e.blocker()
			res, err := e.wake()
			switch {
			case blocker == "" && (err != nil || res.Status != WakeWaking):
				t.Fatalf("wakeable, but wake = %+v, %v", res, err)
			case blocker != "":
				e.refused(err, c.wake)
			}
		})
	}
}

// With the nexus backend a spec without a state drive would bring back a VM
// without the agent's state: wake still recreates it, but the agent must not
// sleep on it.
func TestWakeBlocker_NexusNeedsStateDrive(t *testing.T) {
	e := newWakeEnv(t)
	e.spec(func(w *domain.AgentWakeSpec) { w.StateDrive = "" })
	if got := e.blocker(); got != WakeBlockerSpecNotWakeable {
		t.Errorf("WakeBlocker = %q", got)
	}
}

// Flow's local runtime needs neither node_url nor a state drive.
func TestWakeBlocker_FlowSpecWithoutNodeURL(t *testing.T) {
	e := flowEnv(t, &fakeFlow{code: 200})
	e.spec(func(w *domain.AgentWakeSpec) { w.NodeURL, w.StateDrive = "", "" })
	if got := e.blocker(); got != "" {
		t.Errorf("WakeBlocker = %q", got)
	}
}

// A nil Service is the nexus backend without --nexus-url.
func TestWakeBlocker_NilService(t *testing.T) {
	var svc *Service
	agent := &domain.Agent{ID: "dev", Switch: domain.AgentSwitch{Enabled: true, Step: domain.SwitchOn}}
	spec := &domain.AgentWakeSpec{AgentID: "dev", NodeURL: "https://node-1:8377", StateDrive: "dev-state"}
	if got := svc.WakeBlocker(agent, spec); got != WakeBlockerBackendUnconfigured {
		t.Errorf("WakeBlocker = %q", got)
	}
	if got := svc.WakeBlocker(agent, nil); got != WakeBlockerNoWakeSpec {
		t.Errorf("WakeBlocker without spec = %q", got)
	}
	spec.NodeURL = ""
	if got := svc.WakeBlocker(agent, spec); got != WakeBlockerNoNodeURL {
		t.Errorf("WakeBlocker without node_url = %q", got)
	}
}

func (e *wakeEnv) blocker() string {
	e.t.Helper()
	ctx := context.Background()
	a, err := e.store.GetAgent(ctx, "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	spec, err := e.store.GetAgentWakeSpec(ctx, "dev")
	if err != nil {
		spec = nil
	}
	return e.svc.WakeBlocker(a, spec)
}
