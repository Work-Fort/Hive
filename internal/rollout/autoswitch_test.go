// SPDX-License-Identifier: Apache-2.0
package rollout_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/rollout"
)

func (e *env) autoSwitch(id string, on bool, accounts ...string) {
	e.t.Helper()
	a, err := e.store.GetAgent(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	as := &domain.AutoSwitch{Enabled: on}
	for _, acct := range accounts {
		as.Accounts = append(as.Accounts, domain.AutoSwitchAccount{Account: acct})
	}
	spec := domain.ProfileSpec{Account: "claude-work", Model: "opus", Settings: map[string]any{"temperature": 0.5}, Routing: domain.RoutingPolicy{AutoSwitch: as}}
	if _, err := e.profiles.SaveAgentProfile(e.ctx, a, spec, false); err != nil {
		e.t.Fatal(err)
	}
}

func TestAutoSwitchRefusals(t *testing.T) {
	e := newEnv(t)
	e.autoSwitch("a1", true, "agy")
	e.autoSwitch("a2", false, "agy")
	for name, req := range map[string]rollout.AutoSwitchRequest{
		"setting off":      {Account: "agy", Agents: []string{"a1", "a2"}},
		"no setting":       {Account: "agy", Agents: []string{"a1", "a4"}},
		"unlisted account": {Account: "agy2", Agents: []string{"a1"}},
		"unlisted model":   {Account: "agy", Model: "gemini-pro", Agents: []string{"a1"}},
	} {
		if _, err := e.svc.CreateAutoSwitch(e.ctx, req); !errors.Is(err, rollout.ErrAutoSwitchRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.Get(e.ctx, "active"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a rollout started: %v", err)
	}
	// Authorization comes first.
	denied := errors.New("denied")
	if _, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: []string{"a1"}, Authorize: func(string) error { return denied }}); !errors.Is(err, denied) {
		t.Errorf("authorize: %v", err)
	}
	// A running rollout gives 409, also for agents that would be refused.
	if _, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: []string{"a1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: []string{"a2"}}); !errors.Is(err, domain.ErrRolloutActive) {
		t.Errorf("second: %v", err)
	}
}

func TestAutoRolloutNeverPauses(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"a1", "a2", "a3"} {
		e.autoSwitch(id, true, "agy")
	}
	r, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: []string{"a1", "a2", "a3"}, Actor: "flow"})
	if err != nil || !r.Auto || r.Scope != domain.RolloutScopeAgents || r.Actor != "flow" {
		t.Fatalf("create: %+v, %v", r, err)
	}
	e.step()
	e.finish("a1", domain.ReplacementFailed, "The agent was not ready.")
	for e.step() {
	}
	// a1 failed and has its old profile; the rollout went on.
	if got := e.get(r.ID); got.State != domain.RolloutRunning && got.State != domain.RolloutDone {
		t.Fatalf("state = %s %q", got.State, got.Message)
	}
	if e.account("a1") != "claude-work/opus" {
		t.Errorf("a1 = %s", e.account("a1"))
	}
	if e.account("a2") != "agy/gemini-pro" {
		t.Errorf("the rollout did not go on: %s", e.status(r))
	}
	e.finish("a2", domain.ReplacementApplied, "")
	for e.step() {
	}
	got := e.get(r.ID)
	if got.State != domain.RolloutDone || !strings.Contains(e.status(r), "a1=failed") || !strings.Contains(e.status(r), "a2=switched") || !strings.Contains(e.status(r), "a3=pending") {
		t.Errorf("end: %s %s", got.State, e.status(r))
	}
	if !got.Auto {
		t.Error("Auto lost on store round trip")
	}
	for _, a := range got.Agents {
		if a.AgentID == "a1" && a.Reason == "" {
			t.Error("failed agent has no reason")
		}
	}
}

// An auto switch that leaves no agent on another account starts without a
// confirmation (Flow cannot give one), and records it as confirmed.
func TestAutoSwitchNeedsNoConfirmation(t *testing.T) {
	e := newEnv(t)
	all := []string{"a1", "a2", "a3", "a4"}
	for _, id := range all {
		e.autoSwitch(id, true, "agy")
	}
	// ops is the only agent elsewhere: put it on agy too, so the switch
	// leaves no agent on another account.
	ops, err := e.store.GetAgent(e.ctx, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.profiles.SaveAgentProfile(e.ctx, ops, domain.ProfileSpec{Account: "agy", Model: "gemini-pro"}, false); err != nil {
		t.Fatal(err)
	}
	r, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: all, Actor: "flow"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !r.Auto || !r.Confirmed {
		t.Errorf("auto=%v confirmed=%v", r.Auto, r.Confirmed)
	}
}

func TestNormalRolloutStillPauses(t *testing.T) {
	e := newEnv(t)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a2"}, Account: "agy", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	e.step()
	e.finish("a1", domain.ReplacementFailed, "x")
	e.step()
	if got := e.get(r.ID); got.State != domain.RolloutPaused || got.Auto {
		t.Errorf("state = %s", got.State)
	}
}

func TestAutoSwitchAgentsList(t *testing.T) {
	e := newEnv(t)
	e.autoSwitch("a1", true, "agy", "agy2")
	e.autoSwitch("a2", false, "agy")
	list, err := e.svc.AutoSwitchAgents(e.ctx)
	if err != nil || len(list) != 1 || list[0].Agent.ID != "a1" || list[0].Account != "claude-work" || list[0].Model != "opus" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if ts := list[0].Targets; len(ts) != 2 || !ts[0].Usable || ts[1].Usable || ts[1].Reason == "" {
		t.Errorf("targets = %+v", ts)
	}
	// claude-work is not in a1's list: moved outside it by hand.
	if !list[0].OffList {
		t.Errorf("a1 on claude-work with list agy, agy2: off_list = false")
	}
	e.autoSwitch("a1", true, "agy", "claude-work")
	if list, err = e.svc.AutoSwitchAgents(e.ctx); err != nil || len(list) != 1 || list[0].OffList {
		t.Errorf("listed account: list = %+v, %v", list, err)
	}
}
