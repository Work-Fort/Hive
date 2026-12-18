// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func (e *env) applied() *domain.AppliedProfile {
	e.t.Helper()
	a, err := e.store.GetAppliedProfile(context.Background(), "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

// Older Adjutant releases do not report the applied profile: a verified
// replacement records it for them.
func TestReplace_RecordsApplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.prof.Harness, e.prof.Model = "", "gpt-5"
		if a := e.applied(); a != nil {
			t.Fatalf("applied before = %+v", a)
		}
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		a := e.applied()
		if a == nil || a.Revision != 5 || a.Runtime != "adjutant-openai" || a.Model != "gpt-5" || a.AppliedAt.IsZero() {
			t.Errorf("applied = %+v", a)
		}
	})
}

// A failed replacement records nothing.
func TestReplace_RollbackRecordsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.brokenBoot[openaiImage] = true
		e.request(domain.ReplacementSourceProfile)
		e.svc.RunPending(context.Background())
		if a := e.applied(); a != nil {
			t.Errorf("applied after rollback = %+v", a)
		}
	})
}

func TestSwitch_OnRecordsApplied(t *testing.T) {
	switchTest(t, func(t *testing.T, e *env) {
		e.prof.Model = "gpt-5"
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchOff, "")
		if a := e.applied(); a != nil {
			t.Fatalf("applied while off = %+v", a)
		}
		e.switchTo(true, false)
		e.await(time.Hour, domain.SwitchOn, "")
		if a := e.applied(); a == nil || a.Revision != 5 || a.Runtime != "adjutant-openai" || a.Model != "gpt-5" {
			t.Errorf("applied = %+v", a)
		}
	})
}

func TestObserveApplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		agent, err := e.store.GetAgent(ctx, "dev")
		if err != nil {
			t.Fatal(err)
		}
		if !agent.Switch.Enabled {
			t.Fatal("agent starts switched off")
		}
		e.prof.Model = "gpt-5"

		// The VM runs revision 4 of 5: the revision is recorded, but not the
		// runtime it does not run yet.
		a := e.svc.ObserveApplied(ctx, agent, e.prof)
		if a == nil || a.Revision != 4 || a.Runtime != "" || a.Model != "" {
			t.Fatalf("observed = %+v", a)
		}
		if got := e.applied(); got == nil || got.Revision != 4 {
			t.Errorf("stored = %+v", got)
		}
		e.vms.rev = 5
		if a := e.svc.ObserveApplied(ctx, agent, e.prof); a == nil || a.Revision != 5 || a.Runtime != "adjutant-openai" || a.Model != "gpt-5" {
			t.Errorf("observed current = %+v", a)
		}

		// Nothing is recorded when it cannot be known.
		for name, setup := range map[string]func() (*Service, *domain.Agent){
			"no service": func() (*Service, *domain.Agent) { return nil, agent },
			"no vm": func() (*Service, *domain.Agent) {
				c := *agent
				c.NexusVMID = ""
				return e.svc, &c
			},
			"switched off": func() (*Service, *domain.Agent) {
				c := *agent
				c.Switch.Enabled = false
				return e.svc, &c
			},
			"old adjutant": func() (*Service, *domain.Agent) { e.vms.old = true; return e.svc, agent },
			"stopped": func() (*Service, *domain.Agent) {
				e.vms.old = false
				e.vms.vm.State = "stopped"
				return e.svc, agent
			},
		} {
			svc, ag := setup()
			if a := svc.ObserveApplied(ctx, ag, e.prof); a != nil {
				t.Errorf("%s: observed = %+v", name, a)
			}
		}
		if len(e.vms.calls) != 0 {
			t.Errorf("observing changed the VM: %v", e.vms.calls)
		}
	})
}
