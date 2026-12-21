// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Work-Fort/Hive/internal/domain"
)

// sleepEnv has an agent whose VM was stopped on purpose.
func sleepEnv(t *testing.T) *env {
	e := newShareEnv(t)
	e.vms.vm.State, e.vms.vm.ExitReason = "stopped", "stopped"
	return e
}

func (e *env) asleepRun(want domain.ReplacementState, errPart string) *domain.AgentReplacement {
	e.t.Helper()
	e.svc.RunPending(context.Background())
	r := e.latest()
	if r.State != want || !strings.Contains(r.Error, errPart) {
		e.t.Fatalf("state %s error %q, want %s %q\ncalls %v", r.State, r.Error, want, errPart, e.vms.calls)
	}
	if e.vms.state() != "stopped" {
		e.t.Errorf("the VM is %s, want stopped", e.vms.state())
	}
	if r.PrevEnv != nil {
		e.t.Error("prev_env kept")
	}
	return r
}

func TestAsleep_ImageChange(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := sleepEnv(t)
		e.prof.Runtime = "adjutant-openai"
		e.request(domain.ReplacementSourceProfile)
		r := e.asleepRun(domain.ReplacementApplied, AsleepNote)
		e.calls("shares", "image "+openaiImage, "env")
		e.config(openaiImage, newSecret, true)
		e.shares("models", "authority/x", "auth/new")
		if r.PrevImage != acpImage {
			t.Errorf("prev image = %q", r.PrevImage)
		}
		if ap, err := e.store.GetAppliedProfile(context.Background(), "dev"); err != nil || ap != nil {
			t.Error("an applied revision was recorded for a sleeping agent")
		}
	})
}

func TestAsleep_ShareOnly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := sleepEnv(t)
		e.request(domain.ReplacementSourceProfile)
		e.asleepRun(domain.ReplacementApplied, AsleepNote)
		e.calls("shares")
		e.shares("models", "authority/x", "auth/new")
		e.config(acpImage, oldSecret, false)
	})
}

// Woken between the check and the update: nothing is touched.
func TestAsleep_WokenMeanwhile(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := sleepEnv(t)
		e.request(domain.ReplacementSourceProfile)
		gets := 0
		e.vms.hook = func(op string) {
			if op == "get" {
				if gets++; gets == 2 {
					e.vms.mu.Lock()
					e.vms.vm.State, e.vms.vm.ExitReason = "running", ""
					e.vms.mu.Unlock()
				}
			}
		}
		e.svc.RunPending(context.Background())
		r := e.latest()
		if r.State != domain.ReplacementFailed || !strings.Contains(r.Error, "woke up") {
			t.Fatalf("state %s error %q", r.State, r.Error)
		}
		e.calls()
		e.shares("models", "authority/x", "auth/old")
	})
}

func TestAsleep_UpdateFailureRollsBackAndStaysStopped(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := sleepEnv(t)
		e.prof.Runtime = "adjutant-openai"
		e.vms.fail["env"], e.vms.failTimes["env"] = errState, 3
		hooked := 0
		e.svc.OnRollBack(func(context.Context, *domain.AgentReplacement) { hooked++ })
		e.request(domain.ReplacementSourceProfile)
		e.asleepRun(domain.ReplacementFailed, "stays asleep")
		e.config(acpImage, oldSecret, false)
		e.shares("models", "authority/x", "auth/old")
		if hooked != 1 {
			t.Errorf("rollback hook ran %d times", hooked)
		}
		for _, c := range e.vms.calls {
			if c == "start" {
				t.Error("the VM was started")
			}
		}
	})
}

// A VM that is stopping still fails as before.
func TestAsleep_StoppingStillFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := sleepEnv(t)
		e.vms.vm.Draining = true
		e.vms.stopLeft = 10
		e.request(domain.ReplacementSourceProfile)
		e.asleepRunFail("stopped or stopping")
	})
}

func (e *env) asleepRunFail(part string) {
	e.t.Helper()
	e.svc.RunPending(context.Background())
	if r := e.latest(); r.State != domain.ReplacementFailed || !strings.Contains(r.Error, part) {
		e.t.Fatalf("state %s error %q", r.State, r.Error)
	}
}
