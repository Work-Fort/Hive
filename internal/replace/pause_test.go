// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func (e *env) pause(resume bool) {
	e.t.Helper()
	if _, err := e.store.ChangeFleetPause(context.Background(), domain.FleetPauseChange{
		Resume: resume, Mode: domain.PauseImmediate, Reason: "stop", TeamIDs: []string{"tm"},
	}); err != nil {
		e.t.Fatal(err)
	}
}

// Without any hold checks configured, a pause still blocks.
func TestPause_BlocksReplacementAndRestarts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.pause(false)
	e.request(domain.ReplacementSourceManual)
	r := e.finished(domain.ReplacementFailed, "Deferred (held): the agent is paused (stop)")
	if r.HoldCheck != HoldCheckPaused {
		t.Errorf("hold check = %q", r.HoldCheck)
	}
	if skip := e.svc.RestartHoldSkip(ctx, e.agent); skip == nil || skip.Check != HoldCheckPaused || !skip.Held() {
		t.Errorf("skip = %+v", skip)
	}
	if len(e.vms.calls) != 0 {
		t.Errorf("calls = %v", e.vms.calls)
	}
	e.pause(true)
	if skip := e.svc.RestartHoldSkip(ctx, e.agent); skip != nil {
		t.Errorf("skip after the resume = %+v", skip)
	}
}

// An agent that is switched on while paused starts once it is resumed.
func TestPause_SwitchOnWaits(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchOff, "")
		e.pause(false)
		e.switchTo(true, false)
		e.await(time.Hour, domain.SwitchStarting, "the agent is paused (stop)")
		time.Sleep(time.Hour)
		if e.vms.state() != "stopped" {
			t.Errorf("VM %s while paused", e.vms.state())
		}
		e.pause(true)
		e.await(time.Hour, domain.SwitchOn, "")
		if e.vms.state() != "running" {
			t.Errorf("VM %s after the resume", e.vms.state())
		}
	})
}
