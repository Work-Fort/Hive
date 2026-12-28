// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// cluster is a Nexus with several VMs.
type cluster map[string]*fakeVMs

func (c cluster) at(id string) *fakeVMs {
	if vm := c[id]; vm != nil {
		return vm
	}
	return &fakeVMs{gone: true}
}
func (c cluster) GetVM(ctx context.Context, id string) (*domain.VM, error) {
	return c.at(id).GetVM(ctx, id)
}
func (c cluster) Drain(ctx context.Context, id string) error { return c.at(id).Drain(ctx, id) }
func (c cluster) CancelDrain(ctx context.Context, id string) error {
	return c.at(id).CancelDrain(ctx, id)
}
func (c cluster) DrainStatus(ctx context.Context, id string) (*domain.DrainStatus, error) {
	return c.at(id).DrainStatus(ctx, id)
}
func (c cluster) Stop(ctx context.Context, id string, g int) error { return c.at(id).Stop(ctx, id, g) }
func (c cluster) Start(ctx context.Context, id string) error       { return c.at(id).Start(ctx, id) }
func (c cluster) SetImage(ctx context.Context, id, image string, opts domain.SetImageOptions) error {
	return c.at(id).SetImage(ctx, id, image, opts)
}
func (c cluster) PatchEnv(ctx context.Context, id string, set map[string]string, unset []string) error {
	return c.at(id).PatchEnv(ctx, id, set, unset)
}
func (c cluster) ResizeVM(ctx context.Context, id string, cores, memoryGiB int) error {
	return c.at(id).ResizeVM(ctx, id, cores, memoryGiB)
}
func (c cluster) PatchShares(ctx context.Context, id string, add, remove []string) error {
	return c.at(id).PatchShares(ctx, id, add, remove)
}
func (c cluster) CheckPatchShares(ctx context.Context, id, share string) error {
	return c.at(id).CheckPatchShares(ctx, id, share)
}
func (c cluster) HasImage(ctx context.Context, node, ref string) (bool, error) {
	return c["vm1"].HasImage(ctx, node, ref)
}

// start runs a new Hive process until the returned function is called.
func (e *env) start() (stop func()) {
	e.svc = New(e.svc.Config)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.svc.Run(ctx) }()
	return func() { cancel(); <-done }
}

// set changes the fake VM between two calls.
func (e *env) set(change func(f *fakeVMs)) {
	e.vms.mu.Lock()
	defer e.vms.mu.Unlock()
	change(e.vms)
}

func (e *env) sw() domain.AgentSwitch {
	e.t.Helper()
	a, err := e.store.GetAgent(context.Background(), "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	return a.Switch
}

func (e *env) trySwitch(enabled, now bool) error {
	a, err := e.store.GetAgent(context.Background(), "dev")
	if err == nil {
		_, err = e.svc.SetSwitch(context.Background(), a, enabled, now, "kim")
	}
	return err
}

func (e *env) switchTo(enabled, now bool) {
	e.t.Helper()
	if err := e.trySwitch(enabled, now); err != nil {
		e.t.Fatal(err)
	}
}

// await waits up to d for the step and checks that no secret leaked.
func (e *env) await(d time.Duration, want domain.SwitchStep, errPart string) domain.AgentSwitch {
	e.t.Helper()
	for end := time.Now().Add(d); e.sw().Step != want && time.Now().Before(end); {
		time.Sleep(time.Second)
	}
	synctest.Wait()
	sw := e.sw()
	if sw.Step != want || !strings.Contains(sw.Error, errPart) || (errPart == "") != (sw.Error == "") {
		e.t.Fatalf("switch = %+v, want %s %q\ncalls %v", sw, want, errPart, e.vms.calls)
	}
	_, err := e.store.GetReplacementLock(context.Background(), "dev")
	if sw.Step.Settled() != errors.Is(err, domain.ErrNotFound) {
		e.t.Errorf("step %s, lock: %v", sw.Step, err)
	}
	for _, secret := range []string{oldSecret, newSecret, "unrelated-secret", "added-value"} {
		if strings.Contains(e.logs.String(), secret) || strings.Contains(sw.Error, secret) {
			e.t.Errorf("%q leaked into the log or error", secret)
		}
	}
	return sw
}

func switchTest(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		stop := e.start()
		defer func() { stop() }()
		fn(t, e)
	})
}

var bringUp = []string{"image " + openaiImage, "env", "start"}

func TestSwitch_OffAndOn(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.switchTo(false, false)
		sw := e.await(time.Hour, domain.SwitchOff, "")
		if sw.Enabled || sw.ChangedBy != "kim" || sw.ChangedAt.IsZero() || e.vms.state() != "stopped" {
			t.Errorf("switch = %+v, VM %s", sw, e.vms.state())
		}
		e.calls("drain", "stop")
		e.switchTo(false, true) // nothing left to do
		time.Sleep(24 * time.Hour)
		e.calls("drain", "stop")

		// What changed while it was off is applied before the start.
		e.vms.calls = nil
		e.switchTo(true, false)
		if sw := e.await(time.Hour, domain.SwitchOn, ""); !sw.Enabled || e.vms.state() != "running" {
			t.Errorf("switch = %+v, VM %s", sw, e.vms.state())
		}
		e.calls(bringUp...)
		e.config(openaiImage, newSecret, true)
		if !slices.Equal(e.vms.graces, []int{stopGraceSec}) {
			t.Errorf("graces = %v", e.vms.graces)
		}
		for _, want := range []string{"action=agent.switch.request", "action=agent.switch.off", "action=agent.switch.on", "actor=kim"} {
			if !strings.Contains(e.logs.String(), want) {
				t.Errorf("audit log lacks %s", want)
			}
		}
	})
}

// A wait has no time limit, keeps the agent's own lock, and holds up nobody else.
func TestSwitch_WaitsWithoutBlockingOthers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		other := &domain.Agent{ID: "dev2", Name: "Other", TeamID: "tm", NexusVMID: "vm2"}
		if err := e.store.CreateAgent(ctx, other); err != nil {
			t.Fatal(err)
		}
		vm2 := &fakeVMs{vm: e.vms.vm, container: true, drain: "running", ready: true, rev: 4, bootRev: 5, fail: map[string]error{}}
		vm2.vm.ID, vm2.vm.Env = "vm2", map[string]string{AgentNameEnv: "dev2", FlowHoldTargetEnv: "agent:dev2"}
		e.svc.VMs = cluster{"vm1": e.vms, "vm2": vm2}
		e.vms.polls = -1
		defer e.start()()

		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchDraining, "")
		r, err := e.svc.Request(ctx, other, "kim", domain.ReplacementSourceManual)
		if err != nil {
			t.Fatal(err)
		}
		for range 100 {
			time.Sleep(5 * time.Minute)
			if l, err := e.store.GetReplacementLock(ctx, "dev"); err != nil || l.Holder != switchHolder {
				t.Fatalf("lock = %+v, %v", l, err)
			}
		}
		if list, _ := e.store.ListAgentReplacements(ctx, "dev2", 1); list[0].ID != r.ID || list[0].State != domain.ReplacementApplied {
			t.Errorf("other agent's replacement = %+v", list[0])
		}
		if _, err := e.svc.SetSwitch(ctx, other, false, false, "kim"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		if a, _ := e.store.GetAgent(ctx, "dev2"); a.Switch.Step != domain.SwitchOff {
			t.Errorf("other agent's switch = %+v", a.Switch)
		}
		e.calls("drain")
		e.set(func(f *fakeVMs) { f.polls = 0 })
		e.await(5*time.Minute, domain.SwitchOff, "")
		e.calls("drain", "stop")
	})
}

func TestSwitch_StopNow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(f *fakeVMs)
		later bool // asked for during the wait
		want  []string
	}{
		"at once":         {func(*fakeVMs) {}, false, []string{"stop"}},
		"during the wait": {func(f *fakeVMs) { f.polls = -1 }, true, []string{"drain", "stop"}},
		"no answer":       {func(f *fakeVMs) { f.fail["status"] = errors.New("exited with code 1") }, true, []string{"stop"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			switchTest(t, func(t *testing.T, e *env) {
				tc.setup(e.vms)
				if tc.later {
					e.switchTo(false, false)
					time.Sleep(time.Hour)
					if sw := e.sw(); sw.Step != domain.SwitchDraining || (sw.Error != "") != (name == "no answer") {
						t.Fatalf("switch = %+v", sw)
					}
				}
				e.switchTo(false, true)
				e.await(30*time.Second, domain.SwitchOff, "")
				e.calls(tc.want...)
				if !slices.Equal(e.vms.graces, []int{nowGraceSec}) {
					t.Errorf("graces = %v", e.vms.graces)
				}
			})
		})
	}
	t.Run("shortens a stop", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.stopPolls = 1000
			e.switchTo(false, false)
			e.await(5*time.Minute, domain.SwitchStopping, "")
			time.Sleep(time.Minute)
			e.switchTo(false, true)
			e.await(30*time.Second, domain.SwitchOff, "")
			e.calls("drain", "stop", "stop")
			if !slices.Equal(e.vms.graces, []int{stopGraceSec, nowGraceSec}) {
				t.Errorf("graces = %v", e.vms.graces)
			}
		})
	})
}

func TestSwitch_BackOn(t *testing.T) {
	t.Parallel()
	t.Run("during the drain", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.polls = -1
			e.switchTo(false, false)
			e.await(time.Hour, domain.SwitchDraining, "")
			time.Sleep(time.Hour)
			e.switchTo(true, false)
			e.await(10*time.Second, domain.SwitchOn, "")
			e.calls("drain", "cancel")
		})
	})
	t.Run("after the stop", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.stopPolls = 10
			e.switchTo(false, false)
			e.await(time.Hour, domain.SwitchStopping, "")
			time.Sleep(10 * time.Second)
			e.switchTo(true, false)
			e.await(time.Hour, domain.SwitchOn, "")
			e.calls(append([]string{"drain", "stop"}, bringUp...)...)
		})
	})
	// The request arrives while the stop is on its way to Nexus.
	t.Run("during the stop request", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.hook = func(op string) {
				if op == "stop" {
					e.switchTo(true, false)
				}
			}
			e.switchTo(false, false)
			time.Sleep(time.Minute)
			e.await(time.Hour, domain.SwitchOn, "")
			e.calls(append([]string{"drain", "stop"}, bringUp...)...)
		})
	})
	t.Run("cancelling fails", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.polls, e.vms.fail["cancel"] = -1, errors.New("exited with code 1")
			e.switchTo(false, false)
			e.await(time.Hour, domain.SwitchDraining, "")
			time.Sleep(time.Minute)
			e.switchTo(true, false)
			e.await(time.Hour, domain.SwitchOn, "may stay idle")
		})
	})
	t.Run("and off again while starting", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.switchTo(false, true)
			e.await(time.Hour, domain.SwitchOff, "")
			off := false
			e.vms.hook = func(op string) {
				if op == "start" && !off {
					off = true
					e.switchTo(false, false)
				}
			}
			e.switchTo(true, false)
			time.Sleep(time.Minute)
			e.await(time.Hour, domain.SwitchOff, "")
			if e.vms.state() != "stopped" {
				t.Errorf("VM is %s", e.vms.state())
			}
		})
	})
}

// A drained agent resumes by itself after 15 minutes. It must not be stopped
// in its new turn.
func TestSwitch_DrainExpires(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		expired := false
		e.vms.hook = func(op string) {
			if op == "get" && !expired && e.sw().Step == domain.SwitchStopping {
				expired = true
				e.set(func(f *fakeVMs) { f.drain, f.polls = "running", 2 })
			}
		}
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchOff, "")
		e.calls("drain", "drain", "stop")
	})
}

// Nexus restarts a crashed VM, so it is told to stop even though it is down.
func TestSwitch_AlreadyDown(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"crashed", "exited", "stopped"} {
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.vm.State, e.vms.vm.ExitReason = "stopped", reason
			e.switchTo(false, false)
			e.await(time.Hour, domain.SwitchOff, "")
			e.calls("stop")
		})
	}
}

func TestSwitch_Refused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(f *fakeVMs)
		want  string
	}{
		"gone":          {func(f *fakeVMs) { f.gone = true }, "no VM with this ID"},
		"other agent":   {func(f *fakeVMs) { f.vm.Env[AgentNameEnv] = "other" }, "belongs to another agent"},
		"env omitted":   {func(f *fakeVMs) { f.vm.Env = nil }, "missing or not readable"},
		"would be lost": {func(f *fakeVMs) { f.vm.StoppedTTLSec, f.vm.Tags = 600, []string{"agent"} }, "do-not-reap"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			switchTest(t, func(t *testing.T, e *env) {
				tc.setup(e.vms)
				if err := e.trySwitch(false, true); !errors.Is(err, ErrSwitchRefused) || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("err = %v", err)
				}
				if sw := e.sw(); sw.Version != 0 || !sw.Enabled {
					t.Errorf("switch = %+v", sw)
				}
			})
			// Nexus is down during the request, so the worker finds out.
			switchTest(t, func(t *testing.T, e *env) {
				e.vms.fail["get"] = errors.New("connection refused")
				e.switchTo(false, true)
				time.Sleep(time.Hour)
				e.await(0, domain.SwitchQueued, "Waiting for Nexus")
				e.set(func(f *fakeVMs) { tc.setup(f); delete(f.fail, "get") })
				if sw := e.await(time.Minute, domain.SwitchOn, tc.want); !sw.Enabled {
					t.Errorf("switch = %+v", sw)
				}
				e.calls()
			})
		})
	}
	switchTest(t, func(t *testing.T, e *env) {
		e.vms.vm.StoppedTTLSec, e.vms.vm.Tags = 600, []string{"do-not-reap"}
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchOff, "")

		e.agent.NexusVMID = ""
		if _, err := e.svc.SetSwitch(context.Background(), e.agent, false, false, ""); !errors.Is(err, ErrNoVM) {
			t.Errorf("without a VM err = %v", err)
		}
		if _, err := (*Service)(nil).SetSwitch(context.Background(), e.agent, false, false, ""); !errors.Is(err, ErrDisabled) {
			t.Errorf("without Nexus err = %v", err)
		}
	})
	// The mapping can also break during the wait.
	switchTest(t, func(t *testing.T, e *env) {
		e.vms.polls = -1
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchDraining, "")
		e.set(func(f *fakeVMs) { f.vm.Env[AgentNameEnv] = "other" })
		e.await(time.Hour, domain.SwitchOn, "belongs to another agent")
		e.calls("drain")
	})
}

func TestSwitch_StopFails(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.vms.fail["stop"] = errState
		e.switchTo(false, false)
		if sw := e.await(time.Hour, domain.SwitchOn, "could not be stopped"); !sw.Enabled {
			t.Errorf("switch = %+v", sw)
		}
		e.calls("drain", "stop", "stop", "stop", "cancel")

		e.vms.calls = nil
		delete(e.vms.fail, "stop")
		e.vms.keepsUp = true
		e.switchTo(false, true)
		e.await(time.Hour, domain.SwitchOn, "kept running")
		e.calls("stop", "stop", "stop", "cancel")
	})
}

func TestSwitch_Lock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	take := func(e *env) {
		if err := e.store.ReleaseReplacementLock(ctx, "dev", "", true); err != nil {
			t.Error(err)
		}
		if _, err := e.store.AcquireReplacementLock(ctx, "dev", "rollout", "", 24*time.Hour); err != nil {
			t.Error(err)
		}
	}
	release := func(e *env) {
		if err := e.store.ReleaseReplacementLock(ctx, "dev", "rollout", false); err != nil {
			t.Error(err)
		}
	}
	switchTest(t, func(t *testing.T, e *env) {
		take(e)
		e.switchTo(false, true)
		time.Sleep(time.Hour)
		e.await(0, domain.SwitchQueued, "")
		e.calls()
		// Back on: the rollout's drain is left alone.
		e.switchTo(true, false)
		time.Sleep(time.Minute)
		if sw := e.sw(); sw.Step != domain.SwitchOn || !sw.Enabled {
			t.Fatalf("switch = %+v", sw)
		}
		e.calls()
		e.switchTo(false, true)
		release(e)
		e.await(time.Minute, domain.SwitchOff, "")
		e.calls("stop")
	})
	// Lost during the wait: start over when it is free.
	switchTest(t, func(t *testing.T, e *env) {
		e.vms.polls = -1
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchDraining, "")
		take(e)
		time.Sleep(time.Hour)
		e.await(0, domain.SwitchQueued, "")
		e.set(func(f *fakeVMs) { f.polls = 0 })
		release(e)
		e.await(time.Hour, domain.SwitchOff, "")
		e.calls("drain", "stop")
	})
}

func TestSwitch_Replacement(t *testing.T) {
	t.Parallel()
	replaced := func(e *env, want domain.ReplacementState, errPart string) {
		e.t.Helper()
		if r := e.latest(); r.State != want || !strings.Contains(r.Error, errPart) {
			e.t.Errorf("replacement = %+v", r)
		}
	}
	t.Run("draining is cancelled", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			e.vms.polls = -1
			e.request(domain.ReplacementSourceManual)
			time.Sleep(90 * time.Second)
			e.switchTo(false, true)
			e.await(time.Minute, domain.SwitchOff, "")
			replaced(e, domain.ReplacementFailed, "was switched off")
			e.calls("drain", "cancel", "stop")
		})
	})
	t.Run("a later step is finished", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			off := false
			e.vms.hook = func(op string) {
				if op == "env" && !off {
					off = true
					e.switchTo(false, true)
				}
			}
			e.request(domain.ReplacementSourceManual)
			time.Sleep(10 * time.Minute)
			e.await(time.Minute, domain.SwitchOff, "")
			replaced(e, domain.ReplacementApplied, "")
			e.calls("drain", "stop", "image "+openaiImage, "env", "start", "stop")
			e.config(openaiImage, newSecret, true)
		})
	})
	t.Run("a queued one does not start the VM", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t)
			e.request(domain.ReplacementSourceProfile)
			e.switchTo(false, true)
			defer e.start()()
			time.Sleep(time.Hour)
			e.await(0, domain.SwitchOff, "")
			replaced(e, domain.ReplacementFailed, "switched off")
			e.calls("stop")
			a, _ := e.store.GetAgent(context.Background(), "dev")
			if _, err := e.svc.Request(context.Background(), a, "kim", ""); !errors.Is(err, ErrSwitchedOff) {
				t.Errorf("request err = %v", err)
			}
		})
	})
}

// A failed start is shown, and the agent is not switched off again.
func TestSwitch_OnFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(f *fakeVMs)
		want  string
		state string
	}{
		"profile":       {func(f *fakeVMs) { f.brokenBoot[openaiImage] = true }, "credential folder is not mounted", "running"},
		"old revision":  {func(f *fakeVMs) { f.bootRev = 4 }, "profile revision 4 of 5", "running"},
		"start":         {func(f *fakeVMs) { f.fail["start"] = errState }, "could not be started", "stopped"},
		"image missing": {func(f *fakeVMs) { f.images = nil }, "is not on node", "stopped"},
		"image":         {func(f *fakeVMs) { f.fail["image "+openaiImage] = errState }, "image could not be changed", "stopped"},
		"env": {func(f *fakeVMs) {
			f.fail["env"] = &nexus.APIError{Op: "patch env", Status: 400, Detail: "bad " + oldSecret + newSecret}
		}, "environment could not be changed", "stopped"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			switchTest(t, func(t *testing.T, e *env) {
				e.switchTo(false, true)
				e.await(time.Hour, domain.SwitchOff, "")
				tc.setup(e.vms)
				e.switchTo(true, false)
				sw := e.await(time.Hour, domain.SwitchFailed, tc.want)
				if !sw.Enabled || e.vms.state() != tc.state || !e.vms.container {
					t.Errorf("switch = %+v, VM %s, container %t", sw, e.vms.state(), e.vms.container)
				}

				// Asking again tries again.
				e.set(func(f *fakeVMs) {
					clear(f.fail)
					clear(f.brokenBoot)
					f.images, f.ready, f.rev, f.bootRev, f.bootError = []string{openaiImage}, true, 5, 5, ""
				})
				e.switchTo(true, false)
				e.await(time.Hour, domain.SwitchOn, "")
				e.config(openaiImage, newSecret, true)
			})
		})
	}
}

// Nexus being unreachable means waiting, in every step.
func TestSwitch_NexusOutage(t *testing.T) {
	t.Parallel()
	for _, step := range []domain.SwitchStep{
		domain.SwitchDraining, domain.SwitchStopping, domain.SwitchUpdating, domain.SwitchStarting, domain.SwitchVerifying,
	} {
		t.Run(string(step), func(t *testing.T) {
			t.Parallel()
			switchTest(t, func(t *testing.T, e *env) {
				down := false
				e.vms.hook = func(op string) {
					if op == "get" && !down && e.sw().Step == step {
						down = true
						e.set(func(f *fakeVMs) { f.fail["get"] = errors.New("connection refused") })
						time.AfterFunc(40*time.Minute, func() { e.set(func(f *fakeVMs) { delete(f.fail, "get") }) })
					}
				}
				e.switchTo(false, false)
				time.Sleep(time.Hour)
				e.await(0, domain.SwitchOff, "")
				e.switchTo(true, false)
				time.Sleep(time.Hour)
				e.await(0, domain.SwitchOn, "")
				e.calls(append([]string{"drain", "stop"}, bringUp...)...)
			})
		})
	}
}

// Hive is stopped at every Nexus call of switching off and on. The next process
// finishes the job.
func TestSwitch_ResumesAfterRestart(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"drain", "status", "get", "stop", "image " + openaiImage, "env", "start"} {
		for nth := 1; nth <= 9; nth++ {
			t.Run(fmt.Sprintf("%s/%d", strings.Fields(op)[0], nth), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					e := newEnv(t)
					e.vms.stopPolls = 3
					stop := e.start()
					kill, seen := make(chan struct{}), 0
					e.vms.hook = func(got string) {
						if got == op {
							if seen++; seen == nth {
								close(kill)
								time.Sleep(time.Millisecond) // the process ends during the call
							}
						}
					}
					done := make(chan struct{})
					go func() {
						defer close(done)
						select {
						case <-kill:
							stop()
							stop = e.start()
						case <-time.After(time.Hour):
						}
					}()
					e.switchTo(false, false)
					time.Sleep(15 * time.Minute)
					e.await(0, domain.SwitchOff, "")
					e.switchTo(true, false)
					time.Sleep(15 * time.Minute)
					e.await(0, domain.SwitchOn, "")
					e.config(openaiImage, newSecret, true)
					<-done
					stop()
				})
			})
		}
	}
}

// noProfile leaves the agent with only the runtime of its record.
func (e *env) noProfile(runtime string) {
	e.t.Helper()
	e.prof, e.vms.rev, e.vms.bootRev = nil, 0, 0
	e.agent.Runtime = runtime
	if err := e.store.UpdateAgent(context.Background(), e.agent); err != nil {
		e.t.Fatal(err)
	}
}

// Agent records use Adjutant's runtime names, not those of --runtime-images.
func TestRuntimeWithoutProfile(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"acp", "claude", "claude-agent-acp", "agy", "antigravity", "openai", "ACP"} {
		image, token, added := acpImage, oldSecret, false
		update := []string{"start"}
		if name == "openai" {
			image, token, added = openaiImage, newSecret, true
			update = []string{"env", "start"}
		}
		setup := func(e *env) {
			e.noProfile(name)
			e.vms.vm.Image = image
		}
		check := func(e *env) {
			e.t.Helper()
			e.calls(append([]string{"drain", "stop"}, update...)...)
			e.config(image, token, added)
			if a, err := e.store.GetAgent(context.Background(), "dev"); err != nil || a.Runtime != name {
				e.t.Errorf("agent = %+v, %v", a, err)
			}
		}
		t.Run("replace/"+name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				setup(e)
				e.request(domain.ReplacementSourceManual)
				e.finished(domain.ReplacementApplied, "")
				check(e)
			})
		})
		t.Run("switch/"+name, func(t *testing.T) {
			t.Parallel()
			switchTest(t, func(t *testing.T, e *env) {
				setup(e)
				e.switchTo(false, false)
				e.await(time.Hour, domain.SwitchOff, "")
				e.switchTo(true, false)
				e.await(time.Hour, domain.SwitchOn, "")
				check(e)
			})
		})
	}
}

// An agent that could not be started again is not stopped.
func TestSwitch_NoImageForNextStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(e *env)
		want  string
	}{
		"runtime":         {func(e *env) { e.noProfile("custom") }, `no image is configured for variant "base" of runtime "custom"`},
		"profile runtime": {func(e *env) { e.prof.Runtime = "acp" }, `no image is configured for variant "base" of runtime "acp"`},
		"variant":         {func(e *env) { e.vms.vm.Image = "localhost/adjutant-acp-media:v1" }, `variant "media" of runtime "adjutant-openai"`},
		"image":           {func(e *env) { e.vms.vm.Image = "localhost/other:v1" }, "is not listed in the runtime images"},
		"profile": {func(e *env) {
			e.svc.Resolve = func(context.Context, *domain.Agent) (*domain.ResolvedProfile, error) {
				return nil, errors.New("no such account")
			}
		}, "no such account"},
	} {
		for _, now := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/now=%t", name, now), func(t *testing.T) {
				t.Parallel()
				switchTest(t, func(t *testing.T, e *env) {
					tc.setup(e)
					e.switchTo(false, now)
					time.Sleep(time.Minute)
					if sw := e.await(time.Hour, domain.SwitchOn, tc.want); !sw.Enabled || e.vms.state() != "running" {
						t.Errorf("switch = %+v, VM %s", sw, e.vms.state())
					}
					e.calls()
				})
			})
		}
	}
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.noProfile("custom")
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, `of runtime "custom"`)
		e.calls()
	})
}

// Switching on sends the wake spec's allow_root with the target image; the
// restore of the old image after failed attempts sends nothing.
func TestSwitch_SendsAllowRootWithTargetImageOnly(t *testing.T) {
	t.Parallel()
	t.Run("on", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			putAllowRootSpec(t, e.store)
			e.switchTo(false, true)
			e.await(time.Hour, domain.SwitchOff, "")
			e.switchTo(true, false)
			e.await(time.Hour, domain.SwitchOn, "")
			e.vms.mu.Lock()
			defer e.vms.mu.Unlock()
			if want := []imageCall{{openaiImage, allowRootOpts}}; !slices.Equal(e.vms.imageOpts, want) {
				t.Errorf("image calls = %+v, want %+v", e.vms.imageOpts, want)
			}
		})
	})
	t.Run("restore after failures", func(t *testing.T) {
		t.Parallel()
		switchTest(t, func(t *testing.T, e *env) {
			putAllowRootSpec(t, e.store)
			e.switchTo(false, true)
			e.await(time.Hour, domain.SwitchOff, "")
			e.set(func(f *fakeVMs) { f.fail["image "+openaiImage] = errState })
			e.switchTo(true, false)
			e.await(time.Hour, domain.SwitchFailed, "image could not be changed")
			e.vms.mu.Lock()
			defer e.vms.mu.Unlock()
			restored := false
			for _, c := range e.vms.imageOpts {
				switch c.image {
				case openaiImage:
					if c.opts != allowRootOpts {
						t.Errorf("target image sent %+v", c.opts)
					}
				case acpImage:
					restored = true
					if c.opts != (domain.SetImageOptions{}) {
						t.Errorf("restore sent %+v", c.opts)
					}
				}
			}
			if !restored {
				t.Errorf("old image was not restored: %+v", e.vms.imageOpts)
			}
		})
	})
}
