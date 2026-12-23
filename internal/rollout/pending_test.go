// SPDX-License-Identifier: Apache-2.0
package rollout_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// pendingRollout switches a3 (switched on, no VM of its own) to agy and runs
// the rollout to its end. It returns the rollout and a3's entry.
func pendingRollout(t *testing.T, e *env) (*domain.AccountRollout, *domain.RolloutAgent) {
	t.Helper()
	e.profiles.OnAppliedReported(e.svc.AppliedReported)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a3"}, Account: "agy", Actor: "kaz"})
	if err != nil {
		t.Fatal(err)
	}
	for e.step() {
	}
	got := e.get(r.ID)
	// The rollout does not wait for a pending agent.
	if got.State != domain.RolloutDone || !strings.Contains(got.Message, "1 pending their next turn") {
		t.Fatalf("rollout: %s %q", got.State, got.Message)
	}
	a := got.Agents[0]
	if a.Status != domain.RolloutAgentPending || a.ToRevision == 0 || a.PendingSince.IsZero() || e.account("a3") != "agy/gemini-pro" {
		t.Fatalf("a3: %+v (%s)", a, e.account("a3"))
	}
	rev, err := e.store.GetProfileRevision(e.ctx, "a3")
	if err != nil || rev.ProfileRevision != a.ToRevision {
		t.Fatalf("to_revision %d, profile revision %+v, %v", a.ToRevision, rev, err)
	}
	return got, a
}

// report records an applied-profile report like PUT
// /v1/agents/me/applied-profile and runs the hook.
func (e *env) report(agentID string, rev int64, at time.Time) {
	e.t.Helper()
	ap := &domain.AppliedProfile{AgentID: agentID, Revision: rev, Runtime: "acp", AppliedAt: at}
	if err := e.store.RecordAppliedProfile(e.ctx, ap); err != nil {
		e.t.Fatal(err)
	}
	e.profiles.AppliedReported(e.ctx, ap)
}

func TestPendingReportReachesRevision(t *testing.T) {
	e := newEnv(t)
	r, a := pendingRollout(t, e)
	e.report("a3", a.ToRevision, time.Now().UTC())
	got := e.get(r.ID).Agents[0]
	if got.Status != domain.RolloutAgentSwitched {
		t.Fatalf("a3 = %s %q", got.Status, got.Reason)
	}
	if done, total := e.get(r.ID).Counts(); done != 1 || total != 1 {
		t.Errorf("counts %d of %d", done, total)
	}
	// A later report changes nothing.
	e.report("a3", a.ToRevision-1, time.Now().UTC().Add(time.Second))
	if got := e.get(r.ID).Agents[0]; got.Status != domain.RolloutAgentSwitched {
		t.Errorf("a3 after a later report = %s", got.Status)
	}
}

func TestPendingWithoutReportStaysPending(t *testing.T) {
	e := newEnv(t)
	r, _ := pendingRollout(t, e)
	for range 3 {
		e.step()
	}
	if got := e.get(r.ID).Agents[0]; got.Status != domain.RolloutAgentPending {
		t.Fatalf("a3 = %s", got.Status)
	}
	// A pending agent does not block a new rollout.
	if _, _, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1"}, Account: "agy", Actor: "kaz"}); err != nil {
		t.Errorf("new rollout: %v", err)
	}
}

func TestPendingOlderRevisionAfterSwitchFails(t *testing.T) {
	e := newEnv(t)
	r, a := pendingRollout(t, e)
	e.report("a3", a.ToRevision-1, time.Now().UTC().Add(time.Second))
	got := e.get(r.ID).Agents[0]
	if got.Status != domain.RolloutAgentFailed || !strings.Contains(got.Reason, "kept") {
		t.Fatalf("a3 = %s %q", got.Status, got.Reason)
	}
	// The new profile stays: the old account may be the one that ran out.
	if e.account("a3") != "agy/gemini-pro" {
		t.Errorf("a3 profile = %s", e.account("a3"))
	}
	if st := e.get(r.ID).State; st != domain.RolloutDone {
		t.Errorf("rollout = %s", st)
	}
}

func TestPendingReportFromBeforeSwitchIgnored(t *testing.T) {
	e := newEnv(t)
	// A report recorded before the rollout is ignored when it begins waiting.
	e.report("a3", 1, time.Now().UTC().Add(-time.Hour))
	r, a := pendingRollout(t, e)
	// A report sent before the switch (arriving late) changes nothing either.
	e.report("a3", a.ToRevision-1, a.PendingSince.Add(-time.Second))
	if got := e.get(r.ID).Agents[0]; got.Status != domain.RolloutAgentPending {
		t.Fatalf("a3 = %s %q", got.Status, got.Reason)
	}
	e.report("a3", a.ToRevision, time.Now().UTC())
	if got := e.get(r.ID).Agents[0]; got.Status != domain.RolloutAgentSwitched {
		t.Fatalf("a3 = %s %q", got.Status, got.Reason)
	}
}

func TestSwitchedOffAndNoNexusStayUpdated(t *testing.T) {
	e := newEnv(t)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a4"}, Account: "agy", Actor: "kaz"})
	if err != nil {
		t.Fatal(err)
	}
	for e.step() {
	}
	if got := e.status(r); got != "a4=updated" {
		t.Errorf("switched off: %s", got)
	}

	e2 := newEnv(t)
	svc := rollout.New(rollout.Config{Store: e2.store, Profiles: e2.profiles, NewID: func() string { return "ro_n" }})
	_, r2, err := svc.Create(e2.ctx, rollout.Request{AgentIDs: []string{"a3"}, Account: "agy", Actor: "kaz"})
	if err != nil {
		t.Fatal(err)
	}
	for {
		busy, err := svc.Step(e2.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !busy {
			break
		}
	}
	got, _ := svc.Get(e2.ctx, r2.ID)
	if got.Agents[0].Status != domain.RolloutAgentUpdated || !strings.Contains(got.Agents[0].Reason, "no Nexus") {
		t.Errorf("no Nexus: %s %q", got.Agents[0].Status, got.Agents[0].Reason)
	}
}
